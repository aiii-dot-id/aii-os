package continuity

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/escrow"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func TestOneMissingKeyViewReadsTheReceiptOnce(t *testing.T) {
	for name, spoil := range map[string]func(t *testing.T, r *Runtime, cfg Settings){
		"a valid receipt": func(*testing.T, *Runtime, Settings) {},
		"a receipt that does not parse": func(t *testing.T, r *Runtime, cfg Settings) {
			if err := os.WriteFile(r.escrowReceiptPath(cfg), []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			a, _, _, keyA, _ := keyHome(t)
			defer escrow.Wipe(keyA)
			r, cfg := a.continuity, a.configSnapshot()
			spoil(t, r, cfg)
			reads := 0
			receiptOpenSeam = func() { reads++ }
			defer func() { receiptOpenSeam = nil }()
			v := r.continuityView()
			if reads != 1 {
				t.Errorf("ONE MISSING-KEY VIEW OPENED THE RECEIPT %d TIMES", reads)
			}
			if v.Unencrypted != store.UnencryptedOriginalKeyMissing || !v.NewKeyOpen || v.EscrowStatus != escrowStateFor(v.Unencrypted) {
				t.Errorf("the view's fields do not come from one observation: %q, open %v, status %q", v.Unencrypted, v.NewKeyOpen, v.EscrowStatus)
			}
		})
	}
}

func failReceiptWrite(t *testing.T) {
	t.Helper()
	writeEscrowReceipt = func(*crypto.KeyPair, string, string, time.Time) (escrow.Receipt, bool, error) {
		return escrow.Receipt{}, false, errors.New("no room for the receipt")
	}
	t.Cleanup(func() { writeEscrowReceipt = escrow.WriteReceipt })
}

func TestAnUnrecordedPlainCheckSaysWhetherSnapshotsGoOn(t *testing.T) {
	t.Run("the last receipt names the key", func(t *testing.T) {
		a, _, _ := maintApp(t)
		r := a.continuity
		key, _ := hostSnapshotKey(t, a)
		escrow.Wipe(key)
		file := escrowFileOf(t, r)
		if _, err := r.escrowCheckHere(file, []byte(pagePass)); err != nil {
			t.Fatalf("rig: %v", err)
		}
		failReceiptWrite(t)
		v, err := r.escrowCheckHere(file, []byte(pagePass))
		if err == nil || !strings.Contains(err.Error(), "snapshots go on") || strings.Contains(err.Error(), "must wait") || !v.Encrypting {
			t.Fatalf("a failed record beside a receipt that names the key: %v, encrypting %v", err, v.Encrypting)
		}
	})
	t.Run("no receipt", func(t *testing.T) {
		a, _, _ := maintApp(t)
		r := a.continuity
		key, _ := hostSnapshotKey(t, a)
		escrow.Wipe(key)
		file := escrowFileOf(t, r)
		failReceiptWrite(t)
		v, err := r.escrowCheckHere(file, []byte(pagePass))
		if err == nil || !strings.Contains(err.Error(), "must wait") || strings.Contains(err.Error(), "go on") || v.Encrypting {
			t.Fatalf("a failed record with no receipt: %v, encrypting %v", err, v.Encrypting)
		}
	})
	t.Run("a put-back with no receipt", func(t *testing.T) {
		a, fileA, _, keyA, _ := keyHome(t)
		defer escrow.Wipe(keyA)
		r, cfg := a.continuity, a.configSnapshot()
		if err := os.Remove(r.escrowReceiptPath(cfg)); err != nil {
			t.Fatal(err)
		}
		failReceiptWrite(t)
		v, err := r.escrowPutBackHere(fileA, []byte(pagePass))
		if err == nil || !strings.Contains(err.Error(), "is put back") || !strings.Contains(err.Error(), "must wait") || v.Encrypting {
			t.Fatalf("a put-back whose record failed with no receipt: %v, encrypting %v", err, v.Encrypting)
		}
		keyIs(t, r.snapshotKeyPath(cfg), keyA)
	})
	t.Run("a put-back the last receipt names", func(t *testing.T) {
		a, fileA, _, keyA, _ := keyHome(t)
		defer escrow.Wipe(keyA)
		r := a.continuity
		failReceiptWrite(t)
		v, err := r.escrowPutBackHere(fileA, []byte(pagePass))
		if err == nil || !strings.Contains(err.Error(), "snapshots go on") || !v.Encrypting {
			t.Fatalf("a put-back whose record failed beside a receipt that names it: %v, encrypting %v", err, v.Encrypting)
		}
	})
}

