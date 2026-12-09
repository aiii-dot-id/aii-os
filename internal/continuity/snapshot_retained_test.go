package continuity

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/fileperm"
)

func answerRetained(t *testing.T, open, links []string) {
	t.Helper()
	prev := retainedClosed
	t.Cleanup(func() { retainedClosed = prev })
	retainedClosed = func(path string) (bool, error) {
		for _, n := range links {
			if filepath.Base(path) == n {
				return false, fmt.Errorf("open %s: %w", path, fileperm.ErrLinkOrJunction)
			}
		}
		for _, n := range open {
			if filepath.Base(path) == n {
				return false, nil
			}
		}
		return true, nil
	}
}

func TestTheGuardNamesARetainedBackupThatStaysOpen(t *testing.T) {
	data := filepath.Join(t.TempDir(), "data")
	if err := fileperm.MkdirOwnerOnly(data); err != nil {
		t.Fatal(err)
	}
	backups := filepath.Join(data, BackupsDirName)
	if err := fileperm.MkdirOwnerOnly(backups); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"plain-2026-10-01", "sealed.age", "linked"} {
		if err := os.WriteFile(filepath.Join(backups, name), []byte("retained"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	answerRetained(t, nil, nil)
	if ok, why, err := DataDirAcceptedForBackups(data); err != nil || !ok {
		t.Fatalf("control: every retained backup closed: ok=%v why=%q err=%v; want accepted", ok, why, err)
	}

	answerRetained(t, []string{"sealed.age"}, nil)
	ok, why, err := DataDirAcceptedForBackups(data)
	want := filepath.Join(BackupsDirName, "sealed.age")
	if err != nil || ok || !strings.Contains(why, want) || !strings.Contains(why, "could not be closed") {
		t.Fatalf("A RETAINED BACKUP OPEN TO OTHER ACCOUNTS WAS ACCEPTED, or not named: ok=%v why=%q err=%v", ok, why, err)
	}

	answerRetained(t, nil, []string{"linked"})
	ok, why, err = DataDirAcceptedForBackups(data)
	if err != nil || ok || !strings.Contains(why, filepath.Join(BackupsDirName, "linked")) || !strings.Contains(why, "link or a junction") {
		t.Fatalf("A LINK OR A JUNCTION IN THE BACKUPS FOLDER WAS ACCEPTED, or not named: ok=%v why=%q err=%v", ok, why, err)
	}
}

func TestNoSnapshotIsWrittenWhileARetainedBackupStaysOpen(t *testing.T) {
	a, _, _ := maintApp(t)
	_, recipient := hostSnapshotKey(t, a)
	checkedEscrow(t, a, a.door.kp, recipient)
	dir := a.backupsDir(a.configSnapshot())
	a.continuity.runMaintenance(t.Context())
	_, before := snapshotsIn(t, dir)
	if len(before) != 1 {
		t.Fatalf("fixture: %v", before)
	}
	retained := "retained-from-0.2.2"
	if err := os.Mkdir(filepath.Join(dir, retained), 0o700); err != nil {
		t.Fatal(err)
	}
	answerRetained(t, []string{retained}, nil)
	nextSecond()
	a.continuity.runMaintenance(t.Context())
	_, after := snapshotsIn(t, dir)
	if len(after) != 1 || after[0] != before[0] {
		t.Fatalf("A SNAPSHOT WAS WRITTEN WHILE A RETAINED BACKUP STAYED OPEN, or the good one is gone: before %v after %v", before, after)
	}
	if !operatorWasTold(t, a, filepath.Join(BackupsDirName, retained)) {
		t.Fatal("the operator was not told which retained backup stops the snapshot")
	}
}
