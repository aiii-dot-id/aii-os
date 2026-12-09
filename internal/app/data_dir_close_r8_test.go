package app

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/fileperm"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

func TestANameThatMovedBeforeTheWriteIsSaidAsTheNameAndNotAsSomethingInside(t *testing.T) {
	for _, c := range []struct {
		name    string
		accepts bool
	}{
		{"the guard refuses what is at the name", false},
		{"the guard accepts what is at the name", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg, _ := openDataHome(t)
			prev, prevGuard := closeDataDir, dataDirAccepted
			t.Cleanup(func() { closeDataDir, dataDirAccepted = prev, prevGuard })
			at, said := "", ""
			closeDataDir = func(dir string) (bool, error) {
				err := fmt.Errorf("close %s to other accounts: %w", dir, &os.PathError{Op: "close", Path: dir, Err: fileperm.ErrRootMoved})
				at, said = dir, err.Error()
				return false, err
			}
			dataDirAccepted = func(string) (bool, string, error) {
				if c.accepts {
					return true, "", nil
				}
				return false, "the reason the guard gives", nil
			}
			logs := logsink.CaptureForTest(t)
			claimForTest(t, New(cfg), cfg)
			if at == "" {
				t.Fatal("control: the close was not asked")
			}
			if logs.Contains("something inside it changed") {
				t.Fatalf("A NAME THAT MOVED BEFORE THE WRITE WAS SAID AS SOMETHING INSIDE THE FOLDER THAT CHANGED (%q):\n%s", said, logs.String())
			}
			if !logs.Contains("The identity's data folder " + at + " was not closed to other accounts and nothing was changed, because " + at + " stopped leading to the folder that was being closed: " + said + ". The close did not examine what is at " + at + " now. A later start tries to close whatever folder " + at + " leads to then. It does not go back to the folder that was being closed.") {
				t.Fatalf("the start did not say that the name stopped leading to the folder, that nothing was changed and that what is at the name now was not examined (%q):\n%s", said, logs.String())
			}
			if logs.Contains("had its permissions changed") || logs.Contains("was not found closed to other accounts") || logs.Contains(saidBackupsAgain) {
				t.Fatalf("of a folder nothing was written to, the start said that its permissions were changed, or that what is at the name is open, or that backups are written into \"the folder\" again:\n%s", logs.String())
			}
			if c.accepts != logs.Contains(saidGuardExamined+at+" now and accepts it, so backups are written into it.") {
				t.Fatalf("the guard accepts=%v, and the line about what the guard examined at the name does not follow that:\n%s", c.accepts, logs.String())
			}
			if c.accepts == logs.Contains(saidCannotHold+": the reason the guard gives.") {
				t.Fatalf("the guard accepts=%v, and its own refusal line does not follow that:\n%s", c.accepts, logs.String())
			}
		})
	}
}

func TestANameThatMovedAndAnEntryFoundInsideAreBothSaid(t *testing.T) {

	alsoAnEntry := func(at string) string {
		return " The check made afterwards also found an entry inside the folder whose permissions were changed, named late within that folder: " + fileperm.ErrLinkOrJunction.Error() + ". The change may have reached it. That name is within the folder that was held, not within " + at + ", which no longer leads to that folder. Nothing more is done about it on later starts."
	}
	moved := func(dir string) error { return &os.PathError{Op: "close", Path: dir, Err: fileperm.ErrRootMoved} }
	for _, c := range []struct {
		name  string
		entry bool
	}{
		{"the name moved and a link came inside the folder that was held", true},
		{"the name moved and nothing was found inside", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg, _ := openDataHome(t)
			at := ""
			said := closedThenFound(t, func(dir string) error {
				at = dir
				if !c.entry {
					return moved(dir)
				}
				return fmt.Errorf("%w; and inside the folder that was being closed: %w", moved(dir), aLateLink(dir))
			})
			logs := logsink.CaptureForTest(t)
			claimForTest(t, New(cfg), cfg)
			if c.entry != logs.Contains(alsoAnEntry(at)) {
				t.Fatalf("THE ENTRY FOUND INSIDE WAS NOT SAID BESIDE THE NAME THAT MOVED BY ITS NAME WITHIN THE FOLDER THAT WAS HELD, OR WAS SAID WHEN NONE WAS FOUND: an entry was found=%v (%q):\n%s", c.entry, *said, logs.String())
			}
			if c.entry && (logs.Contains(filepath.Join(at, "late")) || logs.Contains("look at it")) {
				t.Fatalf("THE ENTRY WAS SAID BY THE DATA FOLDER'S OWN SPELLING, WHICH MAY LEAD TO ANOTHER FOLDER NOW, OR THE READER WAS SENT TO LOOK AT IT THERE (%q):\n%s", *said, logs.String())
			}
			name := *said
			if c.entry {
				name = moved(at).Error()
			}

			then := ". "
			if c.entry {
				then = "." + alsoAnEntry(at) + " "
			}
			if !logs.Contains(at + saidNoLongerLeads + name + then + saidNotExaminedNow + at + " now, so whether that is closed to other accounts is not known from it.") {
				t.Fatalf("control: the start did not say that the name no longer leads to the folder that was closed (%q):\n%s", name, logs.String())
			}
			if logs.Contains(saidCameDuring) || logs.Contains(saidFoundAfter) || logs.Contains(saidLeftAsItWas) {
				t.Fatalf("the start said the line of an entry that came, or that the folder was left as it is:\n%s", logs.String())
			}
			if !logs.Contains(saidGuardExamined + at + " now and accepts it, so backups are written into it.") {
				t.Fatalf("the guard accepts what is at the name and the line did not end by saying so:\n%s", logs.String())
			}
		})
	}
}

func TestACleanCloseNamesWhoTheFoldersPermissionsAdmitOnThisPlatform(t *testing.T) {
	const (
		one   = "Its own permissions now admit only this account, and what takes its permissions from the folder follows"
		three = "Its own permissions now admit only this account, SYSTEM and Administrators, and what takes its permissions from the folder follows"
	)
	want, other := one, three
	if runtime.GOOS == "windows" {
		want, other = three, one
	}
	cfg, data := openDataHome(t)
	logs := logsink.CaptureForTest(t)
	claimForTest(t, New(cfg), cfg)
	if ok, err := fileperm.IsOwnerOnlyDir(data); err != nil || !ok {
		t.Fatalf("control: the start did not close the folder (%v, %v)", ok, err)
	}
	if !logs.Contains(want) || logs.Contains(other) {
		t.Fatalf("ON %s THE CLEAN CLOSE DID NOT NAME WHO THE FOLDER'S OWN PERMISSIONS ADMIT THERE (want %q, and not %q):\n%s", runtime.GOOS, want, other, logs.String())
	}
}