func TestTheMissingKeyReplyNamesOnlyAStepThePageOffers(t *testing.T) {
	const putBack, newKey = `"Check it and put the key back"`, `"Start a new snapshot key"`
	t.Run("the put-back offered", func(t *testing.T) {
		a, fileA, _, keyA, _ := keyHome(t)
		defer escrow.Wipe(keyA)
		v, err := a.continuity.escrowCheckHere(fileA, []byte(pagePass))
		if err == nil || !strings.Contains(err.Error(), putBack) || !v.NewKeyOpen || v.Unencrypted != store.UnencryptedOriginalKeyMissing {
			t.Fatalf("an eligible view: %v, open %v, %q", err, v.NewKeyOpen, v.Unencrypted)
		}
	})
	t.Run("only the new key offered", func(t *testing.T) {
		a, _, _ := maintApp(t)
		r, cfg := a.continuity, a.configSnapshot()
		key, _ := hostSnapshotKey(t, a)
		escrow.Wipe(key)
		file := escrowFileOf(t, r)
		if err := os.WriteFile(r.escrowReceiptPath(cfg), []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(r.snapshotKeyPath(cfg)); err != nil {
			t.Fatal(err)
		}
		for act, check := range map[string]func([]byte, []byte) (dashboard.ContinuityView, error){
			"the plain check": r.escrowCheckHere, "the put-back": r.escrowPutBackHere,
		} {
			v, err := check(file, []byte(pagePass))
			if err == nil || strings.Contains(err.Error(), putBack) || !strings.Contains(err.Error(), newKey) || !v.NewKeyOpen || v.Unencrypted != store.UnencryptedKeyHistoryUnknown {
				t.Errorf("%s, where only the new key is offered: %v, open %v, %q", act, err, v.NewKeyOpen, v.Unencrypted)
			}
		}
		noKeyAt(t, r.snapshotKeyPath(cfg), "a check where only the new key is offered")
	})
	t.Run("neither offered", func(t *testing.T) {
		a, _, _ := maintApp(t)
		r, cfg := a.continuity, a.configSnapshot()
		key, _ := hostSnapshotKey(t, a)
		escrow.Wipe(key)
		file := escrowFileOf(t, r)
		if err := os.Remove(r.snapshotKeyPath(cfg)); err != nil {
			t.Fatal(err)
		}
		dir := r.BackupsDir(cfg)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(dir, "ledger-20261120T010000Z-seq3.tar.age"), 0o700); err != nil {
			t.Fatal(err)
		}
		v, err := r.escrowPutBackHere(file, []byte(pagePass))
		if err == nil || strings.Contains(err.Error(), putBack) || strings.Contains(err.Error(), newKey) || !strings.Contains(err.Error(), "is not a file") || v.NewKeyOpen {
			t.Fatalf("where no key act is offered: %v, open %v", err, v.NewKeyOpen)
		}
	})
}

