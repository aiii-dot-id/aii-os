package memory

import (
	"context"
	"testing"
	"time"
)

func TestARecallWithNoTimeScoresByTheRecallClock(t *testing.T) {
	s := newStore(t)
	now := time.Date(2026, 9, 10, 12, 0, 0, 0, time.UTC)
	seedLedger(t, s, 3, now.Add(-48*time.Hour))
	addExperience(t, s, "e1", "the lighthouse keeper kept a ledger of every ship", 1, now.Add(-24*time.Hour), false)
	f := New(s)
	strength := func(q Query) float64 {
		t.Helper()
		res, err := f.Recall(context.Background(), q)
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range res.Hits {
			if h.Store == "experiences" && h.ID == "e1" {
				return h.Strength
			}
		}
		t.Fatalf("no hit for e1 in %v", hitIDs(res.Hits))
		return 0
	}
	at := strength(Query{Text: "lighthouse", Now: now})
	later := strength(Query{Text: "lighthouse", Now: now.Add(30 * 24 * time.Hour)})
	if at == later {
		t.Fatalf("thirty days moved nothing (%v): the strength does not depend on the time, and this test shows nothing", at)
	}
	f.SetRecallClock(func() time.Time { return now })
	if got := strength(Query{Text: "lighthouse"}); got != at {
		t.Errorf("with the recall clock at %s a query with no time scored strength %v, want %v", now, got, at)
	}
	if got := strength(Query{Text: "lighthouse", Now: now.Add(30 * 24 * time.Hour)}); got != later {
		t.Errorf("a query's own time must win over the recall clock: strength %v, want %v", got, later)
	}
	f.SetRecallClock(nil)
	if got := strength(Query{Text: "lighthouse"}); got == at {
		t.Errorf("with the recall clock unset a query with no time must score by the wall clock, which is not %s: strength %v", now, got)
	}
}
