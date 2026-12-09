package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/genesis"
	"github.com/aiii-dot-id/aii-os/internal/genesis/genesistest"
	"github.com/aiii-dot-id/aii-os/internal/llm"
)

// on the raw JSON tool-argument path
// (App.executeSeated -> Engine.ExecuteAction), a fractional JSON number that
// float64 would round to an existing turn (1.0000000000000001 -> 1) and an
// integer beyond 2^53 that float64 would round to an existing turn
// (9007199254740993 -> 9007199254740992) are both refused before append and
// never resolve to another operator turn.
func TestNoteSourceToolJSONControls(t *testing.T) {
	dir := t.TempDir()
	result := genesistest.NewRoot(t).Birth(t, genesis.BirthConfig{
		Name:       "NoteSourceJSON",
		KeyPath:    filepath.Join(dir, "identity.sec"),
		LedgerPath: filepath.Join(dir, "ledger.jsonl"),
		DBPath:     filepath.Join(dir, "aii.db"),
	})
	result.Ledger.Close()
	cfg := &Config{
		Identity: IdentityConfig{
			KeyPath:    filepath.Join(dir, "identity.sec"),
			LedgerPath: filepath.Join(dir, "ledger.jsonl"),
			DBPath:     filepath.Join(dir, "aii.db"),
		},
		LLM:        withTestProvider(t, dir, "test", "https://x", "m", "sk-x"),
		SourcePath: filepath.Join(dir, "config.json"),
		Dashboard:  DashboardConfig{Port: 0},
		Tools:      ToolsConfig{CWD: dir},
		Agency:     defaultConfig().Agency,
	}
	app := New(cfg)
	if err := startLiveForTest(app); err != nil {
		t.Fatalf("startLive: %v", err)
	}
	defer stopApp(t, app)

	if err := app.engine.RecordConversationTurn("operator", "Keep watch on the harbor."); err != nil {
		t.Fatal(err)
	}
	opTurn, err := app.store.GetLatestOperatorTurn()
	if err != nil || opTurn == nil {
		t.Fatalf("operator turn: %v %v", opTurn, err)
	}

	// Also insert an operator turn at seq 2^53 (9007199254740992) so that
	// 9007199254740993 (2^53 + 1) would hit a real operator turn if rounded
	// through float64, plus an existing odd operator turn above 2^53
	// (9007199254740995 = 2^53 + 3) to prove exact survival on append.
	const twoPow53 = int64(1) << 53       // 9007199254740992
	const oddAboveTwoPow53 = twoPow53 + 3 // 9007199254740995
	if _, err := app.store.DB().Exec(
		`INSERT INTO conversations (id, session_id, role, content, turn_seq, created_at)
		 VALUES ('conv_2pow53', 'sess_test', 'operator', 'High sequence operator turn', ?, '2026-11-19T00:00:00Z'),
		        ('conv_2pow53_odd', 'sess_test', 'operator', 'Odd sequence above 2^53', ?, '2026-11-19T00:00:01Z')`,
		twoPow53, oddAboveTwoPow53,
	); err != nil {
		t.Fatalf("insert high operator turns: %v", err)
	}

	callNote := func(rawJSON string) (failed, refused bool, code, text string) {
		tc := llm.ToolCall{ID: "call_note", Type: "function"}
		tc.Function.Name = "note"
		tc.Function.Arguments = rawJSON
		obs := app.executeToolCall(context.Background(), tc)
		return obs.Failed, obs.Refused, obs.ReasonCode, obs.Text
	}

	t.Run("valid_exact_integer_json", func(t *testing.T) {
		const content = "exact integer JSON citation on existing operator turn"
		failed, _, _, text := callNote(fmt.Sprintf(`{"content":%q,"source_turn":%d}`, content, opTurn.TurnSeq))
		if failed {
			t.Fatalf("valid integer JSON citation failed: %s", text)
		}
		var prov string
		var gotTurn uint64
		if err := app.store.DB().QueryRow(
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

	t.Run("fractional_json_rounding_to_existing_turn", func(t *testing.T) {
		beforeSeq := app.ledger.LastSeq()
		const content = "17-digit fractional JSON turn must not round to existing turn"
		raw := fmt.Sprintf(`{"content":%q,"source_turn":%d.0000000000000001}`, content, opTurn.TurnSeq)
		failed, refused, code, text := callNote(raw)
		if !failed || !refused || code != "note.source_turn" {
			t.Fatalf("fractional JSON %s: failed=%v refused=%v code=%q text=%q; want refused note.source_turn", raw, failed, refused, code, text)
		}
		if !strings.Contains(text, "source_turn") || !strings.Contains(text, "whole") {
			t.Errorf("unexpected refusal text: %s", text)
		}
		if got := app.ledger.LastSeq(); got != beforeSeq {
			t.Errorf("appended ledger seq %d (was %d)", got, beforeSeq)
		}
	})

	t.Run("beyond_53bit_json_rounding_to_existing_turn", func(t *testing.T) {
		beforeSeq := app.ledger.LastSeq()
		const content = "2^53+1 JSON turn must not round to existing 2^53 operator turn"
		raw := fmt.Sprintf(`{"content":%q,"source_turn":9007199254740993}`, content)
		failed, refused, code, text := callNote(raw)
		if !failed || !refused || code != "note.source_turn" {
			t.Fatalf("2^53+1 JSON %s: failed=%v refused=%v code=%q text=%q; want refused note.source_turn", raw, failed, refused, code, text)
		}
		if got := app.ledger.LastSeq(); got != beforeSeq {
			t.Errorf("appended ledger seq %d (was %d)", got, beforeSeq)
		}
	})

	t.Run("long_trailing_zeroes_and_high_exponent_whole_value", func(t *testing.T) {
		longSpellings := []struct {
			name    string
			numText string
		}{
			{"over_64_bytes_trailing_zeroes", fmt.Sprintf("%d.%s", opTurn.TurnSeq, strings.Repeat("0", 80))},
			{"exponent_above_20_equal_to_turn", fmt.Sprintf("0.%s%de25", strings.Repeat("0", 24), opTurn.TurnSeq)},
		}
		for _, sp := range longSpellings {
			t.Run(sp.name, func(t *testing.T) {
				content := "valid whole value in long JSON spelling " + sp.name
				raw := fmt.Sprintf(`{"content":%q,"source_turn":%s}`, content, sp.numText)
				failed, _, _, text := callNote(raw)
				if failed {
					t.Fatalf("valid whole-value JSON spelling %s failed: %s", sp.numText, text)
				}
				var prov string
				var gotTurn uint64
				if err := app.store.DB().QueryRow(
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
		}
	})

	t.Run("existing_odd_turn_above_53bit_survives_exact_append", func(t *testing.T) {
		const content = "exact odd turn above 2^53 survives into signed ledger"
		raw := fmt.Sprintf(`{"content":%q,"source_turn":%d}`, content, oddAboveTwoPow53)
		failed, _, _, text := callNote(raw)
		if failed {
			t.Fatalf("odd turn above 2^53 failed: %s", text)
		}
		var prov, rawPayload string
		if err := app.store.DB().QueryRow(
			`SELECT e.provenance, l.payload
			 FROM experiences e JOIN ledger l ON l.seq = e.created_seq
			 WHERE e.content = ?`, content,
		).Scan(&prov, &rawPayload); err != nil {
			t.Fatalf("query odd high experience: %v", err)
		}
		dec := json.NewDecoder(bytes.NewReader([]byte(rawPayload)))
		dec.UseNumber()
		var pl map[string]any
		if err := dec.Decode(&pl); err != nil {
			t.Fatalf("decode signed payload: %v", err)
		}
		gotNum, _ := pl["source_turn"].(json.Number)
		if prov != "operator" || string(gotNum) != "9007199254740995" {
			t.Fatalf("got provenance=%q source_turn=%q, want operator/9007199254740995", prov, gotNum)
		}
	})
}
