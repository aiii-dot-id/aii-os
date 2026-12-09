package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/continuity"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
)

const saidRestore = 1

func restoreSaid(t *testing.T, ledgerPath string) []map[string]any {
	t.Helper()
	var out []map[string]any
	if err := ledger.Stream(ledgerPath, func(evt *ledger.Event) error {
		if evt.Type != ledger.EventExperienceCreate {
			return nil
		}
		var p struct {
			Restore map[string]any `json:"restore"`
		}
		if json.Unmarshal(evt.Payload, &p) == nil && p.Restore != nil {
			out = append(out, p.Restore)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func onlySet(t *testing.T, a *App) continuity.SetAside {
	t.Helper()
	sets := continuityDoor(a).View().SetAside
	if len(sets) != 1 {
		t.Fatalf("rig: %d sets kept aside, want 1", len(sets))
	}
	return continuity.SetAside{Name: sets[0].Name, Path: sets[0].Path}
}

func restoreRecordOf(t *testing.T, set continuity.SetAside) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(set.Path, continuity.RestoreRecordName))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestARestoreIsSaidOnceAtTheFirstStartAfterIt(t *testing.T) {
	r, at, later := restoreAsked(t)
	a := r.boot(t)
	set := onlySet(t, a)
	stopApp(t, a)
	said := restoreSaid(t, r.ledgerPath)
	if len(said) != 1 {
		t.Fatalf("the record says %d restores, want 1: %v", len(said), said)
	}
	rec := restoreRecordOf(t, set)
	s := said[0]
	if s["said"] != "first_start" || s["restore_id"] == "" || s["restore_id"] != rec["restore_id"] || s["source_digest"] == nil ||
		s["restored_to"] != float64(at) || s["was_through"] != float64(later) || s["set_aside"] != set.Name {
		t.Fatalf("the assertion: %v (set %s, record %v)", s, set.Name, rec)
	}
	if _, err := os.Stat(filepath.Join(r.dir, continuity.RestoreSettleName)); !os.IsNotExist(err) {
		t.Fatalf("the settlement outlived the assertion: %v", err)
	}
	a = r.boot(t)
	stopApp(t, a)
	if again := restoreSaid(t, r.ledgerPath); len(again) != 1 {
		t.Fatalf("a second start said the restore again: %d", len(again))
	}
}

func TestARestoreSettledByAStartThatStoppedIsSaidOnceByTheNext(t *testing.T) {
	r, _, _ := restoreAsked(t)
	killAt(t, r, "settled")
	if _, err := os.Stat(filepath.Join(r.dir, continuity.RestoreSettleName)); err != nil {
		t.Fatalf("rig: the settlement is not kept after the start that settled it stopped: %v", err)
	}
	if said := restoreSaid(t, r.ledgerPath); len(said) != 0 {
		t.Fatalf("rig: the stopped start said the restore: %v", said)
	}
	for i := 0; i < 2; i++ {
		a := r.boot(t)
		stopApp(t, a)
	}
	said := restoreSaid(t, r.ledgerPath)
	if len(said) != 1 || said[0]["said"] != "later" || said[0]["restore_id"] == "" {
		t.Fatalf("across two starts after the stop, the record says %v, want one, said later", said)
	}
}

func TestASetKeptAsideByAnEarlierReleaseIsSaidOnceAndARewriteIsNotSaidAgain(t *testing.T) {
	r, _, _ := restoreAsked(t)
	a := r.boot(t)
	set := onlySet(t, a)
	stopApp(t, a)

	rec := restoreRecordOf(t, set)
	delete(rec, "restore_id")
	rec["put_back_at"] = "2026-11-19T00:00:00Z"
	raw, _ := json.MarshalIndent(rec, "", "  ")
	if err := os.WriteFile(filepath.Join(set.Path, continuity.RestoreRecordName), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	a = r.boot(t)
	stopApp(t, a)
	if said := restoreSaid(t, r.ledgerPath); len(said) != 1 {
		t.Fatalf("a set whose identifier was dropped was said again: %d assertions", len(said))
	}

	other := filepath.Join(filepath.Dir(set.Path), "Restorable-20261101T000000Z-before-restore-to-seq2")
	if err := os.MkdirAll(other, 0o700); err != nil {
		t.Fatal(err)
	}
	rec["set_aside_at"] = "2026-11-01T00:00:00Z"
	rec["restored_to"] = 2
	delete(rec, "put_back_at")
	raw, _ = json.MarshalIndent(rec, "", "  ")
	if err := os.WriteFile(filepath.Join(other, continuity.RestoreRecordName), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		a := r.boot(t)
		stopApp(t, a)
	}
	said := restoreSaid(t, r.ledgerPath)
	if len(said) != 2 || said[1]["said"] != "later" || said[1]["set_aside"] != filepath.Base(other) || said[1]["restore_id"] != nil {
		t.Fatalf("the earlier release's set: the record says %v", said)
	}
}
