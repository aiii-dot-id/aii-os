package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/continuity"
	"github.com/aiii-dot-id/aii-os/internal/continuity/continuitytest"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func TestAStartSignsTheSnapshotsKeptFromBeforeSigning(t *testing.T) {
	r := newRestoreRig(t)
	_, snap := r.lived(t, 1, "kept", true)
	a := r.boot(t)
	set := filepath.Join(a.backupsDir(a.configSnapshot()), snap)
	key, err := os.ReadFile(continuity.SnapshotKeyPath(r.keyPath))
	if err != nil {
		stopApp(t, a)
		t.Fatalf("rig: snapshot key: %v", err)
	}
	defer continuitytest.Wipe(key)
	if err := continuitytest.Unsign(set, key); err != nil {
		stopApp(t, a)
		t.Fatalf("rig: the pass's snapshot is not signed: %v", err)
	}
	if err := a.store.SetContinuityStatus(store.ContinuityStatus{Outcome: store.ContinuityOK, Snapshot: snap, Encrypted: true}); err != nil {
		stopApp(t, a)
		t.Fatal(err)
	}
	stopApp(t, a)

	a = r.boot(t)
	defer stopApp(t, a)
	deadline := time.Now().Add(30 * time.Second)
	for {
		st, ok, _ := a.store.ContinuityStatus()
		if ok && st.Signed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("THE START DID NOT SIGN THE SNAPSHOT IT KEEPS: status %+v", st)
		}
		time.Sleep(50 * time.Millisecond)
	}
	opened := openAppFixtureBackup(t, a, snap)
	if _, err := os.Stat(filepath.Join(opened, continuity.SnapshotSumsSig)); err != nil {
		t.Fatalf("the signed archive does not carry %s: %v", continuity.SnapshotSumsSig, err)
	}
	if out, err := continuityDoor(a).Verify(t.Context(), snap); err != nil {
		t.Fatalf("the snapshot signed at the start does not prove: %v %s", err, out)
	}
}
