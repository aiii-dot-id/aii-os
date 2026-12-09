package continuity

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

func n30r2Through(t *testing.T) (a *testApp, own, through Settings) {
	t.Helper()
	a, _, _ = maintApp(t)
	own = a.configSnapshot()
	parent := own.PrivateDataDir
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(base, "data-link")
	if err := atomicfile.LinkDir(parent, alias); err != nil {
		t.Fatalf("the link %s to %s was not made, so nothing below is a test of N30 r2: %v", alias, parent, err)
	}
	re := func(p string) string {
		rel, err := filepath.Rel(parent, p)
		if err != nil {
			t.Fatal(err)
		}
		return filepath.Join(alias, rel)
	}
	through = own
	through.PrivateDataDir = re(own.PrivateDataDir)
	through.Identity.LedgerPath = re(own.Identity.LedgerPath)
	through.Identity.DBPath = re(own.Identity.DBPath)
	through.Identity.KeyPath = re(own.Identity.KeyPath)
	return a, own, through
}

func n30r2Notice(t *testing.T, a *testApp) string {
	t.Helper()
	ids, err := a.store.OutboxIDsUnder("maint_backup-layout_")
	if err != nil {
		t.Fatalf("the outbox could not be read: %v", err)
	}
	var all []string
	for _, id := range ids {
		said, err := a.store.OutboxContent(id)
		if err != nil {
			t.Fatalf("the notice %s could not be read: %v", id, err)
		}
		all = append(all, said)
	}
	return strings.Join(all, "\n")
}

func TestN30R2TheStartsAnswerIsTheBackupWritersOwnLayoutDecision(t *testing.T) {
	a, own, through := n30r2Through(t)
	writer := func(cfg Settings) error {
		_, err := a.continuity.snapshotLayoutPaths(cfg, a.backupsDir(cfg))
		return err
	}
	t.Run("control_a_folder_named_by_its_own_path_is_accepted_by_both", func(t *testing.T) {
		if err := writer(own); err != nil {
			t.Fatalf("CONTROL: the backup writer refused %s, a folder named by its own path: %v", own.PrivateDataDir, err)
		}
		ok, why, err := DataDirAcceptedForBackups(own.PrivateDataDir)
		if err != nil || !ok {
			t.Fatalf("CONTROL: the start's answer refused %s, a folder named by its own path (%v, %q, %v): the refusal below would prove nothing", own.PrivateDataDir, ok, why, err)
		}
	})
	t.Run("a_folder_reached_through_a_link_is_refused_by_both_in_one_text", func(t *testing.T) {
		werr := writer(through)
		if werr == nil || !strings.Contains(werr.Error(), "redirected") {
			t.Fatalf("CONTROL: the backup writer did not refuse %s as redirected (%v), so the start's answer has nothing to agree with", through.PrivateDataDir, werr)
		}
		ok, why, err := DataDirAcceptedForBackups(through.PrivateDataDir)
		t.Logf("the writer: %v", werr)
		t.Logf("the start's answer: ok=%v why=%q err=%v", ok, why, err)
		if ok {
			t.Fatalf("N30 r2 1: THE START'S ANSWER ACCEPTED A DATA FOLDER THE BACKUP WRITER REFUSES: %s; the writer said: %v", through.PrivateDataDir, werr)
		}

		if !errors.Is(err, ErrDataDirRedirected) {
			t.Fatalf("N30 r3-5: THE START'S ANSWER DOES NOT CARRY THE WRITER'S REFUSAL WITH ITS CLASS: ok=%v why=%q err=%v", ok, why, err)
		}
		if err.Error() != werr.Error() {
			t.Errorf("N30 r2 1: the start's answer is not the writer's own words: %q is not %q", err.Error(), werr.Error())
		}
	})
}

