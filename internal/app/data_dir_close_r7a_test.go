package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/fileperm"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

const (
	saidReadBackFailed = "had its permissions changed to close it to other accounts. Reading it back afterwards failed with this error: "
	saidNotKnownClosed = " Whether the folder is now closed to them is not known."

	saidCameDuring = "What it names came while the folder was being closed"

	saidBackupsAgain = " The backup guard accepts the folder, so backups are written into it again."

	saidWholeClosed = "it is now closed to them"
)

var saidOwnPermissions = "Its own permissions now admit only this account" + saidAlsoAdmitted() + ", and what takes its permissions from the folder follows; an entry inside that has permissions of its own keeps them."

func saidAlsoAdmitted() string {
	if runtime.GOOS == "windows" {
		return ", SYSTEM and Administrators"
	}
	return ""
}

func aLateLink(dir string) error {
	return &os.PathError{Op: "open", Path: filepath.Join(dir, "late"), Err: fileperm.ErrLinkOrJunction}
}

func aFailedReadBack(dir string) error {
	return &os.PathError{Op: "read back", Path: dir, Err: errors.New("refused for the test")}
}

func folderLines(logs *logsink.Capture) int {
	n := 0
	for _, l := range logs.Lines() {
		if strings.Contains(l, "The identity's data folder") || strings.Contains(l, "Whether the identity's data folder") {
			n++
		}
	}
	return n
}

func TestAWriteWhoseReadBackFailedIsSaidAsThatAndNotAsSomethingThatCame(t *testing.T) {
	cfg, _ := openDataHome(t)
	said := closedThenFound(t, aFailedReadBack)
	logs := logsink.CaptureForTest(t)
	claimForTest(t, New(cfg), cfg)
	if !logs.Contains(saidReadBackFailed + *said + "." + saidNotKnownClosed) {
		t.Fatalf("THE START DID NOT SAY THAT THE PERMISSIONS WERE CHANGED, THAT READING THEM BACK FAILED, AND THAT WHETHER THE FOLDER IS CLOSED IS NOT KNOWN (%q):\n%s", *said, logs.String())
	}
	if logs.Contains(saidCameDuring) {
		t.Fatalf("A READ BACK THAT FAILED WAS SAID AS SOMETHING THAT CAME WHILE THE FOLDER WAS BEING CLOSED:\n%s", logs.String())
	}
	if logs.Contains(saidLeftAsItWas) || logs.Contains(saidNotClosable) {
		t.Fatalf("the start said the folder was left as it is, or could not be closed:\n%s", logs.String())
	}
}

func TestAFindingThatNamesAnEntryKeepsTheEntrySentence(t *testing.T) {
	cfg, _ := openDataHome(t)
	said := closedThenFound(t, aLateLink)
	logs := logsink.CaptureForTest(t)
	claimForTest(t, New(cfg), cfg)
	if !logs.Contains(saidFoundAfter+*said+". "+saidCameDuring) || logs.Contains(saidReadBackFailed) || logs.Contains(saidNotKnownClosed) {
		t.Fatalf("a link found after the close was not said as something that came while the folder was being closed (%q):\n%s", *said, logs.String())
	}
}

func TestBackupsAreSaidWrittenAgainAfterAFindingOnlyWhenTheGuardAccepts(t *testing.T) {
	for _, f := range []struct {
		name  string
		found func(string) error
	}{{"a link that came", aLateLink}, {"a read back that failed", aFailedReadBack}} {
		for _, g := range []struct {
			name   string
			guard  func(string) (bool, string, error)
			again  bool
			second string
		}{
			{"the guard accepts", func(string) (bool, string, error) { return true, "", nil }, true, ""},
			{"the guard refuses", func(string) (bool, string, error) { return false, "the reason the guard gives", nil }, false,
				saidCannotHold + ": the reason the guard gives. No backup is written into it until that is fixed."},
			{"the guard could not check", func(string) (bool, string, error) { return false, "", errors.New("the guard's own error") }, false,
				"may hold a backup could not be checked: the guard's own error. No backup is written into it until it can be."},
		} {
			t.Run(f.name+", "+g.name, func(t *testing.T) {
				cfg, _ := openDataHome(t)
				said := closedThenFound(t, f.found)
				prev := dataDirAccepted
				t.Cleanup(func() { dataDirAccepted = prev })
				dataDirAccepted = g.guard
				logs := logsink.CaptureForTest(t)
				claimForTest(t, New(cfg), cfg)
				if !logs.Contains(*said) {
					t.Fatalf("control: what the close found was not said (%q):\n%s", *said, logs.String())
				}
				if g.again {
					if !logs.Contains(saidBackupsAgain) || folderLines(logs) != 1 {
						t.Fatalf("THE GUARD ACCEPTS THE FOLDER AND THE LINE DID NOT SAY THAT BACKUPS ARE WRITTEN INTO IT AGAIN (%d lines about the folder, want 1):\n%s", folderLines(logs), logs.String())
					}
					return
				}
				if logs.Contains(saidBackupsAgain) || logs.Contains("backups are written") {
					t.Fatalf("BACKUPS WERE SAID TO BE WRITTEN INTO A FOLDER THE GUARD DID NOT ACCEPT:\n%s", logs.String())
				}
				if !logs.Contains(g.second) || folderLines(logs) != 2 {
					t.Fatalf("the guard's own line was not said after it (%q; %d lines about the folder, want 2):\n%s", g.second, folderLines(logs), logs.String())
				}
			})
		}
	}
}

