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

type notShownForTest struct{ error }

func (notShownForTest) ReadBackNotShown() bool { return true }

func nameNotAsked(dir string) error {
	return &os.PathError{Op: "open", Path: dir, Err: fmt.Errorf("%w: %w", fileperm.ErrNameNotAsked, errors.New("refused for the test"))}
}

func closeAnswers(t *testing.T, changed bool, accepts bool, found func(dir string) error) *string {
	t.Helper()
	prev, prevGuard := closeDataDir, dataDirAccepted
	t.Cleanup(func() { closeDataDir, dataDirAccepted = prev, prevGuard })
	at := new(string)
	closeDataDir = func(dir string) (bool, error) {
		*at = dir
		return changed, found(dir)
	}
	dataDirAccepted = func(string) (bool, string, error) {
		if accepts {
			return true, "", nil
		}
		return false, "the reason the guard gives", nil
	}
	return at
}

const (
	saidReadBackOnIt     = " had its permissions changed to close it to other accounts, and the permissions this version requires read back on it. The name "
	saidCouldNotBeAsked  = " could not be checked to see whether it still leads to that folder: "
	saidReadBackFailedR7 = "Reading it back afterwards failed with this error"
)

func guardFollows(t *testing.T, logs *logsink.Capture, at string, accepts bool) {
	t.Helper()
	if accepts != logs.Contains(saidGuardExamined+at+" now and accepts it, so backups are written into it.") {
		t.Fatalf("the guard accepts=%v, and the line about what the guard examined at the name does not follow that:\n%s", accepts, logs.String())
	}
	if accepts == logs.Contains(saidCannotHold+": the reason the guard gives.") {
		t.Fatalf("the guard accepts=%v, and its own refusal line does not follow that:\n%s", accepts, logs.String())
	}
}

func TestANameThatCouldNotBeAskedAfterPermissionsThatReadBackIsNotSaidAsAFailedReadBack(t *testing.T) {
	for _, accepts := range []bool{false, true} {
		t.Run(fmt.Sprintf("the guard accepts what is at the name=%v", accepts), func(t *testing.T) {
			cfg, _ := openDataHome(t)
			at := closeAnswers(t, true, accepts, func(dir string) error {
				return fmt.Errorf("after %s was closed and its permissions read back: %w", dir, nameNotAsked(dir))
			})
			logs := logsink.CaptureForTest(t)
			claimForTest(t, New(cfg), cfg)
			if *at == "" {
				t.Fatal("control: the close was not asked")
			}
			if logs.Contains(saidReadBackFailedR7) || logs.Contains("Whether the folder is now closed to them is not known") {
				t.Fatalf("PERMISSIONS THAT READ BACK ON THE FOLDER THAT WAS HELD, WITH A NAME THAT COULD NOT BE ASKED, WERE SAID AS A READ BACK THAT FAILED:\n%s", logs.String())
			}
			if !logs.Contains("The folder that was opened at " + *at + saidReadBackOnIt + *at + saidCouldNotBeAsked + nameNotAsked(*at).Error() + ". " + saidNotExaminedNow + *at + " now, so whether that is closed to other accounts is not known from it.") {
				t.Fatalf("the start did not say, apart, that the permissions read back and that the name could not be asked:\n%s", logs.String())
			}
			if logs.Contains("was not found closed to other accounts") || logs.Contains(saidLeftAsItWas) || logs.Contains(saidBackupsAgain) {
				t.Fatalf("the start said the folder open, left as it is, or that backups are written into \"the folder\" again:\n%s", logs.String())
			}
			guardFollows(t, logs, *at, accepts)
		})
	}
}

