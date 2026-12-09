package continuity

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/escrow"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func restartRuntime(t *testing.T, a *testApp) *Runtime {
	t.Helper()
	if err := a.store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := a.ledger.Close(); err != nil {
		t.Fatal(err)
	}
	var err error
	if a.store, err = store.NewForTest(a.cfg.Identity.DBPath); err != nil {
		t.Fatal(err)
	}
	if a.ledger, err = ledger.New(a.cfg.Identity.LedgerPath); err != nil {
		t.Fatal(err)
	}
	a.door.st, a.door.lg = a.store, a.ledger
	a.continuity = New(a.wires())
	a.continuity.EnsureSnapshotKey(a.configSnapshot())
	return a.continuity
}

func pageEscrow(t *testing.T, r *Runtime) {
	t.Helper()
	file, _, err := r.escrowCreateHere([]byte(pagePass))
	if err != nil {
		t.Fatalf("the page could not make an escrow file: %v", err)
	}
	if _, err := r.escrowCheckHere(file, []byte(pagePass)); err != nil {
		t.Fatalf("the page could not check the escrow file it made: %v", err)
	}
}

func lostOriginalKey(t *testing.T) (a *testApp, keyPath string, keyA []byte, recipientA, snapA string) {
	t.Helper()
	a, _, keyPath = maintApp(t)
	r, cfg := a.continuity, a.configSnapshot()
	keyA, recipientA = hostSnapshotKey(t, a)
	checkedEscrow(t, a, a.door.kp, recipientA)
	made, err := r.takeOnDemand(t.Context(), false, time.Now())
	if err != nil || !made.Encrypted {
		t.Fatalf("rig: a snapshot under the original key: %+v, %v", made, err)
	}
	if err := os.Remove(r.snapshotKeyPath(cfg)); err != nil {
		t.Fatal(err)
	}
	if reason, _ := r.absentSnapshotKey(cfg); reason != store.UnencryptedOriginalKeyMissing {
		t.Fatalf("rig: the state is %q, not the original key missing", reason)
	}
	return a, keyPath, keyA, recipientA, made.Name
}

func TestANewSnapshotKeyIsThePersonsActWhereTheOriginalIsMissing(t *testing.T) {
	a, keyPath, keyA, recipientA, snapA := lostOriginalKey(t)
	defer escrow.Wipe(keyA)
	r, cfg := a.continuity, a.configSnapshot()
	path, receipt, dir := r.snapshotKeyPath(cfg), r.escrowReceiptPath(cfg), r.BackupsDir(cfg)
	receiptBefore, err := os.ReadFile(receipt)
	if err != nil {
		t.Fatal(err)
	}
	r = restartRuntime(t, a)
	absent := func(what string) {
		t.Helper()
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("%s wrote a key: %v", what, err)
		}
	}

	a.safe.Store(true)
	if _, err := r.startNewSnapshotKey(); err == nil || !strings.Contains(err.Error(), "SAFE") {
		t.Errorf("a SAFE start did not refuse in words that say so: %v", err)
	}
	a.safe.Store(false)
	absent("a SAFE start")
	absent("a start before the act")
	door := r.w.DoorKey
	r.w.DoorKey = func() *crypto.KeyPair { return nil }
	_, err = r.startNewSnapshotKey()
	r.w.DoorKey = door
	if err == nil {
		t.Error("a start with the identity's key closed did not refuse")
	}
	absent("a start with the identity's key closed")
	r.maint.mu.Lock()
	_, err = r.startNewSnapshotKey()
	r.maint.mu.Unlock()
	if err == nil {
		t.Error("the act did not refuse while a pass held the snapshot lock")
	}
	absent("the act under a pass")

	log := logsink.CaptureForTest(t)
	said, err := r.startNewSnapshotKey()
	if err != nil || said == "" {
		t.Fatalf("the act in the missing state: %q, %v", said, err)
	}
	keyB, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("no key after the act: %v", err)
	}
	defer escrow.Wipe(keyB)
	recipientB, err := escrow.SnapshotRecipient(keyB)
	if err != nil || recipientB == recipientA {
		t.Fatalf("the new key is not a new key: %v", err)
	}
	if after, _ := os.ReadFile(receipt); !bytes.Equal(after, receiptBefore) {
		t.Error("the act changed the escrow receipt")
	}
	if !log.Contains("snapshot.decision: ") || !log.Contains("open only with") {
		t.Errorf("the host log does not record the decision: %s", log.String())
	}
	if v := r.continuityView(); v.Encrypting || v.Unencrypted != store.UnencryptedReceiptMismatch {
		t.Errorf("after the act the page does not lead to a new escrow: encrypting %v, reason %q", v.Encrypting, v.Unencrypted)
	}

	if _, err := r.startNewSnapshotKey(); err == nil {
		t.Error("a second press started another key")
	}
	r = restartRuntime(t, a)
	if now, _ := os.ReadFile(path); !bytes.Equal(now, keyB) {
		t.Fatal("the new key was written over")
	}
	if made, err := r.takeOnDemand(t.Context(), false, time.Now()); err == nil || made.Name != "" {
		t.Fatalf("a snapshot was made before the new key's escrow was checked: %+v, %v", made, err)
	}

	if _, err := escrow.OpenSnapshot(filepath.Join(dir, snapA), keyA, filepath.Join(t.TempDir(), "a")); err != nil {
		t.Errorf("the old snapshot no longer opens with the original key: %v", err)
	}
	if escrow.SnapshotKeyOpens(filepath.Join(dir, snapA), keyB) == nil {
		t.Error("the new key opens a snapshot made with the original")
	}

	pageEscrow(t, r)
	appendFixtureEvent(t, a, keyPath, "exp_after_new_key")
	madeB, err := r.takeOnDemand(t.Context(), false, time.Now())
	if err != nil || !madeB.Encrypted {
		t.Fatalf("no encrypted snapshot after the new key's escrow was checked: %+v, %v", madeB, err)
	}
	if _, err := escrow.OpenSnapshot(filepath.Join(dir, madeB.Name), keyB, filepath.Join(t.TempDir(), "b")); err != nil {
		t.Errorf("the new snapshot does not open with the new key: %v", err)
	}
}

