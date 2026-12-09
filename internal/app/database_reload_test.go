package app

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/store"
)

func TestDatabaseRecoveryListingStaysOnOpenedPathAfterConfigReload(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	cfg := defaultConfig()
	cfg.SourcePath = filepath.Join(dir, "config.json")
	cfg.Identity.DBPath = filepath.Join(dir, "opened.db")
	a := New(cfg)
	opened, err := store.NewForTest(cfg.Identity.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	if _, err := a.activateDatabaseFormat(t.Context(), *cfg, opened); err != nil {
		t.Fatal(err)
	}
	a.live.Store(true) // exercise the real reload, without starting producers
	next := a.configSnapshot()
	next.Identity.DBPath = filepath.Join(dir, "next-boot.db")
	if _, err := saveConfig(&next); err != nil {
		t.Fatal(err)
	}
	a.reloadConfig()
	if got := a.configSnapshot().Identity.DBPath; got != next.Identity.DBPath {
		t.Fatalf("fixture did not publish the next boot's configuration: %s", got)
	}
	retained := filepath.Join(dir, ".opened.db.format-fixture")
	if err := os.Mkdir(retained, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, ".next-boot.db.format-fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	if got := a.databaseState().Recovery; !slices.Equal(got, []string{retained}) {
		t.Fatalf("reload redirected recovery paths: %v", got)
	}
}