func TestACleanCloseIsSaidOfTheFoldersOwnPermissionsAndWhatInherits(t *testing.T) {
	cfg, data := openDataHome(t)
	logs := logsink.CaptureForTest(t)
	claimForTest(t, New(cfg), cfg)
	if ok, err := fileperm.IsOwnerOnlyDir(data); err != nil || !ok {
		t.Fatalf("control: the start did not close the folder (%v, %v)", ok, err)
	}
	if logs.Contains(saidWholeClosed) {
		t.Fatalf("THE WHOLE FOLDER WAS SAID TO BE CLOSED TO OTHER ACCOUNTS, WHICH THE CLOSE DOES NOT ESTABLISH OF AN ENTRY WITH PERMISSIONS OF ITS OWN:\n%s", logs.String())
	}
	if !logs.Contains(saidOwnPermissions) || !logs.Contains(saidClosed) || folderLines(logs) != 1 {
		t.Fatalf("the start did not say that the folder's own permissions now admit only this account, what follows them, and that backups can be written again (%d lines about the folder, want 1):\n%s", folderLines(logs), logs.String())
	}
}

func TestASecondClaimInTheSameProcessFindsTheFolderClosedAndSaysNothingMoreOfTheFinding(t *testing.T) {
	cfg, data := openDataHome(t)
	backups := mkdirBackups(t, data)
	if err := os.WriteFile(filepath.Join(backups, "open.age"), []byte("retained"), 0o600); err != nil {
		t.Fatal(err)
	}
	prevDir, prevClose, prevNow := closeDataDir, closeRetained, retainedClosedNow
	t.Cleanup(func() { closeDataDir, closeRetained, retainedClosedNow = prevDir, prevClose, prevNow })
	var answers []string
	closeDataDir = func(dir string) (bool, error) {
		changed, err := prevDir(dir)
		answers = append(answers, fmt.Sprintf("%v %v", changed, err))
		if err != nil || !changed {
			return changed, err
		}
		return true, fmt.Errorf("read back %s after closing it: %w", dir, aLateLink(dir))
	}
	var asked []string
	closeRetained = func(path string) (bool, error) { asked = append(asked, path); return true, nil }
	retainedClosedNow = func(string) (bool, error) { return true, nil }
	logs := logsink.CaptureForTest(t)

	a := New(cfg)
	first, err := a.claimStartup(filepath.Dir(cfg.Identity.LedgerPath), cfg.Identity.DBPath)
	if err != nil {
		t.Fatalf("the first claim: %v", err)
	}
	t.Cleanup(first)
	if len(asked) != 0 || !logs.Contains(saidFoundAfter) || !logs.Contains(filepath.Join(data, "late")) {
		t.Fatalf("control: the first claim did not say what its close found, or entered a retained backup (%v):\n%s", asked, logs.String())
	}
	logs.Reset()

	second, err := a.claimStartup(filepath.Dir(cfg.Identity.LedgerPath), cfg.Identity.DBPath)
	if err != nil {
		t.Fatalf("the second claim in the same process: %v", err)
	}
	t.Cleanup(second)
	if len(answers) != 2 || answers[0] != "true <nil>" || answers[1] != "false <nil>" {
		t.Fatalf("the real close answered %q over the two claims; want [true <nil>, false <nil>]: closed by the first, found closed by the second", answers)
	}
	if logs.Contains(filepath.Join(data, "late")) || logs.Contains("had its permissions changed") || logs.Contains(saidLeftAsItWas) || folderLines(logs) != 0 {
		t.Fatalf("the second claim spoke again of the folder or of what the first found:\n%s", logs.String())
	}
	if len(asked) != 1 || asked[0] != filepath.Join(backups, "open.age") || !logs.Contains(saidRetainedClosed(1)) {
		t.Fatalf("the second claim in the same process did not enter the retained backups of the folder it found closed (asked %v):\n%s", asked, logs.String())
	}
}
