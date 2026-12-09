package continuity

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/escrow"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func TestBootDistinguishesAnAbsentFirstSnapshotKeyFromALostOne(t *testing.T) {
	for _, tc := range []struct {
		name, reason, words string
	}{
		{"empty home", "no_snapshot_key", ""},
		{"plaintext only", "no_snapshot_key", ""},
		{"checked receipt only", "original_snapshot_key_missing", "original snapshot key"},
		{"published ciphertext only", "original_snapshot_key_missing", "original snapshot key"},
		{"verified receipt and unreadable listing", "original_snapshot_key_missing", "original snapshot key"},
		{"ciphertext and malformed receipt", "original_snapshot_key_missing", "original snapshot key"},
		{"malformed receipt only", "snapshot_key_history_unknown", "history"},
		{"foreign receipt only", "snapshot_key_history_unknown", "history"},
		{"unreadable listing only", "snapshot_key_history_unknown", "history"},
		{"linked file in published slot", "snapshot_key_history_unknown", "history"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _, _ := maintApp(t)
			r, cfg := a.continuity, a.configSnapshot()
			path, receipt := r.snapshotKeyPath(cfg), r.escrowReceiptPath(cfg)
			old, recipient := hostSnapshotKey(t, a)
			defer escrow.Wipe(old)
			switch tc.name {
			case "checked receipt only", "verified receipt and unreadable listing", "published ciphertext only", "ciphertext and malformed receipt":
				checkedEscrow(t, a, a.door.kp, recipient)
			case "foreign receipt only":
				other, err := crypto.GenerateKeyPair()
				if err != nil {
					t.Fatal(err)
				}
				checkedEscrow(t, a, other, recipient)
			}
			switch tc.name {
			case "published ciphertext only", "ciphertext and malformed receipt":
				made, err := r.takeOnDemand(t.Context(), false, time.Now())
				if err != nil || !made.Encrypted {
					t.Fatalf("fixture backup: %+v, %v", made, err)
				}
				if tc.name == "published ciphertext only" {
					if err := os.Remove(receipt); err != nil {
						t.Fatal(err)
					}
				}
			case "plaintext only":

				checkedEscrow(t, a, a.door.kp, recipient)
				makeEarlierPlainSnapshot(t, a)
				if err := os.Remove(receipt); err != nil {
					t.Fatal(err)
				}
			case "linked file in published slot":
				dir := r.BackupsDir(cfg)
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
				unrelated := filepath.Join(t.TempDir(), "unrelated")
				if err := os.WriteFile(unrelated, []byte("an ordinary unrelated file"), 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(unrelated, filepath.Join(dir, "ledger-20261120T010000Z-seq3.tar.age")); err != nil {
					t.Fatal(err)
				}
			case "unreadable listing only", "verified receipt and unreadable listing":
				dir := r.BackupsDir(cfg)
				if err := os.Remove(dir); err != nil && !os.IsNotExist(err) {
					t.Fatal(err)
				}
				if err := os.WriteFile(dir, []byte("not a directory"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.name == "malformed receipt only" || tc.name == "ciphertext and malformed receipt" {
				if err := os.WriteFile(receipt, []byte("{"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			_, _, reason, _ := r.snapshotEncryption(cfg)
			if reason != tc.reason {
				t.Errorf("pre-boot reason = %q, want %q", reason, tc.reason)
			}
			log := logsink.CaptureForTest(t)
			r.EnsureSnapshotKey(cfg)
			fresh, err := os.ReadFile(path)
			if tc.words == "" {
				defer escrow.Wipe(fresh)
				if _, parseErr := escrow.SnapshotRecipient(fresh); err != nil || parseErr != nil {
					t.Fatalf("first snapshot key: %v, %v", err, parseErr)
				}
				return
			}
			if !os.IsNotExist(err) {
				t.Errorf("boot replaced original key or could not establish absence: %v", err)
			}
			page := r.continuityView()
			identity, coverage := r.encryptionLinesWith(cfg, false)
			for name, value := range map[string]string{"boot": log.String(), "operator": page.UnencryptedText, "identity": identity, "escrow": coverage} {
				if !strings.Contains(strings.ToLower(value), tc.words) || strings.Contains(value, "next normal") {
					t.Errorf("%s did not describe %s: %s", name, tc.name, value)
				}
				if tc.reason == "original_snapshot_key_missing" && !strings.Contains(strings.ToLower(value), "escrow") {
					t.Errorf("%s omitted escrow recovery: %s", name, value)
				}
			}
			if page.Unencrypted != tc.reason || page.Encrypting || page.EscrowCovers {
				t.Error("page claimed encryption or incorrect reason")
			}
			if tc.name == "checked receipt only" {

				dir := r.BackupsDir(cfg)
				_, _, _, why := r.snapshotEncryption(cfg)
				before := backupEntries(t, dir)
				if made, err := r.takeOnDemand(t.Context(), false, time.Now()); err == nil || made.Name != "" {
					t.Fatalf("a snapshot was made while the original key is missing: %+v, %v", made, err)
				}
				st, ok, err := a.store.ContinuityStatus()
				if err != nil || !ok {
					t.Fatalf("the refusal left no pass on record: %v, %v", ok, err)
				}
				if differs := refusedForTheMissingKey(st, why); differs != "" {
					t.Fatalf("the snapshot was refused, but not for the missing key: %s", differs)
				}

				other := store.ContinuityStatus{Outcome: store.ContinuityFailed, OnDemand: true, Detail: "no new snapshot: the escrow receipt could not be read: permission denied"}
				if refusedForTheMissingKey(other, why) == "" {
					t.Fatal("the refusal check takes another failure for the missing key's")
				}
				if after := backupEntries(t, dir); !slices.Equal(before, after) {
					t.Fatalf("something was published while the original key is missing: %v, then %v", before, after)
				}
				if err := os.WriteFile(path, old, 0600); err != nil {
					t.Fatal(err)
				}
				k, got, reason, _ := r.snapshotEncryption(cfg)
				defer escrow.Wipe(k)
				if got != recipient || reason != "" {
					t.Errorf("restored original: recipient match %v, reason %q", got == recipient, reason)
				}

				made, err := r.takeOnDemand(t.Context(), false, time.Now())
				if err != nil || !made.Encrypted {
					t.Fatalf("with the original key back no snapshot was taken: %+v, %v", made, err)
				}
				if _, err := os.Lstat(filepath.Join(dir, made.Name)); err != nil {
					t.Fatalf("the snapshot taken with the original key back is not published: %v", err)
				}
			}
		})
	}
}

func backupEntries(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatalf("the backups folder could not be read: %v", err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func refusedForTheMissingKey(st store.ContinuityStatus, why string) string {
	switch {
	case st.Outcome != store.ContinuityFailed:
		return fmt.Sprintf("the pass's outcome is %v", st.Outcome)
	case !st.OnDemand:
		return "the pass on record is not the asked-for snapshot"
	case why == "" || !strings.HasPrefix(st.Detail, "no new snapshot") || !strings.Contains(st.Detail, why):
		return fmt.Sprintf("its detail %q is not the missing key's %q", st.Detail, why)
	}
	return ""
}
