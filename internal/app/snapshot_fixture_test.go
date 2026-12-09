package app

import (
	"github.com/aiii-dot-id/aii-os/internal/continuity"
	"github.com/aiii-dot-id/aii-os/internal/continuity/continuitytest"
	"github.com/aiii-dot-id/aii-os/internal/fileperm"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func privateFixtureHome(t *testing.T) (home, data string) {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	data = filepath.Join(home, "data")
	if err := fileperm.MkdirOwnerOnly(data); err != nil {
		t.Fatal(err)
	}
	return home, data
}
func fixtureRecovery(t *testing.T, a *App) {
	t.Helper()
	cfg := a.configSnapshot()
	a.continuity.EnsureSnapshotKey(continuitySettingsOf(cfg))
	key, recipient := continuitytest.SnapshotKey(t, cfg.Identity.KeyPath)
	defer continuitytest.Wipe(key)
	continuitytest.CheckedEscrow(t, cfg.Identity.KeyPath, a.door.kp, recipient)
}
func fixtureBackupPass(t *testing.T, a *App) {
	t.Helper()
	fixtureRecovery(t, a)
	maintenancePass(t, a)
}
func openAppFixtureBackup(t *testing.T, a *App, name string) string {
	t.Helper()
	cfg := a.configSnapshot()
	src := filepath.Join(a.backupsDir(cfg), name)
	key, err := os.ReadFile(continuity.SnapshotKeyPath(cfg.Identity.KeyPath))
	if err != nil {
		t.Fatal(err)
	}
	defer continuitytest.Wipe(key)
	dst := filepath.Join(t.TempDir(), "set")
	if err := continuitytest.OpenSnapshot(src, key, dst); err != nil {
		t.Fatal(err)
	}
	return dst
}

func fixtureEarlierBackup(t *testing.T, r *restoreRig, name string) string {
	t.Helper()
	dir := filepath.Join(r.dir, continuity.BackupsDirName)
	src := filepath.Join(dir, name)
	key, err := os.ReadFile(continuity.SnapshotKeyPath(r.keyPath))
	if err != nil {
		t.Fatal(err)
	}
	defer continuitytest.Wipe(key)
	older := strings.TrimSuffix(name, continuitytest.SnapshotSuffix)
	if older == name {
		t.Fatalf("expected encrypted input: %s", name)
	}
	if err := continuitytest.OpenSnapshot(src, key, filepath.Join(dir, older)); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(src); err != nil {
		t.Fatal(err)
	}
	return older
}
