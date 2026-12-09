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

func TestTheLookInsideIsSaidOfTheFolderThatWasOpened(t *testing.T) {
	saved := filepath.Join(t.TempDir(), "saved", "data")
	cfg, _ := openDataHome(t)
	var lookErr error
	at := closeAnswers(t, true, false, func(dir string) error {
		nameErr := &os.PathError{Op: "open", Path: dir, Err: fmt.Errorf("%w: %w", fileperm.ErrNameNotAsked, errors.New("r11-3 name word"))}
		lookErr = lookNotFinishedForTest{&os.PathError{Op: "readdir", Path: saved, Err: errors.New("r11-3 look word")}}
		found := fmt.Errorf("%w; and inside the folder that was being closed: %w", nameErr, lookErr)
		return fmt.Errorf("after %s was closed and its permissions read back: %w", dir, found)
	})
	logs := logsink.CaptureForTest(t)
	claimForTest(t, New(cfg), cfg)
	if *at == "" || *at == saved {
		t.Fatalf("control: the close was asked of %q; want a public name that is not the saved %q", *at, saved)
	}
	line := ""
	for _, l := range logs.Lines() {
		if strings.Contains(l, "had its permissions changed to close it to other accounts") {
			line = l
		}
	}
	if line == "" {
		t.Fatalf("control: no line of a close that wrote:\n%s", logs.String())
	}
	if !strings.Contains(line, "The folder that was opened at "+*at+" had its permissions changed") {
		t.Fatalf("THE FOLDER WHOSE NAME COULD NOT BE CHECKED IS NOT SAID AS THE ONE OPENED AT ITS NAME: %s", line)
	}
	want := " The check made afterwards of what is inside the folder that was being closed, opened at " + *at + ", could not be finished: " + lookErr.Error() + ". So whether anything came into it while it was being closed is not known."
	if !strings.Contains(line, want) {
		t.Fatalf("THE LOOK INSIDE IS NOT TIED TO THE FOLDER THAT WAS OPENED, BY THE NAME IT WAS OPENED AT:\n got: %s\nwant: %s", line, want)
	}
	if strings.Contains(line, "inside that folder") || strings.Contains(line, "the folder whose permissions were changed could not be finished") {
		t.Fatalf("THE LOOK INSIDE IS SAID OF A FOLDER THE LINE DOES NOT NAME: %s", line)
	}
}
