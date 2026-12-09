package continuity

import (
	"errors"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
	"github.com/aiii-dot-id/aii-os/internal/fileperm"
	"github.com/aiii-dot-id/aii-os/internal/firewall"
)

func TestN30R3TheRedirectedRefusalIsTheRuledSentenceWhole(t *testing.T) {
	a, own, through := n30r2Through(t)
	leads, err := firewall.ResolveExisting(through.PrivateDataDir)
	if err != nil {
		t.Fatal(err)
	}
	if leads != own.PrivateDataDir {
		t.Logf("FIXTURE: the link leads to %s, which maintApp names %s", leads, own.PrivateDataDir)
	}
	name := through.PrivateDataDir
	reason := "the identity's data folder " + name + " is redirected: it leads to " + leads + ". Backups are written only into a data folder that is a real folder at its own name. To fix it, with the identity stopped, make " + name + " itself a real folder instead of a link or junction, then start the identity again."
	s1 := "no private snapshot workspace: " + reason
	t.Run("the_backup_writer", func(t *testing.T) {
		_, werr := a.continuity.snapshotLayoutPaths(through, a.backupsDir(through))
		t.Logf("the writer: %v", werr)
		if werr == nil || werr.Error() != s1 {
			t.Fatalf("N30 r3-2: THE REFUSAL IS NOT THE RULED SENTENCE; wanted:\n%s", s1)
		}
	})
	t.Run("the_operators_notice", func(t *testing.T) {
		a.continuity.SweepSnapshotDebrisAtBoot(through)
		said := n30r2Notice(t, a)
		t.Logf("the operator's notice: %q", said)
		if want := "[maintenance] backup-layout: " + s1; said != want {
			t.Fatalf("N30 r3-2: THE OPERATOR'S NOTICE IS NOT THE RULED SENTENCE; wanted:\n%s", want)
		}
	})
	t.Run("who_asked_for_a_snapshot", func(t *testing.T) {
		a.cfg = through
		_, err := a.continuity.takeOnDemand(t.Context(), false, time.Now())
		t.Logf("who asked was told: %v", err)
		want := "the snapshot was not kept, and nothing was published, because " + reason + " What you had before stands."
		if err == nil || err.Error() != want {
			t.Fatalf("N30 r3-6: WHO ASKED FOR A SNAPSHOT WAS NOT TOLD THE RULED WORDS WHOLE; wanted:\n%s", want)
		}
		if !errors.Is(err, ErrDataDirRedirected) {
			t.Errorf("N30 r3-6: what who asked is told no longer answers ErrDataDirRedirected")
		}
	})
}

func TestN30R3AnErrorOfTheLayoutDecisionIsNeverAnAcceptedDataFolder(t *testing.T) {
	a, _, _ := maintApp(t)
	cfg := a.configSnapshot()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	there := filepath.Join(base, "there")
	here := filepath.Join(base, "here")
	for _, dir := range []string{filepath.Join(there, "data"), filepath.Join(there, "sub"), here} {
		if err := fileperm.MkdirOwnerOnlyIfAbsent(dir); err != nil {
			t.Fatal(err)
		}
	}
	if err := atomicfile.LinkDir(filepath.Join(there, "sub"), filepath.Join(here, "link")); err != nil {
		t.Fatalf("the link was not made, so nothing below is a test of N30 r3-4: %v", err)
	}
	sep := string(filepath.Separator)
	name := here + sep + "link" + sep + ".." + sep + "data"
	writer := func(dataDir string) error {
		c := cfg
		c.PrivateDataDir = dataDir
		_, err := a.continuity.snapshotLayoutPaths(c, filepath.Join(dataDir, BackupsDirName))
		return err
	}
	t.Run("control_the_folder_by_its_own_path_passes_the_decision_and_is_accepted", func(t *testing.T) {
		own := filepath.Join(there, "data")
		if _, err := dataDirOwnPath(own); err != nil {
			t.Fatalf("CONTROL: the layout decision refused %s, a folder named by its own path: %v", own, err)
		}
		if ok, why, err := DataDirAcceptedForBackups(own); err != nil || !ok {
			t.Fatalf("CONTROL: the start's answer refused %s (%v, %q, %v); the row below would prove nothing", own, ok, why, err)
		}
	})
	t.Run("the_writer_and_the_start_both_stop_on_one_resolver_error", func(t *testing.T) {
		_, derr := dataDirOwnPath(name)
		access, aerr := snapshotRootAccess(name)
		werr := writer(name)
		ok, why, err := DataDirAcceptedForBackups(name)
		t.Logf("the name: %s", name)
		t.Logf("the layout decision: %v", derr)
		t.Logf("the access check after it, of the same name: closed=%v err=%v", access, aerr)
		t.Logf("the writer: %v", werr)
		t.Logf("the start's answer: ok=%v why=%q err=%v", ok, why, err)
		if derr == nil || errors.Is(derr, ErrDataDirRedirected) || werr == nil {
			t.Fatalf("FIXTURE: the layout decision did not fail to resolve the name (decision: %v; writer: %v); nothing here is a test of N30 r3-4", derr, werr)
		}
		if runtime.GOOS != "windows" && (aerr != nil || !access) {
			t.Fatalf("FIXTURE: the access check after the decision does not succeed on this name (%v, %v), so nothing could have been accepted; nothing here is a test of N30 r3-4", access, aerr)
		}
		if ok {
			t.Fatalf("N30 r3-4: THE START'S ANSWER ACCEPTED A DATA FOLDER AFTER AN ERROR ON WHICH THE BACKUP WRITER STOPS: the writer said: %v", werr)
		}
		if err == nil {
			t.Fatalf("N30 r3-4: the start's answer gave a reason (%q) and no error for a name the layout decision could not resolve", why)
		}
		if errors.Is(err, ErrDataDirRedirected) {
			t.Errorf("N30 r3-4: an error that is not the redirected refusal was handed back as one: %v", err)
		}
	})
}
