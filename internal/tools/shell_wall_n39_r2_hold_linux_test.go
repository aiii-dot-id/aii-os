//go:build linux && !android

package tools

import (
	"path/filepath"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/oswall"
)

func TestN39R2AStoresAncestorsAreHeldExactlyOnce(t *testing.T) {
	root := t.TempDir()
	acct := filepath.Join(root, "acct")
	store := filepath.Join(acct, ".aws")
	kept := filepath.Join(acct, "kept")
	n39File(t, filepath.Join(store, "credentials"), n39StoreDecoy)
	n39File(t, filepath.Join(kept, "k"), "K")
	layers := []oswall.Layer{oswall.Bind(root, true), oswall.Mask(kept)}
	layers = hideCredentialStores(layers, []string{store})
	n := len(layers)
	got, held, err := holdTheWall(layers, []string{root}, []string{store})
	if err != nil {
		t.Fatalf("holdTheWall: %v", err)
	}
	count := map[string]int{}
	for _, l := range got[n:] {
		count[l.Path]++
	}
	t.Logf("ROW R2-2 | held=%v binds=%v", held, count)
	if count[acct] != 1 {
		t.Errorf("N39 r2-2: the store's folder %s is bound %d times, want exactly once", acct, count[acct])
	}
	for p, c := range count {
		if c != 1 {
			t.Errorf("N39 r2-2: %s bound %d times", p, c)
		}
	}
}
