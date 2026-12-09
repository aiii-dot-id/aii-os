//go:build linux && !android

package tools

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/oswall"
)

func laidAt(layers []oswall.Layer, path string) (write bool, through string) {
	laid := slices.Clone(layers)
	oswall.Sort(laid)
	through = "the view, read-only"
	for _, l := range laid {
		if !oswall.Within(l.Path, path) {
			continue
		}
		switch {
		case l.Source == "":
			write, through = false, "a mask at "+l.Path
		case l.Write:
			write, through = true, "a writable bind at "+l.Path
		default:
			write, through = false, "a read-only bind at "+l.Path
		}
	}
	return write, through
}

func TestOnLinuxHoldingTheFoldersAboveAStoreNeverWidensWhatMayBeWritten(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	place := filepath.Join(base, "place")
	a := filepath.Join(place, "a")
	b := filepath.Join(a, "b")
	store := filepath.Join(b, "store")
	if err := os.MkdirAll(b, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store, []byte("decoy\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		id, name string
		layers   []oswall.Layer
		held     bool
	}{
		{"O1", "a writable bind, then a read-only bind at the same path", []oswall.Layer{oswall.Bind(place, true), oswall.Bind(place, false)}, false},
		{"O2", "a read-only bind, then a writable bind at the same path", []oswall.Layer{oswall.Bind(place, false), oswall.Bind(place, true)}, true},
		{"O3", "a writable bind, then a mask at the same path", []oswall.Layer{oswall.Bind(place, true), oswall.Mask(place)}, false},
		{"O4", "a mask, then a writable bind at the same path", []oswall.Layer{oswall.Mask(place), oswall.Bind(place, true)}, false},
	} {

		before := append(slices.Clone(c.layers), oswall.Mask(store))
		after := holdFoldersAboveStores(slices.Clone(before), []string{store})
		added := len(after) - len(before)
		for _, folder := range []string{place, a, b} {
			was, wasThrough := laidAt(before, folder)
			is, isThrough := laidAt(after, folder)
			t.Logf("N31_ROW %s %s: folder=%s before=%s after=%s layers_added=%d", c.id, c.name, folder[len(base):], strings.ReplaceAll(wasThrough, base, ""), strings.ReplaceAll(isThrough, base, ""), added)
			if is && !was {
				t.Errorf("N31 %s %s: the hold WIDENED what the sandbox lets be written at %s: before it was shown through %s, after through %s", c.id, c.name, folder, wasThrough, isThrough)
			}
		}
		if c.held && added != 2 {
			t.Errorf("N31 %s %s: the place is writable (the later bind is), and the hold added %d layers, want 2: the folders %s and %s above the store are not both held", c.id, c.name, added, a, b)
		}
		if !c.held && added != 0 {
			t.Errorf("N31 %s %s: the place is not writable, and the hold added %d layers, want 0", c.id, c.name, added)
		}
	}
}
