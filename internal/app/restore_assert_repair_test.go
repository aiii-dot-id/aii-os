package app

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filippo.io/age"

	"github.com/aiii-dot-id/aii-os/internal/continuity"
	"github.com/aiii-dot-id/aii-os/internal/continuity/continuitytest"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/witness"
)

func manifestDigestOf(t *testing.T, sealed []byte, keyPath string) string {
	t.Helper()
	key, _ := continuitytest.SnapshotKey(t, keyPath)
	ids, err := age.ParseIdentities(bytes.NewReader(key))
	if err != nil {
		t.Fatal(err)
	}
	plain, err := age.Decrypt(bytes.NewReader(sealed), ids...)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(plain)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Name == continuity.SnapshotSums {
			raw, err := io.ReadAll(tr)
			if err != nil {
				t.Fatal(err)
			}
			sum := sha256.Sum256(raw)
			return "sha256:" + hex.EncodeToString(sum[:])
		}
	}
	t.Fatal("rig: the snapshot holds no checksum list")
	return ""
}

func TestAnEncryptedRestoreOnAnEmptyMachineSaysTheDigestOfWhatItHeld(t *testing.T) {
	for _, stop := range []string{"", "journalled", "moved", "settled"} {
		name := stop
		if name == "" {
			name = "whole"
		}
		t.Run(name, func(t *testing.T) {
			left := oldMachine(t)
			a, dir := blankMachine(t)
			if _, err := a.continuity.NewMachineKeys(left.escrowFile, []byte(newMachinePass)); err != nil {
				stopApp(t, a)
				t.Fatal(err)
			}
			if err := a.continuity.NewMachineUpload(left.snapshotName, "", bytes.NewReader(left.snapshotBytes)); err != nil {
				stopApp(t, a)
				t.Fatal(err)
			}
			want := manifestDigestOf(t, left.snapshotBytes, filepath.Join(dir, "identity.sec"))
			settle := filepath.Join(dir, continuity.RestoreSettleName)
			if stop == "" {
				done, err := a.continuity.NewMachineRestore(t.Context(), left.snapshotName, nil)
				stopApp(t, a)
				if err != nil || done.RestoredTo != left.through {
					t.Fatalf("the restore: %+v %v", done, err)
				}
			} else {
				fired := false
				a.continuity.RestoreStep = func(s string) {
					if s == stop {
						fired = true
						panic(errRestoreKilled)
					}
				}
				func() {
					defer func() {
						if v := recover(); v != nil && v != errRestoreKilled {
							panic(v)
						}
					}()
					_, _ = a.continuity.NewMachineRestore(t.Context(), left.snapshotName, nil)
				}()
				stopApp(t, a)
				if !fired {
					t.Fatalf("rig: the restore never came to %q", stop)
				}
				if stop == "settled" {
					if _, err := os.Stat(settle); err != nil {
						t.Fatalf("rig: the settlement is not kept after the start that settled it stopped: %v", err)
					}
					if said := restoreSaid(t, filepath.Join(dir, "ledger.jsonl")); len(said) != 0 {
						t.Fatalf("rig: the stopped start said the restore: %v", said)
					}
				}
			}
			for i := 0; i < 2; i++ {
				c := New(a.cfg)
				if err := startLiveUnseededForTest(c); err != nil {
					t.Fatalf("start %d: %v", i, err)
				}
				reason, safe := c.SafeMode()
				stopApp(t, c)
				if safe {
					t.Fatalf("start %d is SAFE: %s", i, reason)
				}
			}
			said := restoreSaid(t, filepath.Join(dir, "ledger.jsonl"))
			if len(said) != 1 {
				t.Fatalf("across the starts the record says %d restores, want 1: %v", len(said), said)
			}
			s := said[0]
			if s["restore_id"] == nil || s["restore_id"] == "" || s["source_digest"] != want || s["restored_to"] != float64(left.through) || s["set_aside"] != nil {
				t.Fatalf("the assertion: %v, want the digest %s and the entry %d, nothing set aside", s, want, left.through)
			}
			if _, err := os.Stat(settle); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("the settlement outlived the assertion: %v", err)
			}
		})
	}
}

func stripRestoreFields(t *testing.T, path string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"restore_id", "source_digest", "set_aside", "record"} {
		delete(m, k)
	}
	raw, _ = json.MarshalIndent(m, "", "  ")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestARestoreFoundWhereTheListDoesNotReadIsSaidOnceItReads(t *testing.T) {
	for _, broken := range []string{"record", "root"} {
		t.Run(broken, func(t *testing.T) {
			r, _, _ := restoreAsked(t)
			killAt(t, r, "settled")
			settle := filepath.Join(r.dir, continuity.RestoreSettleName)
			records, _ := filepath.Glob(filepath.Join(r.dir, "set-aside", "*", continuity.RestoreRecordName))
			if len(records) != 1 {
				t.Fatalf("rig: %d sets kept aside, want 1", len(records))
			}
			setDir := filepath.Dir(records[0])
			stripRestoreFields(t, settle)
			stripRestoreFields(t, records[0])
			var undo func()
			switch broken {
			case "record":
				kept := records[0] + ".kept"
				if err := os.Rename(records[0], kept); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(records[0], 0o700); err != nil {
					t.Fatal(err)
				}
				undo = func() {
					if err := os.Remove(records[0]); err != nil {
						t.Fatal(err)
					}
					if err := os.Rename(kept, records[0]); err != nil {
						t.Fatal(err)
					}
				}
			case "root":
				root := filepath.Dir(setDir)
				if err := os.Rename(root, root+".kept"); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(root, nil, 0o600); err != nil {
					t.Fatal(err)
				}
				undo = func() {
					if err := os.Remove(root); err != nil {
						t.Fatal(err)
					}
					if err := os.Rename(root+".kept", root); err != nil {
						t.Fatal(err)
					}
				}
			}
			a := r.boot(t)
			stopApp(t, a)
			if said := restoreSaid(t, r.ledgerPath); len(said) != 0 {
				t.Fatalf("A START WHOSE LIST DID NOT READ WHOLE SAID THE RESTORE: %v", said)
			}
			if _, err := os.Stat(settle); err != nil {
				t.Fatalf("the settlement went with the list unread: %v", err)
			}
			undo()
			for i := 0; i < 2; i++ {
				a := r.boot(t)
				stopApp(t, a)
			}
			said := restoreSaid(t, r.ledgerPath)
			if len(said) != 1 || said[0]["said"] != "later" || said[0]["set_aside"] != filepath.Base(setDir) {
				t.Fatalf("once the list reads, the record says %v, want one, later, bound to %s", said, filepath.Base(setDir))
			}
			if _, err := os.Stat(settle); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("the settlement outlived the assertion: %v", err)
			}
		})
	}
}

