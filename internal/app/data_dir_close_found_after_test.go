package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/fileperm"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

const (
	saidFoundAfter = "had its permissions changed to close it to other accounts. The check made afterwards found this: "

	saidLeftAsItWas = "was left as it is"
)

func closedThenFound(t *testing.T, found func(dir string) error) *string {
	t.Helper()
	prev := closeDataDir
	t.Cleanup(func() { closeDataDir = prev })
	said := new(string)
	closeDataDir = func(dir string) (bool, error) {
		if changed, err := prev(dir); err != nil || !changed {
			t.Fatalf("control: the real close of %s answered %v, %v; want true, nil", dir, changed, err)
		}
		f := found(dir)
		err := fmt.Errorf("read back %s after closing it: %w", dir, f)
		*said = err.Error()

		if pe := partOf(f, fileperm.ErrLinkOrJunction, fileperm.ErrSharedFile, fileperm.ErrEntryOfAnother, fileperm.ErrEntryUnexamined, fileperm.ErrRootMoved); pe != nil && error(pe) == f {
			*said = f.Error()
		}
		return true, err
	}
	return said
}

func saidAsFoundAfter(t *testing.T, found func(dir string) error) {
	t.Helper()
	cfg, data := openDataHome(t)
	said := closedThenFound(t, found)
	a := New(cfg)
	logs := logsink.CaptureForTest(t)
	claimForTest(t, a, cfg)
	if *said == "" {
		t.Fatal("control: the close was not asked")
	}
	if ok, err := fileperm.IsOwnerOnlyDir(data); err != nil || !ok {
		t.Fatalf("control: the folder does not read closed (%v, %v)", ok, err)
	}
	if logs.Contains(saidLeftAsItWas) {
		t.Fatalf("A FOLDER WHOSE PERMISSIONS WERE CHANGED WAS SAID TO HAVE BEEN LEFT AS IT IS:\n%s", logs.String())
	}
	if !logs.Contains(saidFoundAfter + *said + ".") {
		t.Fatalf("the start did not say that the folder was closed and what the check afterwards found (%q):\n%s", saidFoundAfter+*said, logs.String())
	}
	if logs.Contains(saidNotClosable) || logs.Contains(saidClosed) || logs.Contains(saidCannotHold) {
		t.Fatalf("the start said that the folder could not be closed, or the plain line of a close that found nothing, or a refusal of the guard's that the guard did not make:\n%s", logs.String())
	}
}

func TestALinkFoundAfterTheFolderWasClosedIsNotSaidAsLeftAsItIs(t *testing.T) {
	saidAsFoundAfter(t, func(dir string) error {
		return &os.PathError{Op: "open", Path: filepath.Join(dir, "late"), Err: fileperm.ErrLinkOrJunction}
	})
}

func TestASecondNameFoundAfterTheFolderWasClosedIsNotSaidAsLeftAsItIs(t *testing.T) {
	saidAsFoundAfter(t, func(dir string) error {
		return &os.PathError{Op: "close", Path: filepath.Join(dir, "aii.db"), Err: fileperm.ErrSharedFile}
	})
}

func TestAReadBackThatFailedAfterTheFolderWasClosedIsNotSaidAsLeftAsItIs(t *testing.T) {
	cfg, data := openDataHome(t)
	said := closedThenFound(t, func(dir string) error {
		return &os.PathError{Op: "read permissions", Path: dir, Err: errors.New("refused for the test")}
	})
	logs := logsink.CaptureForTest(t)
	claimForTest(t, New(cfg), cfg)
	if ok, err := fileperm.IsOwnerOnlyDir(data); err != nil || !ok || *said == "" {
		t.Fatalf("control: the close was not asked, or the folder does not read closed (%v, %v)", ok, err)
	}
	if logs.Contains(saidLeftAsItWas) {
		t.Fatalf("A FOLDER WHOSE PERMISSIONS WERE CHANGED WAS SAID TO HAVE BEEN LEFT AS IT IS:\n%s", logs.String())
	}
	if !logs.Contains("had its permissions changed to close it to other accounts. Reading it back afterwards failed with this error: " + *said + ".") {
		t.Fatalf("the start did not say that the folder's permissions were changed and that reading them back failed (%q):\n%s", *said, logs.String())
	}
	if logs.Contains(saidFoundAfter) || logs.Contains(saidNotClosable) || logs.Contains(saidClosed) || logs.Contains(saidCannotHold) {
		t.Fatalf("the start said the line of a finding that names an entry, or that the folder could not be closed, or the plain line of a close that found nothing, or a refusal the guard did not make:\n%s", logs.String())
	}
}

