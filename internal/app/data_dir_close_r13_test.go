package app

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

func trusteeLineR13(at string) string {
	return "The identity's data folder " + at + " was not closed to other accounts and nothing was changed, because AII OS could not read which accounts it admits to its own folders (this account, SYSTEM and Administrators), so it could not tell whether the folder is this account's."
}

const trusteeLineOfAnyRevision = " was not closed to other accounts and nothing was changed, because "

const guardSystemDetailForR13 = "token query refused for the guard in the test"

type backTrusteeForTest struct{ err error }

func (e backTrusteeForTest) Error() string        { return e.err.Error() }
func (e backTrusteeForTest) Unwrap() error        { return e.err }
func (backTrusteeForTest) ReadBackNotShown() bool { return true }

func closeAndGuardAnswer(t *testing.T, changed bool, found func(dir string) error, ok bool, why string, gerr error) *string {
	t.Helper()
	prev, prevGuard := closeDataDir, dataDirAccepted
	t.Cleanup(func() { closeDataDir, dataDirAccepted = prev, prevGuard })
	at := new(string)
	closeDataDir = func(dir string) (bool, error) {
		*at = dir
		return changed, found(dir)
	}
	dataDirAccepted = func(string) (bool, string, error) { return ok, why, gerr }
	return at
}

func trusteeBeforeTheWrite(dir string) error {
	return fmt.Errorf("inspect %s: %w", dir, trusteeNotReadForTest{errors.New(systemDetailForR12)})
}

func lineOf(logs *logsink.Capture, s string) int {
	for i, l := range logs.Lines() {
		if strings.Contains(l, s) {
			return i
		}
	}
	return -1
}

func TestTheTrusteeLineIsFollowedByTheGuardsCouldNotBeCheckedLine(t *testing.T) {
	cfg, _ := openDataHome(t)
	at := closeAndGuardAnswer(t, false, trusteeBeforeTheWrite, false, "", errors.New("the guard's own check failed for the test"))
	logs := logsink.CaptureForTest(t)
	claimForTest(t, New(cfg), cfg)
	if *at == "" {
		t.Fatal("control: the close was not asked")
	}
	trustee := lineOf(logs, trusteeLineOfAnyRevision)
	if trustee < 0 {
		t.Fatalf("control: the trustee line was not said:\n%s", logs.String())
	}
	guard := lineOf(logs, "Whether the identity's data folder "+*at+" may hold a backup could not be checked: the guard's own check failed for the test. No backup is written into it until it can be.")
	if guard <= trustee {
		t.Fatalf("THE TRUSTEE LINE WAS NOT FOLLOWED BY THE GUARD'S OWN LINE THAT IT COULD NOT CHECK THE FOLDER (identity_claim.go:449-453 on r12):\n%s", logs.String())
	}
}

func TestTheTrusteeLineEndsBySayingBackupsAreWrittenWhenTheGuardAccepts(t *testing.T) {
	cfg, _ := openDataHome(t)
	at := closeAndGuardAnswer(t, false, trusteeBeforeTheWrite, true, "", nil)
	logs := logsink.CaptureForTest(t)
	claimForTest(t, New(cfg), cfg)
	if *at == "" {
		t.Fatal("control: the close was not asked")
	}
	trustee := lineOf(logs, trusteeLineOfAnyRevision)
	if trustee < 0 {
		t.Fatalf("control: the trustee line was not said:\n%s", logs.String())
	}
	if !strings.Contains(logs.Lines()[trustee], "so it could not tell whether the folder is this account's."+saidGuardExamined+*at+" now and accepts it, so backups are written into it.") {
		t.Fatalf("THE TRUSTEE LINE DID NOT END BY SAYING THAT THE GUARD ACCEPTS THE FOLDER AND BACKUPS ARE WRITTEN INTO IT (identity_claim.go:452 on r12):\n%s", logs.String())
	}
}

func TestTheGuardsRefusalFollowsTheTrusteeLine(t *testing.T) {
	cfg, _ := openDataHome(t)
	at := closeAnswers(t, false, false, trusteeBeforeTheWrite)
	logs := logsink.CaptureForTest(t)
	claimForTest(t, New(cfg), cfg)
	if *at == "" {
		t.Fatal("control: the close was not asked")
	}
	trustee := lineOf(logs, trusteeLineOfAnyRevision)
	if trustee < 0 {
		t.Fatalf("control: the trustee line was not said:\n%s", logs.String())
	}
	if lineOf(logs, saidCannotHold+": the reason the guard gives.") <= trustee {
		t.Fatalf("THE GUARD'S REFUSAL DID NOT FOLLOW THE TRUSTEE LINE (identity_claim.go:449-453 on r12):\n%s", logs.String())
	}
}

