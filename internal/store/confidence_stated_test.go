package store

import (
	"strconv"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/ledger"
)

// A CONFIDENCE NOBODY STATED READS AS NONE. A belief or working style whose record
// carries no confidence member, or a null one, reads not stated (nil) through every reader: the
// list, one belief, its standing and its trail, none of them failing on it; a stated zero reads
// 0; a stated number reads itself. A later record of the same belief with no number reads not
// stated, whether or not its words changed.
func TestAConfidenceNobodyStatedReadsAsNone(t *testing.T) {
	f := newAnchorFixture(t)
	f.mat(ledger.EventBeliefUpsert, 3, map[string]any{"id": "b_absent", "statement": "absent", "ring": 3})
	f.mat(ledger.EventBeliefUpsert, 3, map[string]any{"id": "b_null", "statement": "null", "ring": 3, "confidence": nil})
	f.mat(ledger.EventBeliefUpsert, 3, map[string]any{"id": "b_zero", "statement": "zero", "ring": 3, "confidence": 0})
	f.mat(ledger.EventBeliefUpsert, 3, map[string]any{"id": "b_seven", "statement": "seven", "ring": 3, "confidence": 0.7})
	f.mat(ledger.EventWorkingStyleUpsert, 3, map[string]any{"id": "ws_absent", "content": "a way of working"})
	// A stated belief, then again with the same words and no number, and one with new words and none.
	f.mat(ledger.EventBeliefUpsert, 3, map[string]any{"id": "b_same", "statement": "same words", "ring": 3, "confidence": 0.8})
	f.mat(ledger.EventBeliefUpsert, 3, map[string]any{"id": "b_same", "statement": "same words", "ring": 3})
	f.mat(ledger.EventBeliefUpsert, 3, map[string]any{"id": "b_new", "statement": "old words", "ring": 3, "confidence": 0.8})
	f.mat(ledger.EventBeliefUpsert, 3, map[string]any{"id": "b_new", "statement": "new words", "ring": 3})

	want := map[string]*float64{"b_absent": nil, "b_null": nil, "b_zero": ptrTo(0), "b_seven": ptrTo(0.7), "ws_absent": nil, "b_same": nil, "b_new": nil}
	same := func(a, b *float64) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }
	list, err := f.s.ListBeliefs()
	if err != nil {
		t.Fatalf("the list failed on a belief with none: %v", err)
	}
	listed := map[string]*float64{}
	for _, b := range list {
		listed[b.ID] = b.Confidence
	}
	for id, w := range want {
		if !same(listed[id], w) {
			t.Errorf("%s in the list: %v, want %v", id, show(listed[id]), show(w))
		}
		b, err := f.s.GetBelief(id)
		if err != nil || !same(b.Confidence, w) {
			t.Errorf("%s alone: %v %v, want %v", id, err, b, show(w))
		}
		if _, err := f.s.StandingFor(id); err != nil {
			t.Errorf("%s standing: %v", id, err)
		}
		if _, err := f.s.StandingReportFor(id); err != nil {
			t.Errorf("%s standing report: %v", id, err)
		}
		tb, err := f.s.BeliefForTrail(id)
		if err != nil || !same(tb.Confidence, w) {
			t.Errorf("%s trail: %v, want %v", id, err, show(w))
		}
	}
}

// THE ORDER BELIEFS ARE LISTED IN DOES NOT MOVE. Within a
// ring, beliefs are listed by confidence, highest first, with one stated none sorting as a stated
// zero does, as its absent member's 0 did. Rows whose keys differ keep that order; rows whose keys
// are equal are compared as a set (the list has no final tie-breaker).
func TestTheOrderOfBeliefsDoesNotMove(t *testing.T) {
	f := newAnchorFixture(t)
	for _, b := range []map[string]any{
		{"id": "o_absent1", "statement": "a1", "ring": 3},
		{"id": "o_zero", "statement": "z", "ring": 3, "confidence": 0},
		{"id": "o_high", "statement": "h", "ring": 3, "confidence": 0.9},
		{"id": "o_absent2", "statement": "a2", "ring": 3},
		{"id": "o_low", "statement": "l", "ring": 3, "confidence": 0.1},
	} {
		f.mat(ledger.EventBeliefUpsert, 3, b)
	}
	list, err := f.s.ListBeliefs()
	if err != nil {
		t.Fatal(err)
	}
	key := func(c *float64) float64 {
		if c == nil {
			return 0
		}
		return *c
	}
	var order []string
	for i, b := range list {
		order = append(order, b.ID)
		if i > 0 {
			prev := list[i-1]
			if prev.Ring > b.Ring || (prev.Ring == b.Ring && key(prev.Confidence) < key(b.Confidence)) {
				t.Errorf("out of order at %d: %s (%d, %v) before %s (%d, %v)", i, prev.ID, prev.Ring, show(prev.Confidence), b.ID, b.Ring, show(b.Confidence))
			}
		}
	}
	// The three that sort as zero sit together, after 0.1, as one set.
	pos := map[string]int{}
	for i, id := range order {
		pos[id] = i
	}
	for _, id := range []string{"o_absent1", "o_zero", "o_absent2"} {
		if pos[id] < pos["o_low"] || pos[id] < pos["o_high"] {
			t.Errorf("%s sorts above a stated number: %v", id, order)
		}
	}
}

func ptrTo(v float64) *float64 { return &v }

func show(c *float64) string {
	if c == nil {
		return "not stated"
	}
	return strconv.FormatFloat(*c, 'g', -1, 64)
}
