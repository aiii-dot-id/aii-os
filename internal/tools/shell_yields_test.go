//go:build !windows

package tools

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestTheWordCheckYieldsWhereTheWallKeepsThePlaces(t *testing.T) {
	wordCheckYieldsAsBuilt(t)
	r, home := keptHome(t)
	look := r.policy.Look()
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("OUTSIDE\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(home, outside)
	if err != nil {
		t.Fatal(err)
	}
	for _, root := range []bool{false, true} {
		prev := shellAccountRoot
		shellAccountRoot = func() bool { return root }
		want := (runtime.GOOS == "linux" && !root) || runtime.GOOS == "darwin"
		if got := shellWordCheckYields(); got != want {
			t.Errorf("root %v on %s: the word check yields %v, want %v", root, runtime.GOOS, got, want)
		}
		for _, cmd := range []string{
			"cat data/aii.db",
			"cat d*/aii.db",
			"cat ~/data/aii.db",
		} {
			why, _ := r.shellWallFrom(look, home, cmd)
			if refused := why != ""; refused == want {
				t.Errorf("root %v on %s: %q refused %v (%q); the word check yields %v", root, runtime.GOOS, cmd, refused, why, want)
			}
		}
		for _, cmd := range []string{
			"cat " + outside,
			"cat " + rel,
		} {
			why, _ := r.shellWallFrom(look, home, cmd)
			if !strings.Contains(why, "is outside the sandbox") {
				t.Errorf("root %v on %s: %q must be refused as outside the sandbox whether or not the check yields (%v): %q", root, runtime.GOOS, cmd, want, why)
			}
		}
		shellAccountRoot = prev
	}
}
