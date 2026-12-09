package continuity

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/escrow"
	"github.com/aiii-dot-id/aii-os/internal/fileperm"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

// snapshot_encrypt_test.go — a snapshot is encrypted only when losing the
// machine would not lose it, and what is published is what was verified.

// hostSnapshotKey puts a snapshot key beside the identity key, as a normal
// boot does, and returns it with its recipient.
func hostSnapshotKey(t *testing.T, a *testApp) (key []byte, recipient string) {
	t.Helper()
	cfg := a.configSnapshot()
	a.continuity.EnsureSnapshotKey(cfg)
	key, err := os.ReadFile(a.continuity.snapshotKeyPath(cfg))
	if err != nil {
		t.Fatalf("the boot made no snapshot key: %v", err)
	}
	recipient, err = escrow.SnapshotRecipient(key)
	if err != nil {
		t.Fatal(err)
	}
	return key, recipient
}

// checkedEscrow writes the receipt `aii escrow check` would: signed by kp,
// naming recipient.
func checkedEscrow(t *testing.T, a *testApp, kp *crypto.KeyPair, recipient string) {
	t.Helper()
	r, err := escrow.SignReceipt(kp, recipient, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(r)
	if err := os.WriteFile(a.continuity.escrowReceiptPath(a.configSnapshot()), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func snapshotsIn(t *testing.T, dir string) (plain, sealed []string) {
	t.Helper()
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		switch {
		case strings.HasPrefix(e.Name(), "."):
			t.Fatalf("debris in the snapshot set: %s", e.Name())
		case strings.HasSuffix(e.Name(), escrow.SnapshotSuffix):
			sealed = append(sealed, e.Name())
		case backupSeqRe.MatchString(e.Name()):
			plain = append(plain, e.Name())
		}
	}
	return plain, sealed
}

// Bad recovery evidence must reach the operator before any copy is made.
func TestUnprovenRecoveryRefusesTheSnapshotAndReportsTheReason(t *testing.T) {
	stranger, err := crypto.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	for name, prepare := range map[string]func(t *testing.T, a *testApp){
		"no snapshot key at all": func(*testing.T, *testApp) {},
		"a closed identity key": func(t *testing.T, a *testApp) {
			_, recipient := hostSnapshotKey(t, a)
			checkedEscrow(t, a, a.door.kp, recipient)
			a.continuity.w.DoorKey = func() *crypto.KeyPair { return nil }
		},
		"a key and no receipt": func(t *testing.T, a *testApp) { hostSnapshotKey(t, a) },
		"a receipt for a key since rotated": func(t *testing.T, a *testApp) {
			_, old := hostSnapshotKey(t, a)
			checkedEscrow(t, a, a.door.kp, old)
			replacement, err := escrow.NewSnapshotKey()
			if err != nil {
				t.Fatal(err)
			}
			defer escrow.Wipe(replacement)
			if err := os.WriteFile(a.continuity.snapshotKeyPath(a.configSnapshot()), replacement, 0600); err != nil {
				t.Fatal(err)
			}
		},
		"a receipt signed by another identity": func(t *testing.T, a *testApp) {
			_, recipient := hostSnapshotKey(t, a)
			checkedEscrow(t, a, stranger, recipient)
		},
		"a receipt that does not read": func(t *testing.T, a *testApp) {
			hostSnapshotKey(t, a)
			os.WriteFile(a.continuity.escrowReceiptPath(a.configSnapshot()), []byte("{not json"), 0o600)
		},
		"a receipt path that cannot be read": func(t *testing.T, a *testApp) {
			hostSnapshotKey(t, a)
			// A directory fails ReadFile even when tests run as root;
			// chmod would not establish a portable permission failure.
			if err := os.Mkdir(a.continuity.escrowReceiptPath(a.configSnapshot()), 0o700); err != nil {
				t.Fatal(err)
			}
		},
		"an unusable snapshot key": func(t *testing.T, a *testApp) {
			hostSnapshotKey(t, a)
			if err := os.WriteFile(a.continuity.snapshotKeyPath(a.configSnapshot()), []byte("not a key"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			a, _, _ := maintApp(t)
			prepare(t, a)
			dir := a.backupsDir(a.configSnapshot())
			a.continuity.runMaintenance(t.Context())
			plain, sealed := snapshotsIn(t, dir)
			if len(sealed)+len(plain) != 0 {
				t.Fatalf("published without recovery proof: %v %v", plain, sealed)
			}
			if _, err := os.Lstat(dir); !os.IsNotExist(err) {
				t.Fatalf("backup directory created or unreadable on refusal: %v", err)
			}
			if !operatorWasTold(t, a, "no new snapshot") {
				t.Fatal("missing operator notice")
			}
			st, ok, err := a.store.ContinuityStatus()
			if err != nil || !ok || st.Outcome != store.ContinuityFailed || !strings.Contains(st.Detail, "no new snapshot") {
				t.Fatalf("backup status: %+v %v", st, err)
			}
			if name == "a receipt path that cannot be read" && !strings.Contains(st.Detail, "could not be read") {
				t.Fatalf("missing cause: %s", st.Detail)
			}

		})
	}
}

// Repeated passes and reopening the same test identity do not turn an
// unchecked escrow into a published snapshot. Preserve both keys, the missing
// receipt, and the refusal on the backup page.
func TestUncheckedEscrowRemainsRefusedAcrossBackupsAndRestart(t *testing.T) {
	a, _, keyPath := maintApp(t)
	key, _ := hostSnapshotKey(t, a)
	identityKey, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	log := logsink.CaptureForTest(t)
	now := time.Now()
	for pass, id := range []string{"exp_before_restart", "exp_after_restart", "exp_repeated"} {
		if pass == 1 {
			if err := a.store.Close(); err != nil {
				t.Fatal(err)
			}
			if err := a.ledger.Close(); err != nil {
				t.Fatal(err)
			}
			a.store, err = store.NewForTest(a.cfg.Identity.DBPath)
			if err != nil {
				t.Fatal(err)
			}
			a.ledger, err = ledger.New(a.cfg.Identity.LedgerPath)
			if err != nil {
				t.Fatal(err)
			}
			a.door.st, a.door.lg = a.store, a.ledger
			a.continuity = New(a.wires())
			a.continuity.EnsureSnapshotKey(a.configSnapshot())
		}
		// Distinct signed records give distinct snapshot names without sleeps.
		appendFixtureEvent(t, a, keyPath, id)
		made, err := a.continuity.takeOnDemand(t.Context(), false, now)
		if err == nil || made.Name != "" {
			t.Fatalf("pass %d: %+v, %v", pass, made, err)
		}
		if notices, err := a.store.UndeliveredFor("operator"); err != nil || len(notices) != 0 {
			t.Fatalf("pass %d generated unsolicited notices: %+v, %v", pass, notices, err)
		}
		view := a.continuity.continuityView()
		if view.Encrypting || view.Unencrypted != store.UnencryptedNoEscrow || view.LastPass == nil || view.LastPass.Outcome != store.ContinuityFailed {
			t.Fatalf("pass %d hid plaintext backup status: %+v", pass, view)
		}
		read, err := a.continuity.continuityRead("", now)
		if err != nil || !strings.Contains(read, "encryption: new snapshots paused — no checked recovery copy of the snapshot key is recorded") {
			t.Fatalf("requested status: %q, %v", read, err)
		}
		if !strings.Contains(read, "escrow of your keys: none checked\n") {
			t.Fatalf("requested escrow status is not neutral: %q", read)
		}
	}
	if !log.Contains("maintenance.error") {
		t.Fatalf("snapshot refusals were absent from the maintenance log: %s", log.String())
	}
	for path, want := range map[string][]byte{keyPath: identityKey, a.continuity.snapshotKeyPath(a.cfg): key} {
		got, err := os.ReadFile(path)
		if err != nil || string(got) != string(want) {
			t.Fatalf("a backup changed its key at %s: %v", path, err)
		}
	}
	if _, err := os.Stat(a.continuity.escrowReceiptPath(a.cfg)); !os.IsNotExist(err) {
		t.Fatalf("a backup fabricated an escrow receipt: %v", err)
	}
}

// WITH A VERIFIED RECEIPT the snapshot is one encrypted file, nothing of
// it is published in the clear, and it is the proved set: opened, it holds
// the database at the captured record and passes its own checksum list.
func TestWithAVerifiedEscrowReceiptTheSnapshotIsEncryptedAndIsTheProvedSet(t *testing.T) {
	a, _, _ := maintApp(t)
	live(t, a, 3)
	key, recipient := hostSnapshotKey(t, a)
	checkedEscrow(t, a, a.door.kp, recipient)
	dir := a.backupsDir(a.configSnapshot())
	captured := a.ledger.LastSeq()

	a.continuity.runMaintenance(t.Context())
	plain, sealed := snapshotsIn(t, dir)
	if len(plain) != 0 || len(sealed) != 1 {
		t.Fatalf("want one encrypted snapshot and nothing in the clear: plain %v sealed %v", plain, sealed)
	}
	if snapshotSeq(t, sealed[0]) != captured {
		t.Fatalf("named for record %d, captured at %d", snapshotSeq(t, sealed[0]), captured)
	}
	if operatorWasTold(t, a, "NOT encrypted") {
		t.Fatal("an encrypted snapshot raised the unencrypted alert")
	}
	raw, _ := os.ReadFile(filepath.Join(dir, sealed[0]))
	if strings.Contains(string(raw), "a turn the record never holds") {
		t.Fatal("A CONVERSATION IS IN THE ENCRYPTED SNAPSHOT IN THE CLEAR")
	}
	out := filepath.Join(t.TempDir(), "opened")
	names, err := escrow.OpenSnapshot(filepath.Join(dir, sealed[0]), key, out)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"ledger.jsonl", SnapshotDB, snapshotReceiptName, SnapshotSums, escrow.SumsSigName} {
		if !strings.Contains(","+strings.Join(names, ",")+",", ","+want+",") {
			t.Fatalf("the encrypted snapshot lacks %s: %v", want, names)
		}
	}
	everyFileNamed(t, out, names)
	if signed, err := escrow.VerifySumsSig(out, a.door.kp.PublicKeyBytes()); err != nil || signed.LastSeq != captured {
		t.Fatalf("the encrypted snapshot's list is not signed by the identity for record %d: %+v %v", captured, signed, err)
	}
	head, held, err := store.InspectCopy(t.Context(), filepath.Join(out, SnapshotDB), filepath.Join(t.TempDir(), "integrity"))
	if err != nil || head.Seq != captured || held.Ephemeral["conversations"] != 3 {
		t.Fatalf("the database inside is not the captured one: head %d, %+v, %v", head.Seq, held, err)
	}
	// And the receipt gate is asked every pass, not once.
	os.Remove(a.continuity.escrowReceiptPath(a.configSnapshot()))
	nextSecond()
	a.continuity.runMaintenance(t.Context())
	if plain, sealed := snapshotsIn(t, dir); len(plain) != 0 || len(sealed) != 1 {
		t.Fatalf("with the receipt gone the last sealed copy must stand alone: plain %v sealed %v", plain, sealed)
	}
}

// THE CIPHERTEXT IS VERIFIED BEFORE IT IS PUBLISHED. The proofs ran on the
// plaintext; what is kept is the ciphertext. One flipped bit between the
// two — a bad disk, a bad day — and the pass publishes nothing, says so,
// and leaves the older snapshot standing.
func TestACiphertextThatIsNotTheProvedSetIsNeverPublished(t *testing.T) {
	a, _, _ := maintApp(t)
	_, recipient := hostSnapshotKey(t, a)
	checkedEscrow(t, a, a.door.kp, recipient)
	dir := a.backupsDir(a.configSnapshot())
	a.continuity.runMaintenance(t.Context())
	_, before := snapshotsIn(t, dir)
	if len(before) != 1 {
		t.Fatalf("fixture: %v", before)
	}

	t.Cleanup(func() { a.continuity.SnapshotStep = nil })
	a.continuity.SnapshotStep = func(step string) {
		path, ok := strings.CutPrefix(step, "encrypted:")
		if !ok {
			return
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Errorf("hook: %v", err)
			return
		}
		raw[len(raw)/2] ^= 0x01
		os.WriteFile(path, raw, 0o600)
	}
	nextSecond()
	a.continuity.runMaintenance(t.Context())
	a.continuity.SnapshotStep = nil

	plain, after := snapshotsIn(t, dir)
	if len(plain) != 0 || len(after) != 1 || after[0] != before[0] {
		t.Fatalf("A CIPHERTEXT THAT DOES NOT VERIFY WAS PUBLISHED, or the good snapshot is gone: plain %v sealed %v", plain, after)
	}
	if !operatorWasTold(t, a, "does not verify") {
		t.Fatal("the operator was not told")
	}
	if !operatorWasTold(t, a, "[maintenance] backup:") {
		t.Fatal("ciphertext failure did not produce the genuine backup-failure notice")
	}
	if st, ok, err := a.store.ContinuityStatus(); err != nil || !ok || st.Outcome != store.ContinuityFailed {
		t.Fatalf("ciphertext failure was not recorded as failed: %+v, %v, %v", st, ok, err)
	}
}

// ONE ORDERED SET. A plaintext directory and an encrypted file stand side
// by side while the old ones age out; pruning orders them by record and
// then by stamp, whichever kind each is, and keeps the newest.
func TestPruningTreatsPlaintextAndEncryptedSnapshotsAsOneSet(t *testing.T) {
	dir := t.TempDir()
	mkPlain := func(name string) {
		os.MkdirAll(filepath.Join(dir, name), 0o700)
		os.WriteFile(filepath.Join(dir, name, SnapshotSums), []byte("x  y\n"), 0o600)
	}
	mkPlain("ledger-20260917T040000Z-seq7")
	mkPlain("ledger-20260918T040000Z-seq7")
	os.WriteFile(filepath.Join(dir, "ledger-20260919T040000Z-seq7"+escrow.SnapshotSuffix), []byte("c"), 0o600)
	os.WriteFile(filepath.Join(dir, "ledger-20260916T040000Z-seq7"+escrow.SnapshotSuffix), []byte("c"), 0o600)
	os.MkdirAll(filepath.Join(dir, "ledger-20260920T040000Z-seq7"), 0o700) // a directory with no checksum list: debris

	if removed := pruneBackups(dir, 2); removed != 2 {
		t.Fatalf("pruned %d, want 2", removed)
	}
	var left []string
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		left = append(left, e.Name())
	}
	want := "ledger-20260918T040000Z-seq7,ledger-20260919T040000Z-seq7" + escrow.SnapshotSuffix
	if strings.Join(left, ",") != want {
		t.Fatalf("kept %v, want the two newest by stamp whatever their kind: %s", left, want)
	}
}

// THE KEY IS MADE ONCE, at a normal boot, owner-only; an existing key is
// never touched; and SAFE makes no files.
func TestTheSnapshotKeyIsMadeOnceAndNeverInSafe(t *testing.T) {
	a, _, _ := maintApp(t)
	cfg := a.configSnapshot()
	path := a.continuity.snapshotKeyPath(cfg)
	if filepath.Dir(path) != filepath.Dir(cfg.Identity.KeyPath) {
		t.Fatalf("the snapshot key is not beside the identity key: %s", path)
	}
	a.continuity.EnsureSnapshotKey(cfg)
	first, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := fileperm.IsRestrictedToOwner(path); err != nil || !ok {
		t.Fatalf("the snapshot key is readable by others: %v", err)
	}
	a.continuity.EnsureSnapshotKey(cfg)
	if again, _ := os.ReadFile(path); string(again) != string(first) {
		t.Fatal("AN EXISTING SNAPSHOT KEY WAS REPLACED: every snapshot encrypted to it is now unreadable")
	}

	safe, _, _ := maintApp(t)
	safe.enterSafe("test: no new files in SAFE")
	safe.continuity.EnsureSnapshotKey(safe.configSnapshot())
	if _, err := os.Stat(safe.continuity.snapshotKeyPath(safe.configSnapshot())); !os.IsNotExist(err) {
		t.Fatal("SAFE made a snapshot key")
	}
}

// Both writers retain the exact last good encrypted snapshot across repeated
// failures. The backup page carries the reason even when there is no new file.
func TestLostRecoveryProofKeepsLastGoodBackupVisible(t *testing.T) {
	a, _, _ := maintApp(t)
	cfg := a.configSnapshot()
	_, rec := hostSnapshotKey(t, a)
	checkedEscrow(t, a, a.door.kp, rec)
	a.continuity.runMaintenance(t.Context())
	dir := a.backupsDir(cfg)
	_, files := snapshotsIn(t, dir)
	if len(files) != 1 {
		t.Fatalf("missing control snapshot: %v", files)
	}
	path := filepath.Join(dir, files[0])
	before, err := fileSHA256(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(a.continuity.escrowReceiptPath(cfg)); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if i == 1 {
			if _, err := a.continuity.takeOnDemand(t.Context(), false, time.Now()); err == nil {
				t.Fatal("manual backup published")
			}
		} else {
			a.continuity.runMaintenance(t.Context())
		}
		view := a.continuity.continuityView()
		if view.LastPass == nil || view.LastPass.Outcome != store.ContinuityFailed || !strings.Contains(view.LastPass.Detail, "no checked recovery copy") || len(view.Snapshots) != 1 || view.Snapshots[0].Name != files[0] {
			t.Fatalf("backup page: %+v", view)
		}
		after, err := fileSHA256(path)
		if err != nil || after != before {
			t.Fatalf("last good copy changed: %q %v", after, err)
		}
		if got, err := os.ReadDir(dir); err != nil || len(got) != 1 {
			t.Fatalf("unexpected backup entries: %v %v", got, err)
		}
	}
}