func TestANameThatCouldNotBeAskedAndAnEntryFoundInsideAreSaidApart(t *testing.T) {
	cfg, _ := openDataHome(t)
	within := filepath.Join("sub", "late")
	at := closeAnswers(t, true, true, func(dir string) error {
		return fmt.Errorf("after %s was closed and its permissions read back: %w", dir,
			fmt.Errorf("%w; and inside the folder that was being closed: %w", nameNotAsked(dir),
				&os.PathError{Op: "close", Path: filepath.Join(dir, within), Err: fileperm.ErrLinkOrJunction}))
	})
	logs := logsink.CaptureForTest(t)
	claimForTest(t, New(cfg), cfg)
	if *at == "" {
		t.Fatal("control: the close was not asked")
	}
	if logs.Contains(saidFoundAfter) || logs.Contains(saidCameDuring) || logs.Contains(saidReadBackFailedR7) {
		t.Fatalf("THE NAME THAT COULD NOT BE ASKED WAS LEFT TO THE ERROR'S TEXT: THE START SAID THE LINE OF AN ENTRY THAT CAME, OR OF A READ BACK THAT FAILED:\n%s", logs.String())
	}
	if logs.Contains(filepath.Join(*at, within)) || logs.Contains("look at it") {
		t.Fatalf("THE ENTRY WAS SAID BY THE DATA FOLDER'S OWN SPELLING, WHICH MAY LEAD TO ANOTHER FOLDER NOW, OR THE READER WAS SENT TO LOOK AT IT THERE:\n%s", logs.String())
	}
	if !logs.Contains("The folder that was opened at " + *at + saidReadBackOnIt + *at + saidCouldNotBeAsked + nameNotAsked(*at).Error() + "." +
		" The check made afterwards also found an entry inside the folder whose permissions were changed, named " + within + " within that folder: " + fileperm.ErrLinkOrJunction.Error() + ". The change may have reached it. That name is within the folder that was held, not within " + *at + ", which could not be checked to see whether it still leads there. Nothing more is done about it on later starts. " + saidNotExaminedNow + *at + " now, so whether that is closed to other accounts is not known from it." +
		saidGuardExamined + *at + " now and accepts it, so backups are written into it.") {
		t.Fatalf("the start did not say the read back, the name and the entry apart, in one line:\n%s", logs.String())
	}
}

func TestAReadBackThatFailedAndANameThatCouldNotBeAskedAreBothSaid(t *testing.T) {
	cfg, _ := openDataHome(t)
	at := closeAnswers(t, true, false, func(dir string) error {
		return fmt.Errorf("%w; and of the name it was opened by: %w", notShownForTest{aFailedReadBack(dir)}, nameNotAsked(dir))
	})
	logs := logsink.CaptureForTest(t)
	claimForTest(t, New(cfg), cfg)
	if *at == "" {
		t.Fatal("control: the close was not asked")
	}
	if !logs.Contains("The folder that was opened at " + *at + " had its permissions changed to close it to other accounts. Reading them back failed, or did not show the permissions this version requires: " + aFailedReadBack(*at).Error() + ". The name " + *at + saidCouldNotBeAsked + nameNotAsked(*at).Error() + ". " + saidNotExaminedNow + *at + " now, so whether that is closed to other accounts is not known from it.") {
		t.Fatalf("THE READ BACK THAT FAILED AND THE NAME THAT COULD NOT BE ASKED WERE NOT SAID APART, EACH BY ITS OWN PART OF THE ERROR:\n%s", logs.String())
	}
	if logs.Contains("read back on it") {
		t.Fatalf("a read back that failed was said to have read back:\n%s", logs.String())
	}
	guardFollows(t, logs, *at, false)
}

