package continuity

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/escrow"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func escrowFileOf(t *testing.T, r *Runtime) []byte {
	t.Helper()
	file, _, err := r.escrowCreateHere([]byte(pagePass))
	if err != nil {
		t.Fatalf("rig: the page could not make an escrow file: %v", err)
	}
	return file
}

func keyHome(t *testing.T) (a *testApp, fileA, fileB, keyA []byte, snapA string) {
	t.Helper()
	a, _, fileA, fileB, keyA, snapA = keyHomeAt(t)
	return
}

func keyHomeAt(t *testing.T) (a *testApp, keyPath string, fileA, fileB, keyA []byte, snapA string) {
	t.Helper()
	a, _, keyPath = maintApp(t)
	r, cfg := a.continuity, a.configSnapshot()
	path := r.snapshotKeyPath(cfg)
	b, err := escrow.NewSnapshotKey()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	escrow.Wipe(b)
	fileB = escrowFileOf(t, r)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	keyA, _ = hostSnapshotKey(t, a)
	fileA = escrowFileOf(t, r)
	if _, err := r.escrowCheckHere(fileA, []byte(pagePass)); err != nil {
		t.Fatalf("rig: A's escrow did not check: %v", err)
	}
	made, err := r.takeOnDemand(t.Context(), false, time.Now())
	if err != nil || !made.Encrypted {
		t.Fatalf("rig: a snapshot under A: %+v, %v", made, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	return a, keyPath, fileA, fileB, keyA, made.Name
}

func noKeyAt(t *testing.T, path, what string) {
	t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("%s wrote a key: %v", what, err)
	}
}

func keyIs(t *testing.T, path string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("the key in place is not the one wanted: %v", err)
	}
}

func TestTheCheckPutsBackTheKeyAVerifiedReceiptNames(t *testing.T) {
	a, fileA, fileB, keyA, _ := keyHome(t)
	defer escrow.Wipe(keyA)
	r, cfg := a.continuity, a.configSnapshot()
	path := r.snapshotKeyPath(cfg)
	if _, err := r.escrowPutBackHere(fileB, []byte(pagePass)); err == nil || !strings.Contains(err.Error(), "different snapshot key") {
		t.Errorf("a file for another key is not refused as that: %v", err)
	}
	noKeyAt(t, path, "a file for another key")
	v, err := r.escrowPutBackHere(fileA, []byte(pagePass))
	if err != nil || !strings.Contains(v.EscrowCheckSaid, "last had checked") || !v.Encrypting {
		t.Fatalf("the escrow that holds the checked key did not put it back: %v, %q, encrypting %v", err, v.EscrowCheckSaid, v.Encrypting)
	}
	keyIs(t, path, keyA)
}

func TestWithNoReceiptTheCheckPutsBackAKeyThatOpensTheNewestSnapshot(t *testing.T) {
	a, fileA, fileB, keyA, snapA := keyHome(t)
	defer escrow.Wipe(keyA)
	r, cfg := a.continuity, a.configSnapshot()
	path := r.snapshotKeyPath(cfg)
	if err := os.Remove(r.escrowReceiptPath(cfg)); err != nil {
		t.Fatal(err)
	}
	if _, err := r.escrowPutBackHere(fileB, []byte(pagePass)); err == nil || !strings.Contains(err.Error(), "does not open the newest snapshot") {
		t.Errorf("a key that does not open the newest snapshot is not refused as that: %v", err)
	}
	noKeyAt(t, path, "a key that does not open the newest snapshot")
	v, err := r.escrowPutBackHere(fileA, []byte(pagePass))
	said := v.EscrowCheckSaid
	if err != nil || !strings.Contains(said, "opens the newest snapshot kept here, "+snapA) || strings.Contains(said, "original") || strings.Contains(said, "last had checked") || !v.Encrypting {
		t.Fatalf("the key that opens the newest snapshot did not go back, or is called more than it was shown to be: %v, %q", err, said)
	}
	keyIs(t, path, keyA)
}

