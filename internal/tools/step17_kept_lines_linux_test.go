//go:build linux && !android

package tools

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
)

func TestStep17TheKeptFileLinesSayOneAsOneAndSeveralAsSeveral(t *testing.T) {
	home := firewall.ResolvePath(t.TempDir())

	config := filepath.Join(home, "config.json")
	kept := []*firewall.Rule{{ID: "sub.config", Kind: firewall.KindSubstrate, Path: config}}
	got := keptFileLines(home, kept, []string{config})
	want := fmt.Sprintf("The identity's shell does not run while config.json lies directly in the identity's folder %s. With the identity stopped, move it into %s; a start does this itself when it can.", home, filepath.Join(home, "config"))
	if len(got) != 1 || got[0] != want {
		t.Errorf("A14: one configuration file is not said as one:\n got  %q\n want %q", got, want)
	}

	a, b := filepath.Join(home, "one", "a.key"), filepath.Join(home, "two", "b.key")
	got = keptFileLines(home, nil, []string{a, b})
	want = "The identity's shell does not run while the host keeps these files directly in folders the shell may write: " + a + ", " + b + ". A replacement of any of them could be visible to the shell. This version names no other place for them."
	if len(got) != 1 || got[0] != want {
		t.Errorf("A15: several other kept files are not said as several:\n got  %q\n want %q", got, want)
	}
}
