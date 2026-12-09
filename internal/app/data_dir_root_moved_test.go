package app

import (
	"errors"
	"fmt"
	"os"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/fileperm"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

const (
	saidNoLongerLeads  = " no longer leads to that folder: "
	saidNotExaminedNow = "The close did not examine what is at "
	saidGuardExamined  = " The backup guard examined what is at "
)

func TestANameThatNoLongerLeadsToTheClosedFolderIsSaidAsThat(t *testing.T) {
	moved := func(dir string) error { return &os.PathError{Op: "close", Path: dir, Err: fileperm.ErrRootMoved} }
	both := func(dir string) error {
		return fmt.Errorf("%w; and inside the folder that was being closed: %w", moved(dir), aLateLink(dir))
	}
	for _, c := range []struct {
		name   string
		found  func(string) error
		guard  func(string) (bool, string, error)
		second string
	}{
		{"the guard accepts what is at the name", moved, nil, ""},
		{"and a link came inside the folder that was held", both, nil, ""},
		{"the guard refuses what is at the name", moved, func(string) (bool, string, error) { return false, "the reason the guard gives", nil },
			saidCannotHold + ": the reason the guard gives. No backup is written into it until that is fixed."},
		{"the guard could not check", moved, func(string) (bool, string, error) { return false, "", errors.New("the guard's own error") },
			"may hold a backup could not be checked: the guard's own error. No backup is written into it until it can be."},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg, _ := openDataHome(t)
			at := ""
			said := closedThenFound(t, func(dir string) error { at = dir; return c.found(dir) })
			if c.guard != nil {
				prev := dataDirAccepted
				t.Cleanup(func() { dataDirAccepted = prev })
				dataDirAccepted = c.guard
			}
			logs := logsink.CaptureForTest(t)
			claimForTest(t, New(cfg), cfg)

			name := *said
			if c.name == "and a link came inside the folder that was held" {
				name = moved(at).Error()
			}
			if !logs.Contains("The folder that was at "+at+" had its permissions changed to close it to other accounts, but "+at+saidNoLongerLeads+name+".") || !logs.Contains(saidNotExaminedNow+at+" now, so whether that is closed to other accounts is not known from it.") {
				t.Fatalf("THE START DID NOT SAY THAT THE NAME NO LONGER LEADS TO THE FOLDER THAT WAS CLOSED, WITH THE NAME'S OWN PART OF THE ERROR (%q):\n%s", name, logs.String())
			}
			if logs.Contains(saidCameDuring) || logs.Contains(saidFoundAfter) || logs.Contains(saidReadBackFailed) || logs.Contains(saidLeftAsItWas) || logs.Contains(saidNotClosable) || logs.Contains(saidBackupsAgain) {
				t.Fatalf("a name that leads elsewhere was said as an entry that came, a read back that failed, a folder left as it is or one that could not be closed, or backups were said written into \"the folder\":\n%s", logs.String())
			}
			if c.second == "" {
				if !logs.Contains(saidGuardExamined + at + " now and accepts it, so backups are written into it.") {
					t.Fatalf("the guard accepts what is at the name and the line did not say so:\n%s", logs.String())
				}
				return
			}
			if logs.Contains(saidGuardExamined) || !logs.Contains(c.second) {
				t.Fatalf("the guard did not accept what is at the name: its own line was not said (%q), or backups were said written there:\n%s", c.second, logs.String())
			}
		})
	}
}