func TestN30R2ARedirectedDataFolderIsSaidToTheOperatorNotOnlyLogged(t *testing.T) {
	paths := []struct {
		name string
		run  func(t *testing.T, a *testApp, through Settings)
	}{
		{"the_boot_sweep", func(t *testing.T, a *testApp, through Settings) {
			a.continuity.SweepSnapshotDebrisAtBoot(through)
		}},
		{"the_signing_at_a_start", func(t *testing.T, a *testApp, through Settings) {
			a.continuity.signKeptAtStart(t.Context(), through)
		}},
		{"a_snapshot_that_was_asked_for", func(t *testing.T, a *testApp, through Settings) {
			a.cfg = through
			_, err := a.continuity.takeOnDemand(t.Context(), false, time.Now())
			if err == nil {
				t.Fatalf("CONTROL: a snapshot asked for in %s was taken", through.PrivateDataDir)
			}
			t.Logf("who asked was told: %v", err)
			if !strings.Contains(err.Error(), "redirected") {
				t.Errorf("N30 r2 4: WHO ASKED FOR THE SNAPSHOT WAS NOT TOLD WHY IT WAS REFUSED: %v", err)
			}
		}},
	}
	for _, p := range paths {
		t.Run(p.name, func(t *testing.T) {
			a, _, through := n30r2Through(t)
			logs := logsink.CaptureForTest(t)
			if said := n30r2Notice(t, a); said != "" {
				t.Fatalf("CONTROL: a layout notice stands before anything ran: %s", said)
			}
			if _, err := a.continuity.snapshotLayoutPaths(through, a.backupsDir(through)); err == nil || !strings.Contains(err.Error(), "redirected") {
				t.Fatalf("CONTROL: the backup writer does not refuse %s as redirected (%v), so this is no test of where the refusal is said", through.PrivateDataDir, err)
			}
			p.run(t, a, through)
			t.Logf("the log said the refusal: %v", logs.Contains("redirected"))
			said := n30r2Notice(t, a)
			t.Logf("the operator's notice: %q", said)
			if said == "" {
				t.Fatalf("N30 r2 4: A BACKUP REFUSED FOR A REDIRECTED DATA FOLDER WAS NOT SAID TO THE OPERATOR: after %s the operator was sent nothing about %s", p.name, through.PrivateDataDir)
			}
			if !strings.Contains(said, "redirected") || !strings.Contains(said, through.PrivateDataDir) {
				t.Errorf("N30 r2 4: the operator's notice does not name the redirected folder %s: %s", through.PrivateDataDir, said)
			}
		})
	}
}

func TestN30R2TheCaptureItselfRefusesADataFolderReachedThroughALink(t *testing.T) {
	a, own, through := n30r2Through(t)
	if _, err := a.continuity.snapshotLayoutPaths(own, a.backupsDir(own)); err != nil {
		t.Fatalf("CONTROL: the backup writer refused %s, a folder named by its own path: %v", own.PrivateDataDir, err)
	}
	dir := a.backupsDir(through)
	made, err := a.continuity.takeSnapshotWith(t.Context(), through, dir, false, snapshotRootAccess)
	if err == nil {
		t.Fatalf("N30 r2 6: THE CAPTURE WROTE A BACKUP INTO A DATA FOLDER REACHED THROUGH A LINK: %s in %s", made.Name, dir)
	}
	t.Logf("the capture refused with: %v", err)
	if !strings.Contains(err.Error(), "redirected") || !strings.Contains(err.Error(), through.PrivateDataDir) {
		t.Errorf("N30 r2 6: the capture refused %s, but not as a redirected data folder: %v", through.PrivateDataDir, err)
	}
	entries, rerr := os.ReadDir(a.backupsDir(own))
	if rerr != nil && !os.IsNotExist(rerr) {
		t.Fatalf("the backups folder could not be read back: %v", rerr)
	}
	if len(entries) != 0 {
		t.Errorf("N30 r2 6: the refused capture left %d entries in %s", len(entries), a.backupsDir(own))
	}
}
