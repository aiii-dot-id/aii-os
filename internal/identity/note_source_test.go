package identity

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
)

// a note whose source argument cannot be converted is refused
// with its reason and is never recorded as provenance "self"; a turn number
// that is not a whole positive integer is refused and never resolved to
// another operator turn.
func TestNoteSourceCitationControls(t *testing.T) {
	engine, st, lg, _, _ := setupEngine(t)

	if err := engine.RecordConversationTurn("operator", "The lighthouse lamp stayed lit all night."); err != nil {
		t.Fatal(err)
	}
	opTurn, err := st.GetLatestOperatorTurn()
	if err != nil || opTurn == nil {
		t.Fatalf("operator turn: %v %v", opTurn, err)
	}
	const fetchedURL = "https://example.org/lighthouse"
	engine.NoteExternalFetch(fetchedURL)

	t.Run("valid_whole_number_citation", func(t *testing.T) {
		const content = "operator confirmed the lamp stayed lit (whole float64)"
		if _, err := engine.ExecuteAction(context.Background(), "verb", "note", map[string]any{
			"content":     content,
			"source_turn": float64(opTurn.TurnSeq),
		}); err != nil {
			t.Fatalf("valid whole-number float64 source_turn failed: %v", err)
		}
		var prov string
		var gotTurn uint64
		if err := st.DB().QueryRow(
			`SELECT e.provenance, COALESCE(json_extract(l.payload, '$.source_turn'), 0)
			 FROM experiences e JOIN ledger l ON l.seq = e.created_seq
			 WHERE e.content = ?`, content,
		).Scan(&prov, &gotTurn); err != nil {
			t.Fatalf("query noted experience: %v", err)
		}
		if prov != "operator" || gotTurn != opTurn.TurnSeq {
			t.Fatalf("got provenance=%q source_turn=%d, want operator/%d", prov, gotTurn, opTurn.TurnSeq)
		}
	})

	t.Run("valid_url_citation", func(t *testing.T) {
		const content = "lighthouse log page confirmed the lamp stayed lit"
		if _, err := engine.ExecuteAction(context.Background(), "verb", "note", map[string]any{
			"content":    content,
			"source_url": fetchedURL,
		}); err != nil {
			t.Fatalf("valid source_url failed: %v", err)
		}
		var prov, gotURL string
		if err := st.DB().QueryRow(
			`SELECT e.provenance, COALESCE(json_extract(l.payload, '$.source_url'), '')
			 FROM experiences e JOIN ledger l ON l.seq = e.created_seq
			 WHERE e.content = ?`, content,
		).Scan(&prov, &gotURL); err != nil {
			t.Fatalf("query external experience: %v", err)
		}
		if prov != "external" || gotURL != fetchedURL {
			t.Fatalf("got provenance=%q source_url=%q, want external/%q", prov, gotURL, fetchedURL)
		}
	})

	t.Run("absent_citation", func(t *testing.T) {
		const content = "my own observation with no source argument"
		if _, err := engine.ExecuteAction(context.Background(), "verb", "note", map[string]any{
			"content": content,
		}); err != nil {
			t.Fatalf("absent citation note failed: %v", err)
		}
		var prov string
		if err := st.DB().QueryRow(`SELECT provenance FROM experiences WHERE content = ?`, content).Scan(&prov); err != nil {
			t.Fatalf("query self experience: %v", err)
		}
		if prov != "self" {
			t.Fatalf("got provenance=%q, want self", prov)
		}
	})

	t.Run("fractional_source_turn", func(t *testing.T) {
		beforeSeq := lg.LastSeq()
		const content = "fractional turn citation must never truncate to operator turn"
		_, err := engine.ExecuteAction(context.Background(), "verb", "note", map[string]any{
			"content":     content,
			"source_turn": float64(opTurn.TurnSeq) + 0.5,
		})
		if err == nil {
			t.Fatalf("fractional source_turn %v succeeded; must fail closed", float64(opTurn.TurnSeq)+0.5)
		}
		var rej *Rejection
		if !errors.As(err, &rej) || rej.Code != "note.source_turn" {
			t.Errorf("expected Rejection code note.source_turn, got %T (%v)", err, err)
		}
		if !strings.Contains(err.Error(), "source_turn") || !strings.Contains(err.Error(), "whole") {
			t.Errorf("unexpected refusal wording for fractional source_turn: %v", err)
		}
		if got := lg.LastSeq(); got != beforeSeq {
			t.Errorf("fractional source_turn appended ledger seq %d (was %d)", got, beforeSeq)
		}
		if id, _ := st.FindExperienceByContent(content); id != "" {
			t.Errorf("fractional source_turn recorded experience %s", id)
		}
	})

	t.Run("unconvertible_or_invalid_source_turn", func(t *testing.T) {
		cases := []struct {
			name string
			val  any
		}{
			{"string_number", "1"},
			{"zero_float", float64(0)},
			{"zero_int", 0},
			{"zero_int64", int64(0)},
			{"zero_uint64", uint64(0)},
			{"negative_float", -1.0},
			{"negative_int64", int64(-3)},
			{"nil_value", nil},
			{"bool_true", true},
			{"nan", math.NaN()},
			{"pos_inf", math.Inf(1)},
			{"beyond_float53_precision", float64(uint64(1)<<53) + 2},
			{"json_number_fractional_near_int", json.Number("1.0000000000000001")},
			{"json_number_zero", json.Number("0")},
			{"json_number_negative", json.Number("-1")},
			{"json_number_above_max_int64", json.Number("9223372036854775808")},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				beforeSeq := lg.LastSeq()
				content := "invalid source_turn case " + tc.name
				_, err := engine.ExecuteAction(context.Background(), "verb", "note", map[string]any{
					"content":     content,
					"source_turn": tc.val,
				})
				if err == nil {
					t.Fatalf("source_turn=%v (%T) succeeded; must fail closed and never record provenance self", tc.val, tc.val)
				}
				var rej *Rejection
				if !errors.As(err, &rej) || rej.Code != "note.source_turn" {
					t.Errorf("expected Rejection code note.source_turn for %s, got %T (%v)", tc.name, err, err)
				}
				if !strings.Contains(err.Error(), "source_turn") {
					t.Errorf("refusal for %s did not name source_turn: %v", tc.name, err)
				}
				if got := lg.LastSeq(); got != beforeSeq {
					t.Errorf("%s appended ledger seq %d (was %d)", tc.name, got, beforeSeq)
				}
				if id, _ := st.FindExperienceByContent(content); id != "" {
					t.Errorf("%s recorded experience %s", tc.name, id)
				}
			})
		}
	})

	t.Run("unconvertible_or_empty_source_url", func(t *testing.T) {
		cases := []struct {
			name string
			val  any
		}{
			{"integer_url", 42},
			{"nil_url", nil},
			{"bool_url", false},
			{"empty_url", ""},
			{"whitespace_url", "   "},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				beforeSeq := lg.LastSeq()
				content := "invalid source_url case " + tc.name
				_, err := engine.ExecuteAction(context.Background(), "verb", "note", map[string]any{
					"content":    content,
					"source_url": tc.val,
				})
				if err == nil {
					t.Fatalf("source_url=%v (%T) succeeded; must fail closed and never record provenance self", tc.val, tc.val)
				}
				var rej *Rejection
				if !errors.As(err, &rej) || rej.Code != "note.source_url" {
					t.Errorf("expected Rejection code note.source_url for %s, got %T (%v)", tc.name, err, err)
				}
				if !strings.Contains(err.Error(), "source_url") {
					t.Errorf("refusal for %s did not name source_url: %v", tc.name, err)
				}
				if got := lg.LastSeq(); got != beforeSeq {
					t.Errorf("%s appended ledger seq %d (was %d)", tc.name, got, beforeSeq)
				}
				if id, _ := st.FindExperienceByContent(content); id != "" {
					t.Errorf("%s recorded experience %s", tc.name, id)
				}
			})
		}
	})

	t.Run("both_source_args_present", func(t *testing.T) {
		beforeSeq := lg.LastSeq()
		const content = "both source_turn and source_url supplied"
		_, err := engine.ExecuteAction(context.Background(), "verb", "note", map[string]any{
			"content":     content,
			"source_turn": "bad",
			"source_url":  fetchedURL,
		})
		if err == nil || !strings.Contains(err.Error(), "not both") {
			t.Fatalf("expected not-both refusal when both keys are present, got %v", err)
		}
		if got := lg.LastSeq(); got != beforeSeq {
			t.Errorf("both_source_args_present appended ledger seq %d (was %d)", got, beforeSeq)
		}
	})

	t.Run("shared_numArg_unchanged", func(t *testing.T) {
		if got, ok := numArg(float64(1.5)); !ok || got != 1 {
			t.Fatalf("shared numArg(1.5) = (%d, %v), want (1, true)", got, ok)
		}
		if got, ok := numArg(uint64(0)); !ok || got != 0 {
			t.Fatalf("shared numArg(uint64(0)) = (%d, %v), want (0, true)", got, ok)
		}
	})
}
