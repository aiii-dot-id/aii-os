package app

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/fileperm"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

func openDataHome(t *testing.T) (*Config, string) {
	t.Helper()
	home := t.TempDir()
	data := filepath.Join(home, "data")
	if err := os.Mkdir(data, 0o750); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(data, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	if ok, err := fileperm.IsOwnerOnlyDir(data); err != nil || ok {
		t.Fatalf("control: %s reads as closed (%v, %v); the checks below would prove nothing", data, ok, err)
	}
	cfg := defaultConfig()
	cfg.SourcePath = filepath.Join(home, "config.json")
	cfg.Logs.Dir = filepath.Join(home, "log")
	cfg.Identity.KeyPath = filepath.Join(data, "identity.sec")
	cfg.Identity.LedgerPath = filepath.Join(data, "ledger.jsonl")
	cfg.Identity.DBPath = filepath.Join(data, "aii.db")
	return cfg, data
}

func claimForTest(t *testing.T, a *App, cfg *Config) {
	t.Helper()
	release, err := a.claimStartup(filepath.Dir(cfg.Identity.LedgerPath), cfg.Identity.DBPath)
	if err != nil {
		t.Fatalf("the start's claims: %v", err)
	}
	t.Cleanup(release)
}

const (
	saidClosed      = "backups can be written into it again"
	saidCannotHold  = "cannot hold a backup"
	saidNotClosable = "could not be closed"
)

func TestAStartClosesTheDataFolderAnOlderVersionLeftOpen(t *testing.T) {
	cfg, data := openDataHome(t)
	a := New(cfg)
	logs := logsink.CaptureForTest(t)
	claimForTest(t, a, cfg)
	if ok, err := fileperm.IsOwnerOnlyDir(data); err != nil || !ok {
		t.Fatalf("A START LEFT THE IDENTITY'S DATA FOLDER OPEN TO OTHER ACCOUNTS (%v, %v): no backup of it can be written", ok, err)
	}
	if !logs.Contains(saidClosed) || logs.Contains(saidCannotHold) {
		t.Fatalf("the start did not say it closed the folder, or said it cannot hold a backup:\n%s", logs.String())
	}
}

func TestASuccessIsSaidOnlyWhenTheBackupGuardAcceptsTheFolder(t *testing.T) {
	cfg, data := openDataHome(t)
	prev := dataDirAccepted
	t.Cleanup(func() { dataDirAccepted = prev })
	asked := ""
	dataDirAccepted = func(dir string) (bool, string, error) {
		asked = dir
		return false, "the reason the guard gives", nil
	}
	a := New(cfg)
	logs := logsink.CaptureForTest(t)
	claimForTest(t, a, cfg)
	if asked != data {
		t.Fatalf("the guard was asked of %q; want the data folder %q", asked, data)
	}
	if logs.Contains(saidClosed) || !logs.Contains(saidCannotHold+": the reason the guard gives") {
		t.Fatalf("A START SAID BACKUPS CAN BE WRITTEN WHERE THE GUARD REFUSES, or did not say why not:\n%s", logs.String())
	}
}

func TestAStartLeavesALedgerFolderElsewhereAsItIs(t *testing.T) {
	cfg, data := openDataHome(t)
	elsewhere := filepath.Join(filepath.Dir(data), "kept-elsewhere")
	if err := os.Mkdir(elsewhere, 0o750); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(elsewhere, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	cfg.Identity.LedgerPath = filepath.Join(elsewhere, "ledger.jsonl")
	cfg.Identity.DBPath = filepath.Join(elsewhere, "aii.db")
	claimForTest(t, New(cfg), cfg)
	for _, dir := range []string{elsewhere, data} {
		if ok, err := fileperm.IsOwnerOnlyDir(dir); err != nil || ok {
			t.Fatalf("the start changed %s (closed=%v, %v); only the standard folder holding the ledger is closed", dir, ok, err)
		}
	}
}

func TestADataFolderThatCannotBeClosedDoesNotStopTheStart(t *testing.T) {
	cfg, data := openDataHome(t)
	prev := closeDataDir
	t.Cleanup(func() { closeDataDir = prev })
	called := 0
	closeDataDir = func(dir string) (bool, error) {
		called++
		return false, errors.New("refused for the test")
	}
	a := New(cfg)
	logs := logsink.CaptureForTest(t)
	claimForTest(t, a, cfg)
	if !logs.Contains(saidNotClosable) || logs.Contains(saidClosed) {
		t.Fatalf("the start did not say the folder could not be closed:\n%s", logs.String())
	}
	if called != 1 {
		t.Fatalf("the close was asked %d times; want once", called)
	}
	if ok, err := fileperm.IsOwnerOnlyDir(data); err != nil || ok {
		t.Fatalf("control: the folder reads as closed (%v, %v)", ok, err)
	}
}

func TestAStartDoesNotSayBackupsWorkWhenTheBackupsEntryIsAFile(t *testing.T) {
	cfg, data := openDataHome(t)
	if err := os.WriteFile(filepath.Join(data, "backups"), []byte("not a folder"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := New(cfg)
	logs := logsink.CaptureForTest(t)
	claimForTest(t, a, cfg)
	if ok, err := fileperm.IsOwnerOnlyDir(data); err != nil || !ok {
		t.Fatalf("control: the start did not close the data folder (%v, %v); the check below would prove nothing", ok, err)
	}
	if logs.Contains(saidClosed) || !logs.Contains(saidCannotHold+": its backups folder is a link or a file") {
		t.Fatalf("A START SAID BACKUPS CAN BE WRITTEN WHERE THE BACKUPS ENTRY IS A FILE, or did not say why not:\n%s", logs.String())
	}
}
