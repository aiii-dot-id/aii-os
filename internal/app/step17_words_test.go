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

func TestStep17TheGuardsRefusalSaysTheFixThatFitsEveryReason(t *testing.T) {
	cfg, _ := openDataHome(t)
	at := closeAndGuardAnswer(t, false, func(string) error { return nil }, false, "the reason the guard gives for the test", nil)
	logs := logsink.CaptureForTest(t)
	claimForTest(t, New(cfg), cfg)
	if *at == "" {
		t.Fatal("control: the close was not asked")
	}
	want := "The identity's data folder " + *at + " cannot hold a backup: the reason the guard gives for the test. No backup is written into it until that is fixed. To fix it, make the folder and its backups folder ordinary folders owned by this account, with the backups folder inside the data folder and not the data folder itself, and with no permissions that let other accounts in; then start the identity again."
	if !logs.Contains(want) {
		t.Errorf("A2: the guard's refusal is not said with its fix:\n want %q\n%s", want, logs.String())
	}
}

func TestStep17TheGuardsTrusteeFailureWithNoTrusteeLineBeforeItNamesItsCause(t *testing.T) {
	for _, c := range []struct {
		name  string
		found func(dir string) error
	}{
		{"the close found nothing", func(string) error { return nil }},
		{"the name moved before the write", func(dir string) error { return fmt.Errorf("%s: %w", dir, fileperm.ErrRootMoved) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg, _ := openDataHome(t)
			gerr := fmt.Errorf("guard: %w", trusteeNotReadForTest{errors.New(guardSystemDetailForR13)})
			at := closeAndGuardAnswer(t, false, c.found, false, "", gerr)
			logs := logsink.CaptureForTest(t)
			claimForTest(t, New(cfg), cfg)
			if *at == "" {
				t.Fatal("control: the close was not asked")
			}
			want := "Whether the identity's data folder " + *at + " may hold a backup could not be checked, because AII OS could not read which accounts it admits to its own folders (this account, SYSTEM and Administrators). No backup is written into it until it can be."
			if lineOf(logs, want) < 0 {
				t.Fatalf("A23: the guard's line does not name its cause:\n want %q\n%s", want, logs.String())
			}
			for _, l := range logs.Lines() {
				if strings.Contains(l, "may hold a backup") && (strings.Contains(l, guardSystemDetailForR13) || strings.Contains(l, "for the same reason")) {
					t.Fatalf("A23: an operator line carried the system's words, or pointed at a line that was not said:\n%s", logs.String())
				}
			}
			if lineOf(logs, guardSystemDetailForR13) < 0 {
				t.Fatalf("A23: the system's words are not in the host log:\n%s", logs.String())
			}
		})
	}
}

func TestStep17TheMovesLinesNameOnlyTheFilesThereAre(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, ConfigFileName), []byte("{}\n"), 0o600); err != nil {
		t.Fatalf("FIXTURE: %v", err)
	}
	abs, err := filepath.Abs(home)
	if err != nil {
		t.Fatalf("FIXTURE: %v", err)
	}
	want := "The identity's shell cannot run while config.json sits directly in the identity's folder " + abs + "; move it into " + filepath.Join(abs, ConfigDirName) + ", with the identity stopped."
	if got := staysLine(home); got != want {
		t.Errorf("A12: the line for a home with no providers.json is\n %q\nwant\n %q", got, want)
	}

	logs := logsink.CaptureForTest(t)
	sayMoved(home, []string{ProvidersFileName}, nil)
	folder := filepath.Join(home, ConfigDirName)
	want = "Moved config.json into " + folder + ". This file is still directly in the identity's folder " + home + " and is no longer read: " + ProvidersFileName + ". Remove it with the identity stopped once you have checked it against the copy in " + folder + "."
	if !logs.Contains(want) {
		t.Errorf("A13: one file left is not said as one:\n want %q\n%s", want, logs.String())
	}
}