func TestAFolderWhoseRequiredPermissionsDidNotReadBackIsNotSaidOpenToOtherAccounts(t *testing.T) {
	for _, c := range []struct {
		name    string
		accepts bool
	}{
		{"the guard refuses the folder", false},
		{"the guard accepts the folder", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg, _ := openDataHome(t)
			prev, prevGuard := closeDataDir, dataDirAccepted
			t.Cleanup(func() { closeDataDir, dataDirAccepted = prev, prevGuard })
			said := ""
			closeDataDir = func(dir string) (bool, error) {
				err := fmt.Errorf("%w: %s, read back after closing it", shapeNotReadBackForTest{}, dir)
				said = err.Error()
				return true, err
			}
			dataDirAccepted = func(string) (bool, string, error) {
				if c.accepts {
					return true, "", nil
				}
				return false, "the reason the guard gives", nil
			}
			a := New(cfg)
			logs := logsink.CaptureForTest(t)
			claimForTest(t, a, cfg)
			if said == "" {
				t.Fatal("control: the close was not asked")
			}
			if logs.Contains("was not found closed to other accounts") || logs.Contains(saidNotClosable) || logs.Contains(saidLeftAsItWas) {
				t.Fatalf("A FOLDER WHOSE PERMISSIONS WERE WRITTEN AND DID NOT READ BACK AS REQUIRED WAS SAID OPEN TO OTHER ACCOUNTS, NOT CLOSABLE OR LEFT AS IT IS, NONE OF WHICH WAS SEEN (%q):\n%s", said, logs.String())
			}
			if !logs.Contains("had its permissions changed to close it to other accounts, but the permissions this version requires could not be verified on it afterwards: " + said + ". That does not show that another account can enter the folder; whether one can was not examined.") {
				t.Fatalf("the start did not say that the write happened and that the required permissions could not be verified (%q):\n%s", said, logs.String())
			}
			if c.accepts != logs.Contains(" The backup guard accepts the folder, so backups are written into it again.") {
				t.Fatalf("the guard accepts=%v, and the line about backups being written again does not follow that:\n%s", c.accepts, logs.String())
			}
			if c.accepts == logs.Contains(saidCannotHold+": the reason the guard gives.") {
				t.Fatalf("the guard accepts=%v, and its own refusal line does not follow that:\n%s", c.accepts, logs.String())
			}
		})
	}
}

type shapeNotReadBackForTest struct{}

func (shapeNotReadBackForTest) Error() string { return "the required permissions did not read back" }

func (shapeNotReadBackForTest) Is(target error) bool { return target == fileperm.ErrNotOwnerOnly }

func TestAFolderTheCloseDidNotChangeIsSaidAsBefore(t *testing.T) {
	for _, c := range []struct {
		name  string
		found func(dir string) error
		line  string
	}{
		{"something changed during the close",
			func(dir string) error {
				return &os.PathError{Op: "close", Path: filepath.Join(dir, "late"), Err: fileperm.ErrChangedDuringClose}
			},
			"The identity's data folder %s was not found closed to other accounts as this version requires, and was left as it is. The close stopped because the data folder or something inside it changed: %v. The close changed no permissions. No backup is written into it until it is found closed. Starting the identity again tries the close again."},
		{"a junction that could not be followed",
			func(dir string) error {
				return &os.PathError{Op: "follow link", Path: filepath.Join(dir, "plugins-data", "gone"), Err: fmt.Errorf("%w: %w", fileperm.ErrUnverifiedJunction, os.ErrNotExist)}
			},
			"The identity's data folder %s was not found closed to other accounts as this version requires, and was left as it is, because a junction in it could not be followed: %v. No backup is written into it until it is found closed. To fix it, put back the folder that junction leads to, or remove that one junction, then start the identity again."},
		{"a file with another name",
			func(dir string) error {
				return &os.PathError{Op: "close", Path: filepath.Join(dir, "aii.db"), Err: fileperm.ErrSharedFile}
			},
			"The identity's data folder %s was not found closed to other accounts as this version requires, and was left as it is, because closing it would also change a file that has another name, or reach through a link or a junction: %v. No backup is written into it until it is found closed. To fix it, remove that second name, link or junction from the folder, then start the identity again."},
		{"a link or a junction",
			func(dir string) error {
				return &os.PathError{Op: "open", Path: filepath.Join(dir, "late"), Err: fileperm.ErrLinkOrJunction}
			},
			"The identity's data folder %s was not found closed to other accounts as this version requires, and was left as it is, because closing it would also change a file that has another name, or reach through a link or a junction: %v. No backup is written into it until it is found closed. To fix it, remove that second name, link or junction from the folder, then start the identity again."},
		{"an error of no class",
			func(dir string) error { return errors.New("refused for the test") },
			"The identity's data folder %s was not found closed to other accounts as this version requires, and could not be closed: %v. No backup is written into it until it is found closed. To fix it, make this account the folder's owner and allow it to change the folder's permissions, then start the identity again."},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg, data := openDataHome(t)
			prev := closeDataDir
			t.Cleanup(func() { closeDataDir = prev })
			var cerr error
			closeDataDir = func(dir string) (bool, error) {
				cerr = fmt.Errorf("close %s to other accounts: %w", dir, c.found(dir))
				return false, cerr
			}
			a := New(cfg)
			logs := logsink.CaptureForTest(t)
			claimForTest(t, a, cfg)
			if cerr == nil {
				t.Fatal("control: the close was not asked")
			}
			if want := fmt.Sprintf(c.line, data, cerr); !logs.Contains(want) {
				t.Fatalf("THE LINE OF A FOLDER THE CLOSE DID NOT CHANGE IS NOT WHAT IT WAS; want\n%s\ngot\n%s", want, logs.String())
			}
			if logs.Contains(saidFoundAfter) || logs.Contains(saidClosed) {
				t.Fatalf("a folder the close did not change was said as one whose permissions were changed:\n%s", logs.String())
			}
		})
	}
}

