package store

import (
	"context"
	"testing"
)

// A receipt asks about whole host turns. Two overlapping turns and a facility
// can share a time window; only the requested host IDs can supply its spend.
func TestReceiptSpendFollowsTurnIDsAndKeepsCoverage(t *testing.T) {
	s := testStore(t)
	record := func(at int64, id, source string, rounds int, usage *TurnUsage) {
		t.Helper()
		if err := s.InsertTurnMetric(TurnMetric{
			TsMs: at, TurnID: id, Source: source, Rounds: rounds, Provider: "fixture", Usage: usage,
		}); err != nil {
			t.Fatal(err)
		}
	}
	record(100, "turn-A", "chat", 2, &TurnUsage{TotalTokens: 90})
	record(101, "turn-B", "chat", 2, &TurnUsage{TotalTokens: 31, Silent: 1})
	record(102, "turn-C", "chat", 1, &TurnUsage{})
	record(103, "turn-D", "chat", 1, nil)
	record(104, "", FacilitySource("dream"), 1, &TurnUsage{TotalTokens: 999})
	record(105, "other", "chat", 1, &TurnUsage{TotalTokens: 500})
	record(106, "turn-E", "chat", 1, &TurnUsage{Silent: 1})
	record(107, "duplicate", "chat", 1, &TurnUsage{TotalTokens: 12})
	record(108, "duplicate", "chat", 1, &TurnUsage{TotalTokens: 12})
	record(109, "misfiled-facility", FacilitySource("dream"), 1, &TurnUsage{TotalTokens: 875})

	// Keep the control compilable against the unmodified release tree.
	reader, ok := any(s).(interface {
		SpendForTurns(context.Context, []string) (map[string]SpendRow, error)
	})
	if !ok {
		t.Fatal("the store cannot read recorded spend by host turn ID")
	}
	got, err := reader.SpendForTurns(t.Context(), []string{"turn-A", "turn-B", "", "turn-A", "turn-C", "turn-D", "missing", "turn-E", "duplicate", "misfiled-facility"})
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []struct {
		id       string
		tokens   int
		known    bool
		complete bool
	}{
		{"turn-A", 90, true, true},
		{"turn-B", 31, true, false},
		{"turn-C", 0, true, true},
		{"turn-D", 0, false, false},
		{"turn-E", 0, false, false},
		{"duplicate", 0, false, false},
	} {
		row, found := got[expected.id]
		if !found || row.Tokens != expected.tokens || row.Known != expected.known || row.Complete != expected.complete {
			t.Errorf("turn %s: found %v, got %+v", expected.id, found, row)
		}
	}
	for _, id := range []string{"", "missing", "other", "misfiled-facility"} {
		if row, ok := got[id]; ok {
			t.Errorf("unexpected attribution to turn %q: %+v", id, row)
		}
	}
}
