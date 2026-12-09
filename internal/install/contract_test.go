package install_test

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/app"
	"github.com/aiii-dot-id/aii-os/internal/install"
)

// A slot is only a slot if the runtime will actually boot it. Nothing
// otherwise binds the installer's idea of a config to the runtime's:
// config_load refuses unknown fields, so the day a key is renamed or
// cut, `aii init` starts writing a config that every new identity dies
// on — and it would surface in a person's hands rather than here.
//
// This is the one test that fails when those two drift apart. It has
// already had a near miss: identity.name was cut from the config while
// the installer was being written, and the embedded default happened to
// have been updated in the same change.
func TestCreatedSlotConfigLoadsInTheRuntime(t *testing.T) {
	root := t.TempDir()
	dir, err := install.Create(root, 0)
	if err != nil {
		t.Fatal(err)
	}

	path := install.ConfigPathIn(dir)
	// LoadConfig creates defaults when a path is missing. Require the
	// installer's actual bytes before using it as the contract witness.
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("installer did not write its config: %v", err)
	}
	cfg, err := app.LoadConfig(path)
	if err != nil {
		raw, _ := os.ReadFile(path)
		t.Fatalf("the runtime refuses the config `aii init` writes: %v\n\nconfig was:\n%s", err, raw)
	}

	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(before) {
		t.Fatalf("loading the installed config changed it: %v", err)
	}
	if cfg.SourcePath != path {
		t.Fatalf("loaded %q, want the installer's %q", cfg.SourcePath, path)
	}
	if _, err := os.Stat(filepath.Join(dir, install.ConfigFileName)); !os.IsNotExist(err) {
		t.Fatalf("fresh slot acquired a second config: %v", err)
	}

	// And it must be pointed at the slot it was created in, not at
	// whatever directory the process happens to be sitting in.
	if cfg.Dashboard.Port != install.Port(0) {
		t.Fatalf("created config serves on %d, want %d", cfg.Dashboard.Port, install.Port(0))
	}

	// LOADING WITHOUT ERROR IS NOT ENOUGH, and this test learned that
	// the hard way: it passed while every slot it created was
	// unbirthable. The template ships the identity paths as empty
	// strings, LoadConfig treats an explicit empty as an operator
	// value, and genesis.Birth then refuses with "key, ledger, and db
	// paths are required". A config that parses but resolves nowhere is
	// exactly the shape that gets through a weak assertion.
	if cfg.Identity.LedgerPath == "" || cfg.Identity.DBPath == "" || cfg.Identity.KeyPath == "" {
		t.Fatalf("the slot config resolves no identity paths — birth would refuse it: ledger=%q db=%q key=%q",
			cfg.Identity.LedgerPath, cfg.Identity.DBPath, cfg.Identity.KeyPath)
	}
	// Relative, so they land inside the slot rather than wherever the
	// process happens to run (the ENTIRELY LOCAL law).
	for name, p := range map[string]string{
		"ledger": cfg.Identity.LedgerPath,
		"db":     cfg.Identity.DBPath,
		"key":    cfg.Identity.KeyPath,
	} {
		if filepath.IsAbs(p) {
			t.Fatalf("%s path is absolute (%q) — it would escape the slot", name, p)
		}
	}
}

// Every slot number a person can reach, not just the first.
func TestEverySlotConfigLoads(t *testing.T) {
	root := t.TempDir()
	for n := 0; n < 3; n++ {
		dir, err := install.Create(root, n)
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := app.LoadConfig(install.ConfigPathIn(dir))
		if err != nil {
			t.Fatalf("slot %d writes a config the runtime refuses: %v", n, err)
		}
		if cfg.Dashboard.Port != install.Port(n) {
			t.Fatalf("slot %d serves on %d, want %d", n, cfg.Dashboard.Port, install.Port(n))
		}
		if cfg.Identity.LedgerPath == "" || cfg.Identity.DBPath == "" || cfg.Identity.KeyPath == "" {
			t.Fatalf("slot %d resolves no identity paths — birth would refuse it", n)
		}
	}
}