func TestTheTrusteeNotReadAfterTheWriteIsSaidAsPermissionsWrittenWhoseCheckFailed(t *testing.T) {
	for _, accepts := range []bool{false, true} {
		t.Run(fmt.Sprintf("the guard accepts=%v", accepts), func(t *testing.T) {
			cfg, _ := openDataHome(t)
			at := closeAnswers(t, true, accepts, func(dir string) error {
				return fmt.Errorf("after %s was closed: %w", dir, backTrusteeForTest{trusteeNotReadForTest{errors.New(systemDetailForR12)}})
			})
			logs := logsink.CaptureForTest(t)
			claimForTest(t, New(cfg), cfg)
			if *at == "" {
				t.Fatal("control: the close was not asked")
			}
			want := "The identity's data folder " + *at + " had its permissions changed to close it to other accounts. Checking them afterwards failed, because AII OS could not read which accounts it admits to its own folders (this account, SYSTEM and Administrators). Whether the folder is now closed to other accounts is not known."
			if accepts {
				want += " The backup guard accepts the folder, so backups are written into it again."
			}
			said := lineOf(logs, want)
			if said < 0 {
				t.Fatalf("THE TRUSTEE FAILURE AFTER THE WRITE WAS NOT SAID AS PERMISSIONS WRITTEN WHOSE CHECK FAILED (data_dir_close_said.go:281-282 on r12):\n%s", logs.String())
			}
			line := logs.Lines()[said]
			if strings.Contains(line, "nothing was changed") || strings.Contains(line, systemDetailForR12) {
				t.Fatalf("the trustee line after the write said that nothing was changed, or the system's own words:\n%s", logs.String())
			}
			if lineOf(logs, systemDetailForR12) < 0 {
				t.Fatalf("THE SYSTEM'S OWN WORDS OF THE TRUSTEE AFTER THE WRITE ARE NOT IN THE HOST LOG:\n%s", logs.String())
			}
		})
	}
}

func TestTheGuardsCheckThatFailedForTheSameReasonIsSaidWithoutTheSystemsWords(t *testing.T) {
	cfg, _ := openDataHome(t)
	gerr := fmt.Errorf("guard: %w", trusteeNotReadForTest{errors.New(guardSystemDetailForR13)})
	at := closeAndGuardAnswer(t, false, trusteeBeforeTheWrite, false, "", gerr)
	logs := logsink.CaptureForTest(t)
	claimForTest(t, New(cfg), cfg)
	if *at == "" {
		t.Fatal("control: the close was not asked")
	}
	trustee := lineOf(logs, trusteeLineOfAnyRevision)
	if trustee < 0 {
		t.Fatalf("control: the trustee line was not said:\n%s", logs.String())
	}
	guard := lineOf(logs, "Whether the identity's data folder "+*at+" may hold a backup could not be checked, for the same reason. No backup is written into it until it can be.")
	if guard <= trustee {
		t.Fatalf("THE GUARD'S CHECK THAT FAILED FOR THE SAME REASON WAS NOT SAID, WITHOUT SYSTEM WORDS, AFTER THE TRUSTEE LINE (identity_claim.go:449-453 on r12):\n%s", logs.String())
	}
	for _, l := range logs.Lines() {
		if (strings.Contains(l, "may hold a backup") || strings.Contains(l, trusteeLineOfAnyRevision)) && strings.Contains(l, guardSystemDetailForR13) {
			t.Fatalf("AN OPERATOR LINE CARRIED THE SYSTEM'S OWN WORDS OF THE GUARD'S CHECK:\n%s", logs.String())
		}
	}
	if lineOf(logs, guardSystemDetailForR13) < 0 {
		t.Fatalf("THE SYSTEM'S OWN WORDS OF THE GUARD'S CHECK ARE NOT IN THE HOST LOG:\n%s", logs.String())
	}
}

func TestTheGuardsCheckThatFailedForTheSameReasonAfterTheWriteIsSaidWithoutTheSystemsWords(t *testing.T) {
	cfg, _ := openDataHome(t)
	gerr := fmt.Errorf("guard: %w", trusteeNotReadForTest{errors.New(guardSystemDetailForR13)})
	at := closeAndGuardAnswer(t, true, func(dir string) error {
		return fmt.Errorf("after %s was closed: %w", dir, backTrusteeForTest{trusteeNotReadForTest{errors.New(systemDetailForR12)}})
	}, false, "", gerr)
	logs := logsink.CaptureForTest(t)
	claimForTest(t, New(cfg), cfg)
	if *at == "" {
		t.Fatal("control: the close was not asked")
	}
	guard := lineOf(logs, "Whether the identity's data folder "+*at+" may hold a backup could not be checked, for the same reason. No backup is written into it until it can be.")
	if guard < 0 {
		t.Fatalf("AFTER THE WRITE, THE GUARD'S CHECK THAT FAILED FOR THE SAME REASON WAS NOT SAID WITHOUT SYSTEM WORDS (identity_claim.go:488-493 on r12):\n%s", logs.String())
	}
	trustee := lineOf(logs, "Checking them afterwards failed, because AII OS could not read which accounts it admits to its own folders")
	if trustee < 0 || guard <= trustee {
		t.Fatalf("the guard's line for the same reason did not follow the trustee line after the write:\n%s", logs.String())
	}
	for _, l := range logs.Lines() {
		if strings.Contains(l, "may hold a backup") && strings.Contains(l, guardSystemDetailForR13) {
			t.Fatalf("AN OPERATOR LINE CARRIED THE SYSTEM'S OWN WORDS OF THE GUARD'S CHECK AFTER THE WRITE:\n%s", logs.String())
		}
	}
	if lineOf(logs, guardSystemDetailForR13) < 0 {
		t.Fatalf("THE SYSTEM'S OWN WORDS OF THE GUARD'S CHECK AFTER THE WRITE ARE NOT IN THE HOST LOG:\n%s", logs.String())
	}
}
