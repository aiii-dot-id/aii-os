//go:build linux

package app

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

var nobody = &syscall.Credential{Uid: 65534, Gid: 65534, Groups: []uint32{}}

func TestASecondAccountCannotReadARetainedPlaintextBackupAfterTheStart(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("reading as a second account needs root")
	}
	cfg, data := openDataHome(t)

	home := filepath.Dir(data)
	for _, dir := range []string{filepath.Dir(home), home} {
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	snap := filepath.Join(data, "backups", "2026-10-01T00-00-00Z")
	if err := os.MkdirAll(snap, 0o755); err != nil {
		t.Fatal(err)
	}
	ledger := filepath.Join(snap, "ledger.jsonl")
	const sentinel = "SENTINEL item5 retained plaintext\n"
	if err := os.WriteFile(ledger, []byte(sentinel), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, p := range []struct {
		path string
		mode os.FileMode
	}{{data, 0o755}, {filepath.Dir(snap), 0o755}, {snap, 0o755}, {ledger, 0o644}} {
		if err := os.Chmod(p.path, p.mode); err != nil {
			t.Fatal(err)
		}
	}

	before := readAs(ledger, nobody)
	t.Logf("SECOND_ACCOUNT_BEFORE=%s", before.kind)
	if before.kind != "read" || string(before.bytes) != sentinel {
		t.Fatalf("control: before the close the second account's read of %s was %+v; want read with the sentinel (is a folder above it, such as TMPDIR, closed to others?)", ledger, before)
	}

	claimForTest(t, New(cfg), cfg)

	after := readAs(ledger, nobody)
	t.Logf("SECOND_ACCOUNT_AFTER=%s", after.kind)
	switch after.kind {
	case "denied":
	case "read":
		t.Fatalf("A SECOND ACCOUNT STILL READS A RETAINED PLAINTEXT BACKUP AFTER THE START CLOSED %s: %q", data, after.bytes)
	default:
		t.Fatalf("the second account's probe after the close failed, so nothing is shown: %s", after.detail)
	}
	got, err := os.ReadFile(ledger)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		t.Fatalf("the retained file %s is missing after the start", ledger)
	case err != nil:
		t.Fatalf("the retained file %s could not be read as root: %v", ledger, err)
	case string(got) != sentinel:
		t.Fatalf("what the retained file holds changed: %q", got)
	}
	st, err := os.Stat(data)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o700 {
		t.Fatalf("the data folder is %o after the start; want 700", st.Mode().Perm())
	}
	if st, err := os.Stat(ledger); err != nil || st.Mode().Perm() != 0o644 {
		t.Fatalf("the retained file's mode changed (%v, %v); on Linux only the data folder is closed", st, err)
	}
}
