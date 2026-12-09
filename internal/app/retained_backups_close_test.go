package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/fileperm"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

const saidRetained = "that other accounts could read"

func saidRetainedClosed(n int) string {
	return fmt.Sprintf("the start closed %d retained %s %s", n, backupsNoun(n), saidRetained)
}

func mkdirBackups(t *testing.T, data string) string {
	t.Helper()
	backups := filepath.Join(data, "backups")
	if err := os.Mkdir(backups, 0o700); err != nil {
		t.Fatal(err)
	}
	return backups
}

func TestAStartSaysNothingOfRetainedBackupsWhenThereAreNone(t *testing.T) {
	cfg, data := openDataHome(t)
	mkdirBackups(t, data)
	asked := 0
	prev := closeRetained
	t.Cleanup(func() { closeRetained = prev })
	closeRetained = func(path string) (bool, error) {
		asked++
		return prev(path)
	}
	a := New(cfg)
	logs := logsink.CaptureForTest(t)
	claimForTest(t, a, cfg)
	if asked != 0 {
		t.Fatalf("the close of a retained backup was asked %d times in an empty backups folder", asked)
	}
	if logs.Contains(saidRetained) {
		t.Fatalf("A START SPOKE OF RETAINED BACKUPS IN AN EMPTY BACKUPS FOLDER:\n%s", logs.String())
	}
	if !logs.Contains(saidClosed) || logs.Contains(saidCannotHold) {
		t.Fatalf("the guard did not accept the closed folder with an empty backups folder:\n%s", logs.String())
	}
}