func TestANameThatCouldNotBeAskedBeforeTheWriteIsNotAnsweredWithAChangeOfOwnership(t *testing.T) {
	for _, accepts := range []bool{false, true} {
		t.Run(fmt.Sprintf("the guard accepts what is at the name=%v", accepts), func(t *testing.T) {
			cfg, _ := openDataHome(t)
			said := ""
			at := closeAnswers(t, false, accepts, func(dir string) error {
				err := fmt.Errorf("close %s to other accounts: %w", dir, nameNotAsked(dir))
				said = err.Error()
				return err
			})
			logs := logsink.CaptureForTest(t)
			claimForTest(t, New(cfg), cfg)
			if *at == "" {
				t.Fatal("control: the close was not asked")
			}
			if logs.Contains("make this account the folder's owner") || logs.Contains("was not found closed to other accounts as this version requires, and could not be closed") {
				t.Fatalf("OF A NAME THAT COULD NOT BE ASKED, WITH A FOLDER THAT PASSED THE OWNER CHECK, THE START ADVISED A CHANGE OF OWNERSHIP:\n%s", logs.String())
			}
			if !logs.Contains("The identity's data folder " + *at + " was not closed to other accounts and nothing was changed, because " + *at + " could not be checked to see whether it still leads to the folder that was being closed: " + said + ". " + saidNotExaminedNow + *at + " now.") {
				t.Fatalf("the start did not say that nothing was changed because the name could not be asked (%q):\n%s", said, logs.String())
			}
			if logs.Contains("had its permissions changed") || logs.Contains("something inside it changed") || logs.Contains(saidBackupsAgain) {
				t.Fatalf("of a folder nothing was written to, the start said that its permissions were changed, or that something inside it changed:\n%s", logs.String())
			}
			guardFollows(t, logs, *at, accepts)
		})
	}
}

func TestAStartAfterANameThatMovedBeforeTheWriteClosesWhatTheNameLeadsToThen(t *testing.T) {
	const again = "It does not go back to the folder that was being closed."
	start := func(t *testing.T, cfg *Config) {
		t.Helper()
		release, err := New(cfg).claimStartup(filepath.Dir(cfg.Identity.LedgerPath), cfg.Identity.DBPath)
		if err != nil {
			t.Fatalf("the start's claims: %v", err)
		}
		release()
	}
	for _, stays := range []bool{false, true} {
		t.Run(fmt.Sprintf("the name moves again at the second start=%v", stays), func(t *testing.T) {
			cfg, data := openDataHome(t)
			prev := closeDataDir
			t.Cleanup(func() { closeDataDir = prev })
			at := ""
			closeDataDir = func(dir string) (bool, error) {
				at = dir
				return false, fmt.Errorf("close %s to other accounts: %w", dir, &os.PathError{Op: "close", Path: dir, Err: fileperm.ErrRootMoved})
			}
			logs := logsink.CaptureForTest(t)
			start(t, cfg)
			if n := strings.Count(logs.String(), again); n != 1 || !logs.Contains("stopped leading to the folder that was being closed") || !logs.Contains("A later start tries to close whatever folder "+at+" leads to then. "+again) {
				t.Fatalf("control: the first start did not say the line of a name that moved, with its advice, once (%d):\n%s", n, logs.String())
			}
			if ok, err := fileperm.IsOwnerOnlyDir(data); err != nil || ok {
				t.Fatalf("control: the folder is closed before the second start (%v, %v)", ok, err)
			}
			if !stays {
				closeDataDir = prev
			}
			start(t, cfg)
			ok, err := fileperm.IsOwnerOnlyDir(data)
			if stays {
				if n := strings.Count(logs.String(), again); n != 2 || ok || err != nil {
					t.Fatalf("WHILE THE CLOSE STILL ANSWERS THAT THE NAME MOVED, THE SECOND START DID NOT SAY THE SAME LINE AGAIN, OR THE FOLDER WAS CLOSED: said %d times, closed=%v, %v:\n%s", n, ok, err, logs.String())
				}
				return
			}
			if err != nil || !ok || !logs.Contains(saidClosed) {
				t.Fatalf("AFTER \"A later start tries to close whatever folder ... leads to then.\" A SECOND START, WITH THE NAME HOLDING, DID NOT CLOSE THE FOLDER AND SAY SO: closed=%v, %v:\n%s", ok, err, logs.String())
			}
		})
	}
}