func TestAFaultyReceiptPutsNoKeyBackAndTheNewKeyStaysOpen(t *testing.T) {
	stranger, err := crypto.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	for name, spoil := range map[string]func(t *testing.T, a *testApp, keyA []byte){
		"a receipt that does not parse": func(t *testing.T, a *testApp, _ []byte) {
			if err := os.WriteFile(a.continuity.escrowReceiptPath(a.configSnapshot()), []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"another identity's receipt": func(t *testing.T, a *testApp, keyA []byte) {
			recipientA, err := escrow.SnapshotRecipient(keyA)
			if err != nil {
				t.Fatal(err)
			}
			checkedEscrow(t, a, stranger, recipientA)
		},
	} {
		t.Run(name, func(t *testing.T) {
			a, fileA, _, keyA, _ := keyHome(t)
			defer escrow.Wipe(keyA)
			r, cfg := a.continuity, a.configSnapshot()
			path := r.snapshotKeyPath(cfg)
			spoil(t, a, keyA)
			if reason, _ := r.absentSnapshotKey(cfg); reason != store.UnencryptedOriginalKeyMissing {
				t.Fatalf("rig: the state is %q", reason)
			}
			if _, err := r.escrowPutBackHere(fileA, []byte(pagePass)); err == nil || !strings.Contains(err.Error(), "does not read as this identity's") {
				t.Errorf("a key was put back against a faulty record, or the refusal does not say why: %v", err)
			}
			noKeyAt(t, path, "a check against a faulty record")
			if _, err := r.startNewSnapshotKey(); err != nil {
				t.Errorf("the new key is not open beside a faulty record: %v", err)
			}
		})
	}
}

func TestAReceiptPlaceThatIsNotAFileStopsBothKeyActs(t *testing.T) {
	a, fileA, _, keyA, _ := keyHome(t)
	defer escrow.Wipe(keyA)
	r, cfg := a.continuity, a.configSnapshot()
	path, receipt := r.snapshotKeyPath(cfg), r.escrowReceiptPath(cfg)
	if err := os.Remove(receipt); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(receipt, 0o700); err != nil {
		t.Fatal(err)
	}
	if v := r.continuityView(); v.Unencrypted != store.UnencryptedKeyHistoryUnknown || !strings.Contains(v.UnencryptedText, "holds something that is not a file") {
		t.Fatalf("the fault is not named: %q, %q", v.Unencrypted, v.UnencryptedText)
	}
	if _, err := r.escrowPutBackHere(fileA, []byte(pagePass)); err == nil {
		t.Error("the check put a key back past a fault of the disk")
	}
	if _, err := r.startNewSnapshotKey(); err == nil {
		t.Error("a new key was started past a fault of the disk")
	}
	noKeyAt(t, path, "an act past a fault of the disk")
	if st, err := os.Lstat(receipt); err != nil || !st.IsDir() {
		t.Errorf("the folder in the receipt's place was moved: %v", err)
	}
}

func TestAKeyPutBackWhoseRecordFailedStaysAndTheSameFileSignsIt(t *testing.T) {
	defer func() { writeEscrowReceipt = escrow.WriteReceipt }()
	a, fileA, _, keyA, _ := keyHome(t)
	defer escrow.Wipe(keyA)
	r, cfg := a.continuity, a.configSnapshot()
	path := r.snapshotKeyPath(cfg)
	if err := os.Remove(r.escrowReceiptPath(cfg)); err != nil {
		t.Fatal(err)
	}
	writeEscrowReceipt = func(*crypto.KeyPair, string, string, time.Time) (escrow.Receipt, bool, error) {
		return escrow.Receipt{}, false, errors.New("no room for the receipt")
	}
	if _, err := r.escrowPutBackHere(fileA, []byte(pagePass)); err == nil || !strings.Contains(err.Error(), "is put back") {
		t.Fatalf("a key put back whose record failed is not said as back: %v", err)
	}
	keyIs(t, path, keyA)
	writeEscrowReceipt = escrow.WriteReceipt
	r = restartRuntime(t, a)
	keyIs(t, path, keyA)
	if v, err := r.escrowCheckHere(fileA, []byte(pagePass)); err != nil || !v.Encrypting {
		t.Fatalf("the same file checked again did not sign the key that was put back: %v", err)
	}

	b, fileB, _, keyB, _ := keyHome(t)
	defer escrow.Wipe(keyB)
	rb, cfgB := b.continuity, b.configSnapshot()
	if err := os.Remove(rb.escrowReceiptPath(cfgB)); err != nil {
		t.Fatal(err)
	}
	writeEscrowReceipt = func(kp *crypto.KeyPair, recipient, keyPath string, at time.Time) (escrow.Receipt, bool, error) {
		rec, published, err := escrow.WriteReceipt(kp, recipient, keyPath, at)
		if err != nil {
			return rec, published, err
		}
		return rec, true, errors.New("the folder /sentinel-receipt-folder-9c1 was not synced")
	}
	v, err := rb.escrowPutBackHere(fileB, []byte(pagePass))
	if err != nil || !strings.Contains(v.EscrowCheckSaid, "could not confirm") || strings.Contains(v.EscrowCheckSaid, "sentinel") || !v.Encrypting {
		t.Fatalf("a receipt written with its durability unproven is not said as that: %v, %q", err, v.EscrowCheckSaid)
	}
	keyIs(t, rb.snapshotKeyPath(cfgB), keyB)
}

func TestAnUnknownHistoryNamesItsCauseInThePersonsWords(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		spoil      func(t *testing.T, r *Runtime, cfg Settings)
	}{
		{"the backups folder", "backups folder cannot be listed", func(t *testing.T, r *Runtime, cfg Settings) {
			dir := r.BackupsDir(cfg)
			if err := os.RemoveAll(dir); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(dir, []byte("not a directory"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"a snapshot's entry", "An entry where a snapshot belongs, ledger-20261120T010000Z-seq3.tar.age, is not a file", func(t *testing.T, r *Runtime, cfg Settings) {
			dir := r.BackupsDir(cfg)
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			unrelated := filepath.Join(t.TempDir(), "unrelated")
			if err := os.WriteFile(unrelated, []byte("an ordinary unrelated file"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(unrelated, filepath.Join(dir, "ledger-20261120T010000Z-seq3.tar.age")); err != nil {
				t.Fatal(err)
			}
		}},
		{"the receipt's place", "holds something that is not a file, so the snapshot key's history cannot be established. No key is made until it is put right. The host log names it.", func(t *testing.T, r *Runtime, cfg Settings) {
			if err := os.Mkdir(r.escrowReceiptPath(cfg), 0o700); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _, _ := maintApp(t)
			r, cfg := a.continuity, a.configSnapshot()
			key, _ := hostSnapshotKey(t, a)
			escrow.Wipe(key)
			if err := os.Remove(r.snapshotKeyPath(cfg)); err != nil {
				t.Fatal(err)
			}
			tc.spoil(t, r, cfg)
			v := r.continuityView()
			if v.Unencrypted != store.UnencryptedKeyHistoryUnknown || !strings.Contains(v.UnencryptedText, tc.want) {
				t.Fatalf("the cause is not named: %q, %q", v.Unencrypted, v.UnencryptedText)
			}
			if v.NewKeyOpen {
				t.Error("a new key is offered past a fault of the disk")
			}
			if _, err := r.startNewSnapshotKey(); err == nil {
				t.Error("a new key was started past a fault of the disk")
			}
			if strings.Contains(v.UnencryptedText, "aii ") || strings.Contains(v.UnencryptedText, "/") {
				t.Errorf("the words send a person to a terminal or a path: %q", v.UnencryptedText)
			}
		})
	}
}

func TestTheNewKeyReachesARecordOfTheCheckThatDoesNotRead(t *testing.T) {
	stranger, err := crypto.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	for name, spoil := range map[string]func(t *testing.T, a *testApp, keyA []byte){
		"a receipt that does not parse": func(t *testing.T, a *testApp, _ []byte) {
			if err := os.WriteFile(a.continuity.escrowReceiptPath(a.configSnapshot()), []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"another identity's receipt": func(t *testing.T, a *testApp, keyA []byte) {
			recipientA, err := escrow.SnapshotRecipient(keyA)
			if err != nil {
				t.Fatal(err)
			}
			checkedEscrow(t, a, stranger, recipientA)
		},
	} {
		t.Run(name, func(t *testing.T) {
			a, _, _ := maintApp(t)
			r, cfg := a.continuity, a.configSnapshot()
			keyA, _ := hostSnapshotKey(t, a)
			defer escrow.Wipe(keyA)
			spoil(t, a, keyA)
			if err := os.Remove(r.snapshotKeyPath(cfg)); err != nil {
				t.Fatal(err)
			}
			v := r.continuityView()
			if v.Unencrypted != store.UnencryptedKeyHistoryUnknown || !v.NewKeyOpen || !strings.Contains(v.UnencryptedText, "does not read as this identity's") {
				t.Fatalf("the page does not say why, or does not offer the new key: %q, open %v, %q", v.Unencrypted, v.NewKeyOpen, v.UnencryptedText)
			}
			if _, err := r.startNewSnapshotKey(); err != nil {
				t.Fatalf("the new key is not open here: %v", err)
			}
			pageEscrow(t, r)
			if v := r.continuityView(); !v.Encrypting {
				t.Errorf("the new key's escrow did not end the state: %q", v.Unencrypted)
			}
		})
	}
}

func TestAPlainCheckWhoseReceiptIsNotConfirmedOnTheDiskSaysSo(t *testing.T) {
	defer func() { writeEscrowReceipt = escrow.WriteReceipt }()
	a, _, _ := maintApp(t)
	r := a.continuity
	key, _ := hostSnapshotKey(t, a)
	escrow.Wipe(key)
	file := escrowFileOf(t, r)
	writeEscrowReceipt = func(kp *crypto.KeyPair, recipient, keyPath string, at time.Time) (escrow.Receipt, bool, error) {
		rec, published, err := escrow.WriteReceipt(kp, recipient, keyPath, at)
		if err != nil {
			return rec, published, err
		}
		return rec, true, errors.New("the folder /sentinel-receipt-folder-4d2 was not synced")
	}
	v, err := r.escrowCheckHere(file, []byte(pagePass))
	if err != nil || !strings.Contains(v.EscrowCheckSaid, "could not confirm") || strings.Contains(v.EscrowCheckSaid, "sentinel") || !v.Encrypting {
		t.Fatalf("a check whose receipt is not confirmed on the disk is said as plain success: %v, %q", err, v.EscrowCheckSaid)
	}
}

func TestOnlyThePutBackAskedForPutsAKeyBack(t *testing.T) {
	a, fileA, _, keyA, _ := keyHome(t)
	defer escrow.Wipe(keyA)
	r, cfg := a.continuity, a.configSnapshot()
	path := r.snapshotKeyPath(cfg)
	if _, err := r.escrowCheckHere(fileA, []byte(pagePass)); err == nil || !strings.Contains(err.Error(), "missing its snapshot key") {
		t.Errorf("a plain check did not leave the key to the put-back: %v", err)
	}
	noKeyAt(t, path, "a plain check")
	if _, err := r.escrowPutBackHere(fileA, []byte(pagePass)); err != nil {
		t.Fatalf("the put-back asked for did not restore the key: %v", err)
	}
	keyIs(t, path, keyA)
}

func TestTheEvidenceDecidesWhichKeyGoesBack(t *testing.T) {
	t.Run("a receipt for B, A's snapshot kept", func(t *testing.T) {
		a, _, fileA, fileB, keyA, _ := keyHomeAt(t)
		defer escrow.Wipe(keyA)
		r, cfg := a.continuity, a.configSnapshot()
		path := r.snapshotKeyPath(cfg)
		keyB := putEscrowedKey(t, r, path, fileB)
		defer escrow.Wipe(keyB)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if _, err := r.escrowPutBackHere(fileA, []byte(pagePass)); err == nil {
			t.Error("A went back against a receipt that names B")
		}
		noKeyAt(t, path, "A against B's receipt")
		if _, err := r.escrowPutBackHere(fileB, []byte(pagePass)); err != nil {
			t.Fatalf("B, which the receipt names, did not go back: %v", err)
		}
		keyIs(t, path, keyB)
	})
	t.Run("no receipt, A's and a newer B's snapshot kept", func(t *testing.T) {
		a, keyPath, fileA, fileB, keyA, _ := keyHomeAt(t)
		defer escrow.Wipe(keyA)
		r, cfg := a.continuity, a.configSnapshot()
		path := r.snapshotKeyPath(cfg)
		keyB := putEscrowedKey(t, r, path, fileB)
		defer escrow.Wipe(keyB)
		appendFixtureEvent(t, a, keyPath, "exp_under_b")
		madeB, err := r.takeOnDemand(t.Context(), false, time.Now())
		if err != nil || !madeB.Encrypted {
			t.Fatalf("rig: a snapshot under B: %+v, %v", madeB, err)
		}
		for _, p := range []string{path, r.escrowReceiptPath(cfg)} {
			if err := os.Remove(p); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := r.escrowPutBackHere(fileA, []byte(pagePass)); err == nil {
			t.Error("A, which opens only an older snapshot, went back")
		}
		noKeyAt(t, path, "A against the newest snapshot")
		v, err := r.escrowPutBackHere(fileB, []byte(pagePass))
		if err != nil || !strings.Contains(v.EscrowCheckSaid, madeB.Name) {
			t.Fatalf("B, which opens the newest snapshot, did not go back: %v, %q", err, v.EscrowCheckSaid)
		}
		keyIs(t, path, keyB)
	})
}

func putEscrowedKey(t *testing.T, r *Runtime, path string, file []byte) []byte {
	t.Helper()
	c, _, err := r.openEscrow(file, []byte(pagePass))
	if err != nil || c.SnapshotKey == nil {
		t.Fatalf("rig: the escrow file did not open: %v", err)
	}
	key := append([]byte(nil), c.SnapshotKey...)
	c.Wipe()
	if err := os.WriteFile(path, key, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.escrowCheckHere(file, []byte(pagePass)); err != nil {
		t.Fatalf("rig: the escrow did not check with its key in place: %v", err)
	}
	return key
}

func TestAFailedRecordAfterAPutBackSaysWhetherSnapshotsGoOn(t *testing.T) {
	defer func() { writeEscrowReceipt = escrow.WriteReceipt }()
	a, fileA, _, keyA, _ := keyHome(t)
	defer escrow.Wipe(keyA)
	r, cfg := a.continuity, a.configSnapshot()
	writeEscrowReceipt = func(*crypto.KeyPair, string, string, time.Time) (escrow.Receipt, bool, error) {
		return escrow.Receipt{}, false, errors.New("no room for the receipt")
	}
	_, err := r.escrowPutBackHere(fileA, []byte(pagePass))
	if err == nil || !strings.Contains(err.Error(), "snapshots go on") {
		t.Fatalf("a failed record beside a receipt that names the key put back is not said as snapshots going on: %v", err)
	}
	if v := r.continuityView(); !v.Encrypting {
		t.Errorf("the receipt that names the key does not stand: %q", v.Unencrypted)
	}
	keyIs(t, r.snapshotKeyPath(cfg), keyA)
}

func TestALinkWhereTheReceiptBelongsIsNamedAndNeverRead(t *testing.T) {
	a, fileA, _, keyA, _ := keyHome(t)
	defer escrow.Wipe(keyA)
	r, cfg := a.continuity, a.configSnapshot()
	receipt := r.escrowReceiptPath(cfg)
	target := filepath.Join(t.TempDir(), "a-receipt-elsewhere.json")
	if raw, err := os.ReadFile(receipt); err != nil || os.WriteFile(target, raw, 0o600) != nil {
		t.Fatalf("rig: %v", err)
	}
	if err := os.Remove(receipt); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, receipt); err != nil {
		t.Fatal(err)
	}
	reads := 0
	receiptOpenSeam = func() { reads++ }
	defer func() { receiptOpenSeam = nil }()
	v := r.continuityView()
	if v.Unencrypted != store.UnencryptedKeyHistoryUnknown || !strings.Contains(v.UnencryptedText, "holds something that is not a file") || v.NewKeyOpen {
		t.Errorf("a link where the receipt belongs is not named, or a key act is offered: %q, %q, open %v", v.Unencrypted, v.UnencryptedText, v.NewKeyOpen)
	}
	if _, err := r.startNewSnapshotKey(); err == nil {
		t.Error("a new key was started past a link where the receipt belongs")
	}
	if _, err := r.escrowPutBackHere(fileA, []byte(pagePass)); err == nil {
		t.Error("a key was put back past a link where the receipt belongs")
	}
	if reads != 0 {
		t.Errorf("THE RECEIPT'S READER OPENED A REJECTED ENTRY %d times", reads)
	}
	noKeyAt(t, r.snapshotKeyPath(cfg), "an act past a link")
	if st, err := os.Lstat(receipt); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link was moved: %v", err)
	}
}

func TestARetryOfThePlainCheckThatWarnsAgainSaysItAgain(t *testing.T) {
	defer func() { writeEscrowReceipt = escrow.WriteReceipt }()
	a, _, _ := maintApp(t)
	r := a.continuity
	key, _ := hostSnapshotKey(t, a)
	escrow.Wipe(key)
	file := escrowFileOf(t, r)
	writeEscrowReceipt = func(kp *crypto.KeyPair, recipient, keyPath string, at time.Time) (escrow.Receipt, bool, error) {
		rec, published, err := escrow.WriteReceipt(kp, recipient, keyPath, at)
		if err != nil {
			return rec, published, err
		}
		return rec, true, errors.New("not synced")
	}
	for i := 0; i < 2; i++ {
		if v, err := r.escrowCheckHere(file, []byte(pagePass)); err != nil || !strings.Contains(v.EscrowCheckSaid, "could not confirm") {
			t.Fatalf("check %d with a receipt not confirmed on the disk: %v, %q", i+1, err, v.EscrowCheckSaid)
		}
	}
}

func TestTheHostLogNamesTheReceiptsPlace(t *testing.T) {
	a, _, _ := maintApp(t)
	r, cfg := a.continuity, a.configSnapshot()
	key, _ := hostSnapshotKey(t, a)
	escrow.Wipe(key)
	if err := os.Remove(r.snapshotKeyPath(cfg)); err != nil {
		t.Fatal(err)
	}
	receipt := r.escrowReceiptPath(cfg)
	if err := os.Mkdir(receipt, 0o700); err != nil {
		t.Fatal(err)
	}
	log := logsink.CaptureForTest(t)
	r.EnsureSnapshotKey(cfg)
	if !strings.Contains(log.String(), receipt) {
		t.Errorf("the host log does not name the receipt's place: %s", log.String())
	}
	if v := r.continuityView(); strings.Contains(v.UnencryptedText, receipt) {
		t.Errorf("the page's words carry a path: %q", v.UnencryptedText)
	}
}

func TestEverySentenceTowardANewKeySaysToKeepTheOldEscrow(t *testing.T) {
	const keep = "Keep any escrow file of the original key: it is what opens them."
	if !strings.Contains(unencryptedForPerson(store.UnencryptedOriginalKeyMissing), keep) {
		t.Error("the person's line where the original is missing")
	}
	if !strings.Contains(historyUnknownForPerson(keyHistory{cause: errReceiptFault}), keep) {
		t.Error("the person's line where only the record does not read")
	}
	a, fileA, _, keyA, _ := keyHome(t)
	defer escrow.Wipe(keyA)
	if err := os.WriteFile(a.continuity.escrowReceiptPath(a.configSnapshot()), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.continuity.escrowPutBackHere(fileA, []byte(pagePass)); err == nil || !strings.Contains(err.Error(), keep) {
		t.Errorf("the put-back's refusal beside a faulty record: %v", err)
	}
}
