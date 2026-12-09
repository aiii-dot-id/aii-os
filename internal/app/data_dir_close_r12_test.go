package app

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/fileperm"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

type trusteeNotReadForTest struct{ error }

func (trusteeNotReadForTest) ProcessTrusteeNotRead() bool { return true }

const systemDetailForR12 = "token query refused for the test"

func TestTheProcessesOwnAccountNotReadIsSaidAsThatAndNotAsAChangeOfOwnership(t *testing.T) {
	cfg, _ := openDataHome(t)
	at := closeAnswers(t, false, false, func(dir string) error {
		return fmt.Errorf("inspect %s: %w", dir, trusteeNotReadForTest{errors.New(systemDetailForR12)})
	})
	logs := logsink.CaptureForTest(t)
	claimForTest(t, New(cfg), cfg)
	if *at == "" {
		t.Fatal("control: the close was not asked")
	}

	closeLines := ""
	for _, l := range logs.Lines() {
		if !strings.Contains(l, saidCannotHold) && !strings.Contains(l, "may hold a backup") {
			closeLines += l + "\n"
		}
	}
	if strings.Contains(closeLines, "make this account the folder's owner") || strings.Contains(closeLines, saidNotClosable) {
		t.Fatalf("OF A CLOSE THAT COULD NOT READ WHICH ACCOUNT THIS PROCESS RUNS AS, THE START ADVISED A CHANGE OF OWNERSHIP OR SAID THE FOLDER COULD NOT BE CLOSED (identity_claim.go:482-483 on r11):\n%s", logs.String())
	}
	if logs.Contains("could not read the folder it opened") {
		t.Fatalf("of a close that could not read which account this process runs as, the start said the held folder could not be read:\n%s", logs.String())
	}
	if !logs.Contains("The identity's data folder " + *at + " was not closed to other accounts and nothing was changed, because AII OS could not read which accounts it admits to its own folders (this account, SYSTEM and Administrators), so it could not tell whether the folder is this account's.") {
		t.Fatalf("THE START DID NOT SAY THAT NOTHING WAS CHANGED BECAUSE AII OS COULD NOT READ WHICH ACCOUNTS IT ADMITS TO ITS OWN FOLDERS (r13-3, docs r2; identity_claim.go:452 and data_dir_close_said.go:175 on r12):\n%s", logs.String())
	}
	if logs.Contains(systemDetailForR12) {
		t.Fatalf("THE START SAID THE SYSTEM'S OWN WORDS OF A TRUSTEE THAT COULD NOT BE READ:\n%s", logs.String())
	}
}

func TestAnotherAccountsFolderIsStillSaidByTheGuardAndNotAsAFailedRead(t *testing.T) {
	cfg, _ := openDataHome(t)
	at := closeAnswers(t, false, false, func(dir string) error {
		return fmt.Errorf("inspect %s: %w", dir, fileperm.ErrOwnedByAnother)
	})
	logs := logsink.CaptureForTest(t)
	claimForTest(t, New(cfg), cfg)
	if *at == "" {
		t.Fatal("control: the close was not asked")
	}
	if !logs.Contains(saidCannotHold + ": the reason the guard gives.") {
		t.Fatalf("ANOTHER ACCOUNT'S FOLDER WAS NOT SAID BY THE GUARD'S OWN REFUSAL:\n%s", logs.String())
	}
	if logs.Contains("could not read the folder it opened") || logs.Contains("could not read which account it runs as") || logs.Contains("could not read which accounts it admits") {
		t.Fatalf("ANOTHER ACCOUNT'S FOLDER WAS SAID AS A FAILED READ OR AS THE PROCESS'S OWN ACCOUNT NOT READ:\n%s", logs.String())
	}
}
