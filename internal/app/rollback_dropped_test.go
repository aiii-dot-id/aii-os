package app

import (
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/store"
)

// THE SENTENCE SAYS WHAT WENT, WITH WHAT IT HELD. Counts as the store recorded them; at zero, nothing reads as data
// lost; views held no data of their own.
func TestWhatARollbackRemovedIsSaidWithWhatItHeld(t *testing.T) {
	for _, c := range []struct {
		drops []store.SuccessorDrop
		want  string
	}{
		{nil, ""},
		{[]store.SuccessorDrop{{Kind: "table", Name: "tallies", Count: 2}, {Kind: "column", Name: "turn_metrics.cache_hint", Count: 1}, {Kind: "view", Name: "tallied"}, {Kind: "view", Name: "sums"}},
			"It removed: the table tallies (2 rows), the column turn_metrics.cache_hint (1 value), and the views tallied, sums, which held no data of their own."},
		{[]store.SuccessorDrop{{Kind: "table", Name: "empty", Count: 0}, {Kind: "column", Name: "notes.tally", Count: 0}},
			"It removed: the table empty (no rows) and the column notes.tally (no values)."},
		{[]store.SuccessorDrop{{Kind: "view", Name: "tallied"}},
			"It removed: the view tallied, which held no data of its own."},
	} {
		if got := droppedSentence(c.drops); got != c.want {
			t.Errorf("for %+v:\n got %q\nwant %q", c.drops, got, c.want)
		}
	}
}

// THE IDENTITY IS TOLD UNTIL A TURN THAT CARRIED IT SUCCEEDS, AND THE PAGE
// FOR THE WHOLE BOOT. A failed turn does not consume it; a
// succeeded one does; the page's line stays after it.
func TestWhatARollbackRemovedReachesTheIdentityOnceAndThePageAllBoot(t *testing.T) {
	projection, err := store.NewMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer projection.Close()
	a := &App{store: projection, cfg: &Config{}, bootDropped: []store.SuccessorDrop{{Kind: "table", Name: "tallies", Count: 2}}}
	const said = "It removed: the table tallies (2 rows)."
	facts := func() string {
		t.Helper()
		ws, err := a.buildTurnFacts(t.Context(), false)
		if err != nil {
			t.Fatal(err)
		}
		return ws
	}
	first := facts()
	if !strings.Contains(first, "### What this start removed\n"+said) {
		t.Fatalf("THE IDENTITY WAS NOT TOLD WHAT THE ROLLBACK REMOVED:\n%s", first)
	}
	// A turn that failed never reaches the success seam: told again.
	if again := facts(); !strings.Contains(again, said) {
		t.Fatal("a failed turn consumed what the rollback removed")
	}
	a.markComposedHarvests("the turn as sent\n" + a.composedDropped + "\n")
	if after := facts(); strings.Contains(after, "What this start removed") {
		t.Fatalf("a succeeded turn did not consume it:\n%s", after)
	}
	if got := a.rollbackRemoved(); got != said {
		t.Fatalf("the page was not told it after the identity was: %q", got)
	}
	// A boot that dropped nothing says nothing, to either.
	b := &App{store: projection, cfg: &Config{}}
	if ws, err := b.buildTurnFacts(t.Context(), false); err != nil || strings.Contains(ws, "What this start removed") {
		t.Fatalf("a boot that dropped nothing said it removed something: %v\n%s", err, ws)
	}
	if b.rollbackRemoved() != "" {
		t.Fatal("the page was told of a removal for a boot that dropped nothing")
	}
}