// A non-missing error on config/config.json (or on a pre-move config.json)
// must stay pointed at the unreadable file so the caller refuses with the
// read error, rather than falling back to an older config beside the binary
// or treating an unreadable pre-move config as a fresh install.
func TestConfigReadErrorDoesNotFallBackToOlderConfig(t *testing.T) {
	const (
		slot    = 3
		oldPort = 9123
	)
	older := []byte(`{"dashboard":{"port":9123}}`)

	t.Run("unreadable config/config.json refuses instead of loading older config.json", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, install.ConfigFileName), older, 0o600); err != nil {
			t.Fatal(err)
		}
		cfgDir := filepath.Join(dir, install.ConfigDirName)
		if err := os.MkdirAll(cfgDir, 0o700); err != nil {
			t.Fatal(err)
		}
		inDir := filepath.Join(cfgDir, install.ConfigFileName)
		if err := os.Symlink(install.ConfigFileName, inDir); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("symlink unavailable without privilege on windows: %v", err)
			}
			t.Fatal(err)
		}
		if got := install.ConfigPathIn(dir); got != inDir {
			t.Errorf("ConfigPathIn(%q) = %q, want %q (fell back to older config)", dir, got, inDir)
		}
		if cfg, err := app.ReadConfig(install.ConfigPathIn(dir)); err == nil {
			t.Errorf("ReadConfig succeeded by loading older config (port %d), want error", cfg.Dashboard.Port)
		}
		if cfg, err := app.LoadConfig(install.ConfigPathIn(dir)); err == nil {
			t.Errorf("LoadConfig succeeded by loading older config (port %d), want error", cfg.Dashboard.Port)
		}
		if got := install.ConfiguredPort(dir, slot); got == oldPort {
			t.Errorf("ConfiguredPort loaded older config port %d on read error", got)
		}
	})

	t.Run("non-directory config/ refuses instead of loading older config.json", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, install.ConfigFileName), older, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, install.ConfigDirName), []byte("not a directory"), 0o600); err != nil {
			t.Fatal(err)
		}
		inDir := filepath.Join(dir, install.ConfigDirName, install.ConfigFileName)
		if got := install.ConfigPathIn(dir); got != inDir {
			t.Errorf("ConfigPathIn(%q) = %q, want %q (fell back to older config)", dir, got, inDir)
		}
		_, rerr := app.ReadConfig(inDir)
		cfg, lerr := app.LoadConfig(install.ConfigPathIn(dir))
		t.Logf("ReadConfig: %v; LoadConfig: %v", rerr, lerr)
		if lerr == nil {
			t.Errorf("LoadConfig succeeded by loading older config (port %d), want error", cfg.Dashboard.Port)
		}
		// Refused at read time, not taken for a first install that then
		// could not write its defaults.
		if errors.Is(rerr, fs.ErrNotExist) || errors.Is(lerr, fs.ErrNotExist) || strings.Contains(fmt.Sprint(lerr), "cannot write default config") {
			t.Errorf("the config was read as missing, so boot would take it for a first install: read %v, load %v", rerr, lerr)
		}
		if b, err := os.ReadFile(filepath.Join(dir, install.ConfigDirName)); err != nil || string(b) != "not a directory" {
			t.Errorf("the file where the config folder belongs was changed: %q %v", b, err)
		}
	})

	t.Run("unreadable pre-move config.json refuses instead of creating firstboot config", func(t *testing.T) {
		dir := t.TempDir()
		beside := filepath.Join(dir, install.ConfigFileName)
		if err := os.Symlink(install.ConfigFileName, beside); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("symlink unavailable without privilege on windows: %v", err)
			}
			t.Fatal(err)
		}
		if got := install.ConfigPathIn(dir); got != beside {
			t.Errorf("ConfigPathIn(%q) = %q, want %q", dir, got, beside)
		}
		if _, err := app.LoadConfig(install.ConfigPathIn(dir)); err == nil {
			t.Errorf("LoadConfig succeeded by creating firstboot config over unreadable pre-move config, want error")
		}
	})
}
