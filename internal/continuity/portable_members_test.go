package continuity

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/escrow"
)

func TestASnapshotCarriesThePortableMembersSignedWithTheRest(t *testing.T) {
	settings := []byte("{\"carried\":{\"timezone\":\"Europe/Lisbon\"},\"not_carried\":[\"identity.key_path\"]}\n")
	plugins := []byte("{\"plugins\":[]}\n")
	a, _, keyPath := maintAppWithRecovery(t)
	a.continuity.w.Portable = func() (map[string][]byte, error) {
		return map[string][]byte{SnapshotSettings: settings, SnapshotPlugins: plugins}, nil
	}
	dir := a.backupsDir(a.configSnapshot())
	live(t, a, 2)
	appendFixtureEvent(t, a, keyPath, "portable_a")
	a.continuity.runMaintenance(t.Context())
	kept, _ := keptSnapshots(dir)
	if len(kept) != 1 || !kept[0].Encrypted {
		t.Fatalf("rig: one encrypted snapshot: %v", kept)
	}
	k := kept[0]
	archive := filepath.Join(dir, k.Name)
	set := openFixtureSnapshot(t, a, dir, k.Name)
	for n, want := range map[string][]byte{SnapshotSettings: settings, SnapshotPlugins: plugins} {
		got, err := os.ReadFile(filepath.Join(set, n))
		if err != nil || string(got) != string(want) {
			t.Fatalf("THE SNAPSHOT DOES NOT CARRY %s AS THE APP MADE IT: %q, %v", n, got, err)
		}
	}
	present, err := filesUnder(set)
	if err != nil {
		t.Fatal(err)
	}
	everyFileNamed(t, set, present)
	if _, err := escrow.VerifySumsSig(set, a.door.kp.PublicKeyBytes()); err != nil {
		t.Fatalf("the snapshot with its portable members is not signed by the identity: %v", err)
	}
	if out, err := a.continuity.verifyKept(t.Context(), k.Name, false, time.Now()); err != nil {
		t.Fatalf("a snapshot carrying portable members does not prove: %v\n%s", err, out)
	}

	staged := t.TempDir()
	if _, unsigned, err := a.continuity.stageAndProve(t.Context(), a.configSnapshot(), a.door.kp, archive, &k,
		filepath.Join(staged, "set"), filepath.Join(staged, "proof"), false); err != nil || unsigned {
		t.Fatalf("rig: the signed snapshot must prove: unsigned %t, %v", unsigned, err)
	}
	cfg := a.configSnapshot()
	if err := a.continuity.keepCarried(filepath.Join(staged, "set"), staged, false); err != nil {
		t.Fatal(err)
	}

	if got, err := a.continuity.PendingCarried(cfg); err != nil || got != nil {
		t.Fatalf("WHAT AN UNCOMMITTED RESTORE CARRIED IS VISIBLE TO A START: %q, err=%v", got, err)
	}
	if err := a.continuity.publishCarried(cfg, staged); err != nil {
		t.Fatal(err)
	}
	got, err := a.continuity.PendingCarried(cfg)
	if err != nil || string(got[SnapshotSettings]) != string(settings) || string(got[SnapshotPlugins]) != string(plugins) {
		t.Fatalf("the committed restore's members are not there for the next start: %q, err=%v", got, err)
	}
	if _, err := os.Stat(filepath.Join(carriedDir(cfg), SnapshotSettings)); err != nil {
		t.Fatalf("the carried settings are not kept on disk: %v", err)
	}
	a.continuity.carriedMu.Lock()
	a.continuity.doorHolds = true
	a.continuity.carriedMu.Unlock()
	if held, err := a.continuity.PendingCarried(cfg); err != nil || held != nil {
		t.Fatalf("while the door holds them, a start was handed them: %q, err=%v", held, err)
	}
	a.continuity.carriedMu.Lock()
	a.continuity.doorHolds = false
	a.continuity.carriedMu.Unlock()
	if err := a.continuity.ClearCarried(cfg); err != nil {
		t.Fatal(err)
	}
	if again, err := a.continuity.PendingCarried(cfg); err != nil || again != nil {
		t.Fatalf("cleared members were handed out again: %q, err=%v", again, err)
	}

	if err := a.continuity.publishCarried(cfg, staged); err != nil {
		t.Fatal(err)
	}
	firstStage := t.TempDir()
	if err := a.continuity.keepCarried(filepath.Join(staged, "set"), firstStage, false); err != nil {
		t.Fatal(err)
	}
	if err := a.continuity.publishCarried(cfg, firstStage); err != nil {
		t.Fatal(err)
	}
	if got, err := a.continuity.PendingCarried(cfg); err != nil || got == nil {
		t.Fatalf("rig: the first restore's members must be pending: err=%v", err)
	}
	olderStage, olderSet := t.TempDir(), t.TempDir()
	if err := a.continuity.keepCarried(olderSet, olderStage, false); err != nil {
		t.Fatal(err)
	}
	if err := a.continuity.publishCarried(cfg, olderStage); err != nil {
		t.Fatal(err)
	}
	if got, err := a.continuity.PendingCarried(cfg); err != nil || got != nil {
		t.Fatalf("A LATER RESTORE THAT CARRIED NOTHING LEFT THE EARLIER ONE'S MEMBERS PENDING: %q, err=%v", got, err)
	}
	unsignedStage := t.TempDir()
	if err := a.continuity.keepCarried(filepath.Join(staged, "set"), unsignedStage, true); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(filepath.Join(unsignedStage, stagedCarriedName)); err != nil || len(entries) != 0 {
		t.Fatalf("AN UNSIGNED SOURCE'S MEMBERS WERE KEPT, or its empty set was not written: %v %v", entries, err)
	}

	if err := os.WriteFile(filepath.Join(set, SnapshotSettings), []byte("{\"carried\":{\"timezone\":\"Etc/UTC\"}}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := escrow.CheckSums(set, present); err == nil {
		t.Fatal("A PORTABLE MEMBER CHANGED AFTER THE SNAPSHOT PASSED ITS CHECKSUM LIST")
	}
}

func TestASnapshotWithoutPortableMembersLeavesNothingToPutBack(t *testing.T) {
	a, dir, k := signedSnapshot(t)
	set := filepath.Join(dir, k.Name)
	for _, n := range []string{SnapshotSettings, SnapshotPlugins} {
		if _, err := os.Stat(filepath.Join(set, n)); !os.IsNotExist(err) {
			t.Fatalf("a snapshot whose app made no members holds %s: %v", n, err)
		}
	}
	staged := t.TempDir()
	if _, _, err := a.continuity.stageAndProve(t.Context(), a.configSnapshot(), a.door.kp, set, &k,
		filepath.Join(staged, "set"), filepath.Join(staged, "proof"), false); err != nil {
		t.Fatalf("rig: the snapshot must prove: %v", err)
	}
	if err := a.continuity.keepCarried(filepath.Join(staged, "set"), staged, false); err != nil {
		t.Fatal(err)
	}
	if err := a.continuity.publishCarried(a.configSnapshot(), staged); err != nil {
		t.Fatal(err)
	}
	if got, err := a.continuity.PendingCarried(a.configSnapshot()); err != nil || got != nil {
		t.Fatalf("a snapshot that carried nothing left something to put back: %q, err=%v", got, err)
	}
}

func TestCarriedOneMemberSnapshotsAndTransientReadErrorPreservesPending(t *testing.T) {
	a, _, _ := signedSnapshot(t)
	cfg := a.configSnapshot()
	dir := carriedDir(cfg)

	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	settingsBytes := []byte(`{"carried":{"timezone":"Europe/Lisbon"}}` + "\n")
	if err := os.WriteFile(filepath.Join(dir, SnapshotSettings), settingsBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := a.continuity.PendingCarried(cfg)
	if err != nil || len(got) != 1 || string(got[SnapshotSettings]) != string(settingsBytes) {
		t.Fatalf("settings-only snapshot failed: got=%q err=%v", got, err)
	}

	if err := os.Remove(filepath.Join(dir, SnapshotSettings)); err != nil {
		t.Fatal(err)
	}
	pluginsBytes := []byte(`{"plugins":[{"id":"org.example.one","version":"1.0.0"}]}` + "\n")
	if err := os.WriteFile(filepath.Join(dir, SnapshotPlugins), pluginsBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = a.continuity.PendingCarried(cfg)
	if err != nil || len(got) != 1 || string(got[SnapshotPlugins]) != string(pluginsBytes) {
		t.Fatalf("plugins-only snapshot failed: got=%q err=%v", got, err)
	}

	if err := os.WriteFile(filepath.Join(dir, SnapshotSettings), settingsBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	ioErr := errors.New("input/output error")
	for _, failMember := range []string{SnapshotPlugins, SnapshotSettings} {
		a.continuity.SetReadCarriedFileForTest(func(p string) ([]byte, error) {
			if filepath.Base(p) == failMember {
				return nil, &os.PathError{Op: "read", Path: p, Err: ioErr}
			}
			return os.ReadFile(p)
		})
		got, err := a.continuity.PendingCarried(cfg)
		if got != nil {
			t.Fatalf("fail %s: returned partial carried map: %q", failMember, got)
		}
		var cre *CarriedReadError
		if !errors.As(err, &cre) || !errors.Is(err, ioErr) || cre.Members[failMember] == nil || !strings.Contains(err.Error(), failMember) {
			t.Fatalf("fail %s: expected *CarriedReadError naming %s, got %T %v", failMember, failMember, err, err)
		}

		for _, n := range []string{SnapshotSettings, SnapshotPlugins} {
			if _, serr := os.Stat(filepath.Join(dir, n)); serr != nil {
				t.Fatalf("fail %s: pending member %s vanished: %v", failMember, n, serr)
			}
		}

		a.continuity.SetReadCarriedFileForTest(nil)
		both, err := a.continuity.PendingCarried(cfg)
		if err != nil || string(both[SnapshotSettings]) != string(settingsBytes) || string(both[SnapshotPlugins]) != string(pluginsBytes) {
			t.Fatalf("after %s recovered: got=%q err=%v", failMember, both, err)
		}
	}
}
