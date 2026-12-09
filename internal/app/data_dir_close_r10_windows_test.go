package app

import (
	"fmt"
	"os"
	"syscall"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/fileperm"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

func TestANameMovedResultSuppliedAtTheSeamReachesTheSameSentenceOnWindows(t *testing.T) {
	cfg, _ := openDataHome(t)
	said := ""
	at := closeAnswers(t, false, false, func(dir string) error {
		err := fmt.Errorf("close %s to other accounts: %w", dir,
			&os.PathError{Op: "close", Path: dir, Err: fmt.Errorf("%w: %w", fileperm.ErrRootMoved, syscall.ERROR_FILE_NOT_FOUND)})
		said = err.Error()
		return err
	})
	logs := logsink.CaptureForTest(t)
	claimForTest(t, New(cfg), cfg)
	if *at == "" {
		t.Fatal("control: the close was not asked")
	}
	if !logs.Contains("The identity's data folder " + *at + " was not closed to other accounts and nothing was changed, because " + *at + " stopped leading to the folder that was being closed: " + said + ". The close did not examine what is at " + *at + " now. A later start tries to close whatever folder " + *at + " leads to then. It does not go back to the folder that was being closed.") {
		t.Fatalf("A NAME-MOVED ANSWER SUPPLIED AT THE SEAM DID NOT REACH THE SENTENCE OF A NAME THAT MOVED BEFORE THE WRITE (%q):\n%s", said, logs.String())
	}
	if logs.Contains("had its permissions changed") || logs.Contains("was not found closed to other accounts") || logs.Contains("make this account the folder's owner") {
		t.Fatalf("of a name that moved before the write the start said a write, a folder not found closed, or a change of ownership:\n%s", logs.String())
	}
	guardFollows(t, logs, *at, false)
}
