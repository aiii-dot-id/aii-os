//go:build darwin && !ios

package tools

import (
	"strings"
	"testing"
)

func TestAWordNoWallCanPlaceIsRefusedWhereTheCheckYields(t *testing.T) {
	r, home := keptHome(t)
	look := r.policy.Look()
	prev := shellWordCheckYields
	t.Cleanup(func() { shellWordCheckYields = prev })
	for _, yields := range []bool{false, true} {
		shellWordCheckYields = func() bool { return yields }
		if got := shellWordCheckYields(); got != yields {
			t.Fatalf("rig: the seam answers %v, set %v", got, yields)
		}
		why, _ := r.shellWallFrom(look, home, "cat /.vol/1/2")
		if !strings.Contains(why, "names a file by the number of its volume") {
			t.Errorf("the word check yields %v: a word no wall can place must be refused by its word: %q", yields, why)
		} else {
			t.Logf("the word check yields %v: refused by its word", yields)
		}
	}
}
