package app

import (
	"net/http"
	"strings"
	"testing"
)

// AN EMPTY LIST LEAVES EVERY TURN AS IT WAS (H10.S19, T1). With no later
// provider written (llm.failover, empty by default), a turn the first choice
// fails with a 503 ends as it always did, and the next turn asks the first
// choice again: no other provider hears anything, nothing is probed, nothing
// is said of a move, and the identity is told no model change. Green on the
// build before the list existed, by design. Its control is a plant: default
// the list to the second provider where a failure reads it (failoverAfter),
// and B hears the substrate check, which turns this red.
func TestAnEmptyListLeavesEveryTurnAsBefore(t *testing.T) {
	a := newFakeProvider(t, "A", "fake-a", withAnswer(failFirst(1, http.StatusServiceUnavailable)))
	b := newFakeProvider(t, "B", "fake-b")
	app := failoverHost(t, a, []*fakeProvider{b}, nil)

	failingTurn(t, app, "first question")
	operatorTurn(t, app, "second question")

	if n := b.heard(); n != 0 {
		t.Fatalf("with no list, the second provider heard %d request(s): turns %d, checks %d", n, len(b.turnBodies()), len(b.checkBodies()))
	}
	second := a.turnSaying("second question")
	if second == "" {
		t.Fatal("the turn after the failure did not ask the first choice")
	}
	if checks := a.checkBodies(); len(checks) != 0 {
		t.Fatalf("the first choice was probed %d time(s) with no list", len(checks))
	}
	if notices := operatorNotices(t, app, "failover_"); len(notices) != 0 {
		t.Fatalf("a move was told to the operator with no list: %q", notices)
	}
	if strings.Contains(second, "Model changed") {
		t.Fatal("the identity was told of a model change with no list")
	}
}