func TestAReceiptPendingAtTheRestoredEntryIsSettledBeforeTheRestoreIsSaid(t *testing.T) {
	f := newPrivateSealedFixture(t)
	a := New(f.cfg)
	if err := startLiveForTest(a); err != nil {
		t.Fatal(err)
	}
	appendFixtureEvent(t, a, f.keyPath, "exp_before_the_receipt")
	unminted := witness.NewAnchorer(witness.New(f.witness.URL(), ""), a.ledger, witness.AsIdentityKey(a.keyPair),
		a.store, a.store, refusingMinter{}, 1, f.cfg.Witness.PlatformPubkeyPath)
	if err := unminted.CheckAndAnchor(); err == nil {
		stopApp(t, a)
		t.Fatal("rig: the mint landed")
	}
	attested := a.ledger.LastSeq()
	fixtureRecovery(t, a)
	snap, err := askedSnapshot(t, a)
	if err != nil || snap.Record != attested {
		stopApp(t, a)
		t.Fatalf("rig: the snapshot %+v (%v) does not end at the attested entry %d", snap, err, attested)
	}
	appendFixtureEvent(t, a, f.keyPath, "exp_after_the_snapshot_1")
	appendFixtureEvent(t, a, f.keyPath, "exp_after_the_snapshot_2")
	if err := askRestore(t, a, continuity.SourceSnapshot, snap.Name); err != nil {
		stopApp(t, a)
		t.Fatal(err)
	}
	stopApp(t, a)
	if _, err := os.Stat(witness.PendingReceiptPath(f.dir)); err != nil {
		t.Fatalf("rig: no receipt pending beside the ledger: %v", err)
	}

	b := New(f.cfg)
	if err := startLiveForTest(b); err != nil {
		t.Fatal(err)
	}
	reason, safe := b.SafeMode()
	ordinal, _, rerr := b.store.LastWitnessReceipt()
	stopApp(t, b)
	if safe {
		t.Fatalf("the start that restored is SAFE: %s", reason)
	}
	if rerr != nil || ordinal != int64(attested) {
		t.Fatalf("the record's last receipt attests %d (%v), want %d", ordinal, rerr, attested)
	}
	types := map[uint64]ledger.EventType{}
	var saidAt uint64
	if err := ledger.Stream(f.ledgerPath, func(evt *ledger.Event) error {
		types[evt.Seq] = evt.Type
		if evt.Type == ledger.EventExperienceCreate && strings.Contains(string(evt.Payload), `"restore":`) {
			saidAt = evt.Seq
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if types[attested+1] != ledger.EventSystemWitnessed || saidAt != attested+2 {
		t.Fatalf("THE RESTORE WAS NOT SAID AFTER THE RECEIPT PENDING AT ITS ENTRY: record %d is %s, the restore is said at %d (want the receipt at %d, the restore at %d)",
			attested+1, types[attested+1], saidAt, attested+1, attested+2)
	}
}

func TestANewMachineRestoreSaysWhenWhereItsRecordEndsCannotBeRead(t *testing.T) {
	left := oldMachine(t)
	for name, spoil := range map[string]func(t *testing.T, path string){
		"cut short": func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
				t.Error(err)
			}
		},
		"no entry": func(t *testing.T, path string) {
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Error(err)
				return
			}
			var m map[string]any
			if err := json.Unmarshal(raw, &m); err != nil {
				t.Error(err)
				return
			}
			delete(m, "record")
			delete(m, "restore_id")
			raw, _ = json.Marshal(m)
			if err := os.WriteFile(path, raw, 0o600); err != nil {
				t.Error(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			a, dir := blankMachine(t)
			defer stopApp(t, a)
			if _, err := a.continuity.NewMachineKeys(left.escrowFile, []byte(newMachinePass)); err != nil {
				t.Fatal(err)
			}
			if err := a.continuity.NewMachineUpload(left.snapshotName, "", bytes.NewReader(left.snapshotBytes)); err != nil {
				t.Fatal(err)
			}
			fired := false
			a.continuity.RestoreStep = func(s string) {
				if s == "cleanup" {
					fired = true
					spoil(t, filepath.Join(dir, continuity.RestoreSettleName))
				}
			}
			done, err := a.continuity.NewMachineRestore(t.Context(), left.snapshotName, nil)
			if !fired {
				t.Fatal("rig: the restore never came to its cleanup")
			}
			if err == nil || !strings.Contains(err.Error(), "where its record now ends could not be read") {
				t.Fatalf("a settlement that %s: %+v, %v", name, done, err)
			}
		})
	}
}
