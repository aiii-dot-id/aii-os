package continuity

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/escrow"
)

func qualifyFixtureRecovery(t *testing.T, a *testApp) {
	t.Helper()
	key, recipient := hostSnapshotKey(t, a)
	defer escrow.Wipe(key)
	checkedEscrow(t, a, a.door.kp, recipient)
}

func maintAppWithRecovery(t *testing.T) (*testApp, string, string) {
	t.Helper()
	a, home, k := maintApp(t)
	qualifyFixtureRecovery(t, a)
	return a, home, k
}

func openFixtureSnapshot(t *testing.T, a *testApp, dir, name string) string {
	t.Helper()
	dst := filepath.Join(t.TempDir(), "opened")
	key, err := os.ReadFile(a.continuity.snapshotKeyPath(a.cfg))
	if err != nil {
		t.Fatal(err)
	}
	defer escrow.Wipe(key)
	if _, err := escrow.OpenSnapshot(filepath.Join(dir, name), key, dst); err != nil {
		t.Fatal(err)
	}
	return dst
}

func makeEarlierPlainSnapshot(t *testing.T, a *testApp) {
	t.Helper()
	dir := a.backupsDir(a.cfg)
	made, err := a.continuity.takeSnapshot(t.Context(), a.cfg, dir, false)
	if err != nil || !made.Encrypted {
		t.Fatalf("make historical fixture: %+v %v", made, err)
	}
	clear := openFixtureSnapshot(t, a, dir, made.Name)
	name := strings.TrimSuffix(made.Name, escrow.SnapshotSuffix)
	if err := os.Rename(clear, filepath.Join(dir, name)); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, made.Name)); err != nil {
		t.Fatal(err)
	}
}