func TestAnEntryThatCouldNotBeCheckedIsNotCalledNotAFile(t *testing.T) {
	const name = "ledger-20261120T010000Z-seq3.tar.age"
	lookup := errors.New("the lookup failed: sentinel-eio-7f3")
	for _, tc := range []struct {
		kind, want, not string
		cause           error
		place           func(t *testing.T, dir string)
	}{
		{"a link", "An entry where a snapshot belongs, " + name + ", is not a file", "could not be checked", errSlotNotRegular, func(t *testing.T, dir string) {
			target := filepath.Join(t.TempDir(), "unrelated")
			if err := os.WriteFile(target, []byte("an ordinary unrelated file"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
				t.Fatal(err)
			}
		}},
		{"a failed lookup", "An entry where a snapshot belongs, " + name + ", could not be checked", "is not a file", errSlotUnchecked, func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, name), []byte("sealed"), 0o600); err != nil {
				t.Fatal(err)
			}
			slotInfo = func(os.DirEntry) (os.FileInfo, error) { return nil, lookup }
			t.Cleanup(func() { slotInfo = func(e os.DirEntry) (os.FileInfo, error) { return e.Info() } })
		}},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			a, _, _ := maintApp(t)
			r, cfg := a.continuity, a.configSnapshot()
			key, _ := hostSnapshotKey(t, a)
			escrow.Wipe(key)
			if err := os.Remove(r.snapshotKeyPath(cfg)); err != nil {
				t.Fatal(err)
			}
			dir := r.BackupsDir(cfg)
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			tc.place(t, dir)
			h := r.keyHistoryOf(cfg)
			if h.cause != tc.cause || h.entry != name || h.newKeyOpen {
				t.Fatalf("the history: cause %v, entry %q, open %v", h.cause, h.entry, h.newKeyOpen)
			}
			if tc.cause == errSlotUnchecked {
				if _, err := encryptedSnapshotPresent(dir); !errors.Is(err, lookup) || !strings.Contains(h.why, "sentinel-eio-7f3") {
					t.Errorf("the lookup's failure is not kept: %v; %q", err, h.why)
				}
			}
			v := r.continuityView()
			if !strings.Contains(v.UnencryptedText, tc.want) || strings.Contains(v.UnencryptedText, tc.not) || v.NewKeyOpen {
				t.Errorf("the page's words: %q, open %v", v.UnencryptedText, v.NewKeyOpen)
			}
			if _, err := r.startNewSnapshotKey(); err == nil {
				t.Error("a key was started past an entry that is not known to be a snapshot")
			}
			noKeyAt(t, r.snapshotKeyPath(cfg), "a start past an unknown entry")
		})
	}
}

func TestEveryEscrowFileIsOfferedUnderItsOwnName(t *testing.T) {
	a, _, _ := maintApp(t)
	r, cfg := a.continuity, a.configSnapshot()
	keyA, _ := hostSnapshotKey(t, a)
	escrow.Wipe(keyA)
	prefix := "escrow-" + a.door.kp.Fingerprint()[:12] + "-"
	names := map[string]string{}
	export := func(what string) {
		t.Helper()
		file, name, err := r.escrowCreateHere([]byte(pagePass))
		if err != nil || len(file) == 0 {
			t.Fatalf("%s: %v", what, err)
		}
		if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ".age") || strings.ContainsAny(name, "/\\") {
			t.Fatalf("%s is offered as %q", what, name)
		}
		if sum := sha256.Sum256(file); !strings.HasSuffix(name, "-"+hex.EncodeToString(sum[:6])+".age") {
			t.Fatalf("%s IS NOT NAMED BY ITS OWN SEALED FILE: %q", strings.ToUpper(what), name)
		}
		if earlier, ok := names[name]; ok {
			t.Fatalf("%s IS OFFERED UNDER THE NAME OF %s: %q", strings.ToUpper(what), earlier, name)
		}
		names[name] = what
	}
	export("the first file of key A")
	export("a second file of key A")
	keyB, err := escrow.NewSnapshotKey()
	if err != nil {
		t.Fatal(err)
	}
	defer escrow.Wipe(keyB)
	if err := os.WriteFile(r.snapshotKeyPath(cfg), keyB, 0o600); err != nil {
		t.Fatal(err)
	}
	export("a file of key B")
}

func TestTheEscrowNameIsTheIdentityTheDayAndTheFile(t *testing.T) {
	fp := strings.Repeat("ab", 32)
	day := time.Date(2026, 12, 2, 23, 59, 0, 0, time.UTC)
	one, two := escrowFileName(fp, []byte("sealed one"), day), escrowFileName(fp, []byte("sealed two"), day)
	if one == two {
		t.Fatalf("two sealed files on one day share a name: %q", one)
	}
	sum := sha256.Sum256([]byte("sealed one"))
	if want := "escrow-" + fp[:12] + "-20261202-" + hex.EncodeToString(sum[:6]) + ".age"; one != want {
		t.Errorf("the name is %q, want %q", one, want)
	}
}
