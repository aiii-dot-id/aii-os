//go:build windows

package continuity

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/fileperm"
)

func TestTheGuardReadsARetainedBackupsOwnGrants(t *testing.T) {
	setup := func(t *testing.T) (data, backups string) {
		data = filepath.Join(t.TempDir(), "data")
		if err := fileperm.MkdirOwnerOnly(data); err != nil {
			t.Fatal(err)
		}
		backups = filepath.Join(data, BackupsDirName)
		if err := os.Mkdir(backups, 0o700); err != nil {
			t.Fatal(err)
		}
		return data, backups
	}
	t.Run("a file with a grant of its own", func(t *testing.T) {
		data, backups := setup(t)
		snap := filepath.Join(backups, "2026-10-01T00-00-00Z")
		if err := fileperm.MkdirOwnerOnly(snap); err != nil {
			t.Fatal(err)
		}
		ledger := filepath.Join(snap, "ledger.jsonl")
		if err := os.WriteFile(ledger, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if ok, why, err := DataDirAcceptedForBackups(data); err != nil || !ok {
			t.Fatalf("control: a closed retained snapshot: ok=%v why=%q err=%v", ok, why, err)
		}
		grantUsersRead(t, ledger)
		ok, why, err := DataDirAcceptedForBackups(data)
		if err != nil || ok || !strings.Contains(why, filepath.Join(BackupsDirName, "2026-10-01T00-00-00Z")) {
			t.Fatalf("A RETAINED SNAPSHOT WITH AN OPEN FILE INSIDE WAS ACCEPTED, or not named: ok=%v why=%q err=%v", ok, why, err)
		}
	})
	t.Run("an open entry holding a file with another name", func(t *testing.T) {
		data, backups := setup(t)
		snap := filepath.Join(backups, "2026-10-01T00-00-00Z")
		if err := os.Mkdir(snap, 0o700); err != nil {
			t.Fatal(err)
		}
		outside := filepath.Join(t.TempDir(), "outside.jsonl")
		if err := os.WriteFile(outside, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(outside, filepath.Join(snap, "ledger.jsonl")); err != nil {
			t.Skipf("no second name can be made here: %v", err)
		}
		open := filepath.Join(snap, "aii.db")
		if err := os.WriteFile(open, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		grantUsersRead(t, open)
		ok, why, err := DataDirAcceptedForBackups(data)
		if err != nil || ok || !strings.Contains(why, filepath.Join(BackupsDirName, "2026-10-01T00-00-00Z")) || !strings.Contains(why, "also has another file name") {
			t.Fatalf("AN OPEN ENTRY HOLDING A SHARED FILE WAS ACCEPTED, or not named: ok=%v why=%q err=%v", ok, why, err)
		}
	})
	t.Run("a junction", func(t *testing.T) {
		data, backups := setup(t)
		target := filepath.Join(t.TempDir(), "elsewhere")
		if err := os.Mkdir(target, 0o700); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(backups, "linked")
		if out, err := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe"), "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
			t.Fatalf("a junction: %v: %s", err, out)
		}
		ok, why, err := DataDirAcceptedForBackups(data)
		if err != nil || ok || !strings.Contains(why, filepath.Join(BackupsDirName, "linked")) || !strings.Contains(why, "link or a junction") {
			t.Fatalf("A JUNCTION IN THE BACKUPS FOLDER WAS ACCEPTED, or not named: ok=%v why=%q err=%v", ok, why, err)
		}
	})
}