func TestTheGuardsRefusalIsSaidAsWellAsWhatWasFoundAfterTheClose(t *testing.T) {
	for _, c := range []struct {
		name  string
		guard func(string) (bool, string, error)
		said  string
	}{
		{"the guard refuses", func(string) (bool, string, error) { return false, "the reason the guard gives", nil },
			saidCannotHold + ": the reason the guard gives. No backup is written into it until that is fixed."},
		{"the guard could not check", func(string) (bool, string, error) { return false, "", errors.New("the guard's own error") },
			"may hold a backup could not be checked: the guard's own error. No backup is written into it until it can be. Make sure this account can read the folder and its permissions, then start the identity again."},
		{"the guard accepts", func(string) (bool, string, error) { return true, "", nil }, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg, _ := openDataHome(t)
			said := closedThenFound(t, func(dir string) error {
				return &os.PathError{Op: "open", Path: filepath.Join(dir, "late"), Err: fileperm.ErrLinkOrJunction}
			})
			prev := dataDirAccepted
			t.Cleanup(func() { dataDirAccepted = prev })
			dataDirAccepted = c.guard
			a := New(cfg)
			logs := logsink.CaptureForTest(t)
			claimForTest(t, a, cfg)
			if !logs.Contains(saidFoundAfter+*said+".") || logs.Contains(saidLeftAsItWas) {
				t.Fatalf("the start did not say what was found after the close, or said the folder was left as it is:\n%s", logs.String())
			}
			lines := 0
			for _, l := range logs.Lines() {
				if strings.Contains(l, "The identity's data folder") || strings.Contains(l, "Whether the identity's data folder") {
					lines++
				}
			}
			if c.said == "" {
				if lines != 1 || logs.Contains(saidCannotHold) || logs.Contains("could not be checked") {
					t.Fatalf("a refusal of the guard's was said where the guard accepted (%d lines about the folder):\n%s", lines, logs.String())
				}
				return
			}
			if !logs.Contains(c.said) || lines != 2 {
				t.Fatalf("THE GUARD'S OWN REFUSAL WAS NOT SAID AS WELL (%q; %d lines about the folder, want 2):\n%s", c.said, lines, logs.String())
			}
			if i, j := strings.Index(logs.String(), saidFoundAfter), strings.Index(logs.String(), c.said); i < 0 || j < i {
				t.Fatalf("the guard's refusal was said before what was found after the close:\n%s", logs.String())
			}
		})
	}
}

func TestRetainedBackupsUnderAFolderClosedWithAFindingAreEnteredOnTheNextStart(t *testing.T) {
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
		return true, fmt.Errorf("read back %s after closing it: %w", dir, &os.PathError{Op: "open", Path: filepath.Join(dir, "late"), Err: fileperm.ErrLinkOrJunction})
	}
	var asked []string
	closeRetained = func(path string) (bool, error) { asked = append(asked, path); return true, nil }
	retainedClosedNow = func(string) (bool, error) { return true, nil }
	logs := logsink.CaptureForTest(t)

	release, err := New(cfg).claimStartup(filepath.Dir(cfg.Identity.LedgerPath), cfg.Identity.DBPath)
	if err != nil {
		t.Fatalf("the first start's claims: %v", err)
	}
	if len(asked) != 0 || logs.Contains(saidRetained) {
		release()
		t.Fatalf("A RETAINED BACKUP WAS ENTERED IN THE START WHOSE CLOSE REFUSED SOMETHING (%v):\n%s", asked, logs.String())
	}
	if ok, err := fileperm.IsOwnerOnlyDir(data); err != nil || !ok {
		release()
		t.Fatalf("control: the first start did not close the folder (%v, %v)", ok, err)
	}
	release()
	logs.Reset()

	release, err = New(cfg).claimStartup(filepath.Dir(cfg.Identity.LedgerPath), cfg.Identity.DBPath)
	if err != nil {
		t.Fatalf("the next start's claims: %v", err)
	}
	t.Cleanup(release)
	if len(answers) != 2 || answers[0] != "true <nil>" || answers[1] != "false <nil>" {
		t.Fatalf("control: the real close answered %q over the two starts; want [true <nil>, false <nil>]: closed by the first, found closed by the next", answers)
	}
	if len(asked) != 1 || asked[0] != filepath.Join(backups, "open.age") || !logs.Contains(saidRetainedClosed(1)) {
		t.Fatalf("THE NEXT START DID NOT ENTER THE RETAINED BACKUPS OF A FOLDER IT FOUND CLOSED (asked %v):\n%s", asked, logs.String())
	}
	if logs.Contains(filepath.Join(data, "late")) || logs.Contains(saidLeftAsItWas) {
		t.Fatalf("the next start spoke again of what the first found, or said the folder was left as it is:\n%s", logs.String())
	}
}
