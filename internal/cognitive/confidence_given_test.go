package cognitive

import (
	"context"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/memory/salience"
	"github.com/aiii-dot-id/aii-os/internal/store"
	"github.com/aiii-dot-id/aii-os/internal/store/rows"
)

// consolidateStore is consolidateWith's store (view_backing_test.go): three experiences on the
// table and one belief already held.
func consolidateStore() *mockStore {
	return &mockStore{
		unprocessedCnt: 3,
		experiences: []store.Experience{
			{ID: "e1", Content: "pattern 1", Raw: 1},
			{ID: "e2", Content: "pattern 2", Raw: 1},
			{ID: "e3", Content: "pattern 3", Raw: 1},
		},
		beliefs:   []store.Belief{{ID: "b_old", Statement: "something already known", Ring: 3, EvidenceCount: 2}},
		standings: map[string]string{"b_old": "confirmed"},
	}
}

type decisionRecorder struct{ got []rows.MemoryDecision }

func (d *decisionRecorder) RecordMemoryDecision(m rows.MemoryDecision) error {
	d.got = append(d.got, m)
	return nil
}

// CONSOLIDATION SIGNS ONLY A SCORE IT WAS GIVEN, IN RANGE. A belief whose operation
// gave no score, a null one, or one out of range is signed with no confidence; one in range is
// signed as given. Salience still reads what it read (the clamped number, else 0.5), so which
// candidates become beliefs does not change; and the decision log says what was given.
func TestConsolidationSignsOnlyAScoreItWasGiven(t *testing.T) {
	for _, c := range []struct {
		how    string
		score  string
		signed any // the signed member, nil for none
		given  any // what the decision log says
		impact float64
	}{
		{"no score", ``, nil, "absent", 0.5},
		{"a null score", `, "confidence": null`, nil, "null", 0.5},
		{"a score out of range", `, "confidence": 1.5`, nil, "1.5, out of range, not signed", 1},
		{"a score in range", `, "confidence": 0.7`, 0.7, 0.7, 0.7},
		// A member written twice is read as the last one, in both orders.
		{"null, then a score in range", `, "confidence": null, "confidence": 0.7`, 0.7, 0.7, 0.7},
		{"a score in range, then null", `, "confidence": 0.7, "confidence": null`, nil, "null", 0.5},
	} {
		t.Run(c.how, func(t *testing.T) {
			envelope := `{"operations": [{"op": "upsert", "id": "n1", "statement": "Three experiences share a pattern"` + c.score + `, "evidence": ["e1", "e2"]}], "ring3_view": "You believe three experiences share a pattern."}`
			st := consolidateStore()
			lg := &mockLedger{st: st}
			rec := &decisionRecorder{}
			cf := NewConsolidate(st, &mockLLM{override: envelope}, lg, &mockRingWriter{}, ConsolidateConfig{Threshold: 3})
			cf.SetDecisionLog(rec)
			if err := cf.Execute(context.Background()); err != nil {
				t.Fatalf("execute: %v", err)
			}
			var payload map[string]any
			for i, et := range lg.appended {
				if et == ledger.EventBeliefUpsert {
					payload, _ = lg.payloads[i].(map[string]any)
				}
			}
			if payload == nil {
				t.Fatal("no belief was signed")
			}
			got, ok := payload["confidence"]
			if c.signed == nil && ok {
				t.Errorf("signed confidence %v, which was not given in range", got)
			}
			if c.signed != nil && got != c.signed {
				t.Errorf("signed %v, want %v", got, c.signed)
			}
			if len(rec.got) != 1 {
				t.Fatalf("decisions logged: %d", len(rec.got))
			}
			if g := rec.got[0].Record["confidence_given"]; g != c.given {
				t.Errorf("the decision log says %v was given, want %v", g, c.given)
			}
			if f, ok := rec.got[0].Record["features"].(salience.SalienceFeatures); !ok || f.Impact != c.impact || f.PersistenceHint != c.impact {
				t.Errorf("salience read %+v, want impact %v as before", rec.got[0].Record["features"], c.impact)
			}
		})
	}
}