func TestANewKeyLostBeforeItsEscrowIsMissingAgainAndNoStartMakesOne(t *testing.T) {
	a, _, keyA, _, snapA := lostOriginalKey(t)
	defer escrow.Wipe(keyA)
	r, cfg := a.continuity, a.configSnapshot()
	path, dir := r.snapshotKeyPath(cfg), r.BackupsDir(cfg)
	if _, err := r.startNewSnapshotKey(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if reason, _ := r.absentSnapshotKey(cfg); reason != store.UnencryptedOriginalKeyMissing {
		t.Fatalf("a lost new key reads as %q", reason)
	}
	r = restartRuntime(t, a)
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("a start made a key while the original's evidence stands: %v", err)
	}
	if _, err := escrow.OpenSnapshot(filepath.Join(dir, snapA), keyA, filepath.Join(t.TempDir(), "a")); err != nil {
		t.Errorf("the old snapshot changed: %v", err)
	}
	if _, err := r.startNewSnapshotKey(); err != nil {
		t.Errorf("the act is not open again after the new key was lost: %v", err)
	}
}

func TestNoNewKeyIsStartedWhereTheKeysHistoryIsUnknown(t *testing.T) {
	a, _, _ := maintApp(t)
	r, cfg := a.continuity, a.configSnapshot()
	key, _ := hostSnapshotKey(t, a)
	escrow.Wipe(key)
	dir := r.BackupsDir(cfg)
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(r.snapshotKeyPath(cfg)); err != nil {
		t.Fatal(err)
	}
	if reason, _ := r.absentSnapshotKey(cfg); reason != store.UnencryptedKeyHistoryUnknown {
		t.Fatalf("rig: the state is %q", reason)
	}
	if _, err := r.startNewSnapshotKey(); err == nil {
		t.Error("a new key was started where the key's history is unknown")
	}
	if _, err := os.Lstat(r.snapshotKeyPath(cfg)); !os.IsNotExist(err) {
		t.Errorf("a key was written: %v", err)
	}
}

func TestTheNewKeysRefusalAndWarningKeepPathsToTheHostLog(t *testing.T) {
	const sentinel = "/sentinel-identity-folder-7f3a"
	a, _, keyA, _, _ := lostOriginalKey(t)
	escrow.Wipe(keyA)
	r, cfg := a.continuity, a.configSnapshot()
	path := r.snapshotKeyPath(cfg)
	defer func() { publishSnapshotKey = escrow.PublishSecret }()

	log := logsink.CaptureForTest(t)
	publishSnapshotKey = func([]byte, string) (bool, error) {
		return false, &os.PathError{Op: "open", Path: sentinel + "/snapshot.key", Err: syscall.EACCES}
	}
	_, err := r.startNewSnapshotKey()
	if err == nil || strings.Contains(err.Error(), "sentinel") {
		t.Fatalf("a failed publication: %v", err)
	}
	if !strings.Contains(log.String(), sentinel) {
		t.Errorf("the host log does not hold the system's error: %s", log.String())
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("a failed publication left a key: %v", err)
	}

	publishSnapshotKey = func(data []byte, p string) (bool, error) {
		if published, err := escrow.PublishSecret(data, p); !published {
			return published, err
		}
		return true, &os.PathError{Op: "sync", Path: sentinel, Err: syscall.EIO}
	}
	said, err := r.startNewSnapshotKey()
	if err != nil || strings.Contains(said, "sentinel") || !strings.Contains(said, "could not confirm") {
		t.Fatalf("a publication with a warning: %q, %v", said, err)
	}
	key, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the warned key is not in place: %v", err)
	}
	defer escrow.Wipe(key)
	publishSnapshotKey = escrow.PublishSecret
	if _, err := r.startNewSnapshotKey(); err == nil {
		t.Error("a press after the warning started another key")
	}
	restartRuntime(t, a)
	if now, _ := os.ReadFile(path); !bytes.Equal(now, key) {
		t.Error("the warned key did not stay as it was")
	}
}