func TestTheStartCountsOnlyTheRetainedBackupsItClosed(t *testing.T) {
	answers := map[string]struct {
		changed bool
		err     error
	}{
		"plain-2026-10-01":     {true, nil},
		"plain-2026-10-02.age": {true, nil},
		"already-closed.age":   {false, nil},
		"half-closed":          {true, errors.New("a file inside could not be closed, for the test")},
	}
	cfg, data := openDataHome(t)
	backups := mkdirBackups(t, data)
	for name := range answers {
		if err := os.WriteFile(filepath.Join(backups, name), []byte("retained"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	asked := map[string]int{}
	prev := closeRetained
	t.Cleanup(func() { closeRetained = prev })
	closeRetained = func(path string) (bool, error) {
		if filepath.Dir(path) != backups {
			t.Errorf("the close was asked of %s, which is not directly in %s", path, backups)
		}
		name := filepath.Base(path)
		asked[name]++
		return answers[name].changed, answers[name].err
	}
	a := New(cfg)
	logs := logsink.CaptureForTest(t)
	claimForTest(t, a, cfg)
	for name := range answers {
		if asked[name] != 1 {
			t.Errorf("the close of %s was asked %d times; want once", name, asked[name])
		}
	}
	if !logs.Contains(saidRetainedClosed(2)) {
		t.Fatalf("THE START DID NOT SAY IT CLOSED 2 RETAINED BACKUPS (%q):\n%s", saidRetainedClosed(2), logs.String())
	}
	if logs.Contains("closed 3 retained") || logs.Contains("closed 4 retained") {
		t.Fatalf("the count took in an entry left as it was, or one that could not be closed:\n%s", logs.String())
	}
}

func TestARetainedBackupIsCountedOnlyWhenItReadsClosedAfterItsClose(t *testing.T) {
	cfg, data := openDataHome(t)
	backups := mkdirBackups(t, data)
	for _, name := range []string{"verified.age", "still-open"} {
		if err := os.WriteFile(filepath.Join(backups, name), []byte("retained"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	prevClose, prevNow := closeRetained, retainedClosedNow
	t.Cleanup(func() { closeRetained, retainedClosedNow = prevClose, prevNow })
	closeRetained = func(string) (bool, error) { return true, nil }
	verified := map[string]int{}
	retainedClosedNow = func(path string) (bool, error) {
		verified[filepath.Base(path)]++
		return filepath.Base(path) == "verified.age", nil
	}
	a := New(cfg)
	logs := logsink.CaptureForTest(t)
	claimForTest(t, a, cfg)
	if verified["verified.age"] != 1 || verified["still-open"] != 1 {
		t.Fatalf("each closed entry was read back %v; want once each", verified)
	}
	if !logs.Contains(saidRetainedClosed(1)) {
		t.Fatalf("A RETAINED BACKUP THAT STILL READS OPEN WAS COUNTED, or the closed one was not (%q):\n%s", saidRetainedClosed(1), logs.String())
	}
}

func TestARefusedDataFolderLeavesItsRetainedBackupsUntouched(t *testing.T) {
	for _, c := range []struct {
		name string
		err  error
		said string
	}{
		{"a close that failed", errors.New("refused for the test"), saidNotClosable},
		{"a folder of another account", fmt.Errorf("%w: for the test", fileperm.ErrOwnedByAnother), saidCannotHold},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg, data := openDataHome(t)
			backups := mkdirBackups(t, data)
			if err := os.WriteFile(filepath.Join(backups, "open.age"), []byte("retained"), 0o600); err != nil {
				t.Fatal(err)
			}
			prevDir, prevClose, prevHold := closeDataDir, closeRetained, holdRetainedRoots
			t.Cleanup(func() { closeDataDir, closeRetained, holdRetainedRoots = prevDir, prevClose, prevHold })
			closeDataDir = func(string) (bool, error) { return false, c.err }
			if c.said == saidCannotHold {
				prevAccepted := dataDirAccepted
				t.Cleanup(func() { dataDirAccepted = prevAccepted })
				dataDirAccepted = func(string) (bool, string, error) { return false, "the reason the guard gives", nil }
			}
			touched := 0
			closeRetained = func(string) (bool, error) { touched++; return true, nil }
			holdRetainedRoots = func(string, string) (func(), error) { touched++; return func() {}, nil }
			a := New(cfg)
			logs := logsink.CaptureForTest(t)
			claimForTest(t, a, cfg)
			if touched != 0 {
				t.Fatalf("A REFUSED DATA FOLDER'S BACKUPS WERE ENTERED (%d calls)", touched)
			}
			if !logs.Contains(c.said) || logs.Contains(saidRetained) {
				t.Fatalf("the start did not give the existing refusal (%q), or spoke of retained backups:\n%s", c.said, logs.String())
			}
		})
	}
}

func TestTheRootsAreHeldThroughEveryClose(t *testing.T) {
	cfg, data := openDataHome(t)
	backups := mkdirBackups(t, data)
	for _, name := range []string{"one.age", "two.age"} {
		if err := os.WriteFile(filepath.Join(backups, name), []byte("retained"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	prevClose, prevHold := closeRetained, holdRetainedRoots
	t.Cleanup(func() { closeRetained, holdRetainedRoots = prevClose, prevHold })
	held, released, asked := 0, 0, 0
	holdRetainedRoots = func(d, b string) (func(), error) {
		if d != data || b != backups {
			t.Errorf("the hold was asked of %s and %s; want %s and %s", d, b, data, backups)
		}
		held++
		return func() { released++ }, nil
	}
	closeRetained = func(string) (bool, error) {
		asked++
		if held != 1 || released != 0 {
			t.Errorf("AN ENTRY WAS CLOSED WITH THE ROOTS NOT HELD (held %d, released %d)", held, released)
		}
		return false, nil
	}
	claimForTest(t, New(cfg), cfg)
	if asked != 2 || held != 1 || released != 1 {
		t.Fatalf("asked %d, held %d, released %d; want 2, 1, 1", asked, held, released)
	}

	cfg, data = openDataHome(t)
	mkdirBackups(t, data)
	if err := os.WriteFile(filepath.Join(data, "backups", "one.age"), []byte("retained"), 0o600); err != nil {
		t.Fatal(err)
	}
	asked = 0
	holdRetainedRoots = func(string, string) (func(), error) {
		return nil, fmt.Errorf("%w: for the test", fileperm.ErrOwnedByAnother)
	}
	claimForTest(t, New(cfg), cfg)
	if asked != 0 {
		t.Fatalf("A ROOT THE HOLD REFUSED WAS ENTERED: %d entries asked", asked)
	}
}

const saidLeftAsItIs = "was left as it is, because closing it would also change a file that has another name"

func TestADataFolderWhoseCloseWouldReachAnotherNameIsLeftAndSaid(t *testing.T) {
	for _, refusal := range []error{fileperm.ErrSharedFile, fileperm.ErrLinkOrJunction} {
		t.Run(refusal.Error(), func(t *testing.T) {
			cfg, data := openDataHome(t)
			backups := mkdirBackups(t, data)
			if err := os.WriteFile(filepath.Join(backups, "open.age"), []byte("retained"), 0o600); err != nil {
				t.Fatal(err)
			}
			prevDir, prevClose := closeDataDir, closeRetained
			t.Cleanup(func() { closeDataDir, closeRetained = prevDir, prevClose })
			closeDataDir = func(dir string) (bool, error) {
				return false, fmt.Errorf("close %s to other accounts: %w", dir, &os.PathError{Op: "close", Path: filepath.Join(dir, "aii.db"), Err: refusal})
			}
			touched := 0
			closeRetained = func(string) (bool, error) { touched++; return true, nil }
			a := New(cfg)
			logs := logsink.CaptureForTest(t)
			claimForTest(t, a, cfg)
			if !logs.Contains(saidLeftAsItIs) || !logs.Contains(refusal.Error()) || logs.Contains(saidNotClosable) || logs.Contains(saidClosed) {
				t.Fatalf("THE START DID NOT SAY WHY THE DATA FOLDER WAS LEFT OPEN:\n%s", logs.String())
			}
			if touched != 0 || logs.Contains(saidRetained) {
				t.Fatalf("a retained backup was entered under a data folder left open (%d)", touched)
			}
		})
	}
}

func TestADataFolderWhoseJunctionCouldNotBeFollowedIsSaidAsUnverified(t *testing.T) {
	cfg, _ := openDataHome(t)
	prevDir := closeDataDir
	t.Cleanup(func() { closeDataDir = prevDir })
	closeDataDir = func(dir string) (bool, error) {
		gone := &os.PathError{Op: "follow link", Path: filepath.Join(dir, "plugins-data", "gone"), Err: fmt.Errorf("%w: %w", fileperm.ErrUnverifiedJunction, os.ErrNotExist)}
		return false, fmt.Errorf("close %s to other accounts: %w", dir, gone)
	}
	a := New(cfg)
	logs := logsink.CaptureForTest(t)
	claimForTest(t, a, cfg)
	if !logs.Contains("was left as it is, because a junction in it could not be followed") || !logs.Contains(filepath.Join("plugins-data", "gone")) {
		t.Fatalf("THE START DID NOT SAY THAT WHERE THE JUNCTION LEADS COULD NOT BE VERIFIED:\n%s", logs.String())
	}
	if logs.Contains("reach through a link or a junction") || logs.Contains(saidLeftAsItIs) || logs.Contains(saidClosed) {
		t.Fatalf("the start said more of the junction than is known, or that the folder was closed:\n%s", logs.String())
	}
}

func TestADataFolderThatChangedWhileItWasBeingClosedIsLeftAndSaid(t *testing.T) {
	cfg, data := openDataHome(t)
	backups := mkdirBackups(t, data)
	if err := os.WriteFile(filepath.Join(backups, "open.age"), []byte("retained"), 0o600); err != nil {
		t.Fatal(err)
	}
	prevDir, prevClose := closeDataDir, closeRetained
	t.Cleanup(func() { closeDataDir, closeRetained = prevDir, prevClose })
	closeDataDir = func(dir string) (bool, error) {
		late := &os.PathError{Op: "close", Path: filepath.Join(dir, "late"), Err: fileperm.ErrChangedDuringClose}
		return false, fmt.Errorf("close %s to other accounts: %w", dir, late)
	}
	touched := 0
	closeRetained = func(string) (bool, error) { touched++; return true, nil }
	a := New(cfg)
	logs := logsink.CaptureForTest(t)
	claimForTest(t, a, cfg)
	if !logs.Contains("was left as it is. The close stopped because the data folder or something inside it changed") || !logs.Contains(filepath.Join(data, "late")) || logs.Contains(saidNotClosable) || logs.Contains(saidClosed) {
		t.Fatalf("THE START DID NOT SAY THAT THE DATA FOLDER CHANGED WHILE IT WAS BEING CLOSED:\n%s", logs.String())
	}
	if touched != 0 || logs.Contains(saidRetained) {
		t.Fatalf("a retained backup was entered under a data folder left open (%d)", touched)
	}
}
