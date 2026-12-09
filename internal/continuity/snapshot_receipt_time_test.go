package continuity

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/escrow"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func putEscrowReceipt(t *testing.T, a *testApp, r escrow.Receipt) {
	t.Helper()
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(a.continuity.escrowReceiptPath(a.configSnapshot()), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAReceiptThatDoesNotVerifyShowsNoCheckedDate(t *testing.T) {
	a, _, _ := maintApp(t)
	r, cfg := a.continuity, a.configSnapshot()
	key, recipient := hostSnapshotKey(t, a)
	defer escrow.Wipe(key)
	signed, err := escrow.SignReceipt(a.door.kp, recipient, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	sig, err := base64.StdEncoding.DecodeString(signed.Sig)
	if err != nil || len(sig) == 0 {
		t.Fatalf("rig: the signature does not decode: %v", err)
	}
	sig[0] ^= 0xff
	forged := signed
	forged.Sig = base64.StdEncoding.EncodeToString(sig)
	putEscrowReceipt(t, a, forged)

	v := r.continuityView()
	if v.EscrowCovers || v.Encrypting || v.EscrowCheckedAt != "" {
		t.Fatalf("A RECEIPT WHOSE SIGNATURE FAILS SHOWS COVERAGE OR A CHECKED DATE: covers %v, encrypting %v, date %q", v.EscrowCovers, v.Encrypting, v.EscrowCheckedAt)
	}
	if v.Unencrypted != store.UnencryptedReceiptUnread || v.EscrowStatus != escrowStateFor(store.UnencryptedReceiptUnread) {
		t.Fatalf("the page does not show the refusal: reason %q, status %q", v.Unencrypted, v.EscrowStatus)
	}
	encryption, line := r.encryptionLinesWith(cfg, false)
	if !strings.HasPrefix(encryption, "new snapshots paused") || line != escrowStateFor(store.UnencryptedReceiptUnread) {
		t.Fatalf("the status does not show the refusal: %q / %q", encryption, line)
	}

	putEscrowReceipt(t, a, signed)
	door := r.w.DoorKey
	r.w.DoorKey = func() *crypto.KeyPair { return nil }
	v = r.continuityView()
	r.w.DoorKey = door
	if v.EscrowCovers || v.EscrowCheckedAt != "" || v.Unencrypted != store.UnencryptedIdentityClosed || v.EscrowStatus != escrowStateFor(store.UnencryptedIdentityClosed) {
		t.Fatalf("A RECEIPT READ WITH THE KEY CLOSED SHOWS A DATE, OR NOT THE REFUSAL: covers %v, date %q, reason %q, status %q", v.EscrowCovers, v.EscrowCheckedAt, v.Unencrypted, v.EscrowStatus)
	}

	other, err := escrow.SignReceipt(a.door.kp, "age1pq1notthisone", time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	putEscrowReceipt(t, a, other)
	v = r.continuityView()
	if v.EscrowCovers || v.EscrowCheckedAt != other.CheckedAt || v.EscrowStatus != "" || v.Unencrypted != store.UnencryptedReceiptMismatch {
		t.Fatalf("a signed receipt for another key does not show its date as a check of another key: covers %v, date %q (signed %q), status %q, reason %q", v.EscrowCovers, v.EscrowCheckedAt, other.CheckedAt, v.EscrowStatus, v.Unencrypted)
	}
}

func TestTheStatusAndThePageShowTheTimeTheirCheckVerified(t *testing.T) {
	a, _, _ := maintApp(t)
	r, cfg := a.continuity, a.configSnapshot()
	key, recipient := hostSnapshotKey(t, a)
	defer escrow.Wipe(key)
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	first, err := escrow.SignReceipt(a.door.kp, recipient, at)
	if err != nil {
		t.Fatal(err)
	}
	later, err := escrow.SignReceipt(a.door.kp, recipient, at.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	reads := 0
	receiptReadSeam = func() {
		reads++
		putEscrowReceipt(t, a, later)
	}
	defer func() { receiptReadSeam = nil }()

	putEscrowReceipt(t, a, first)
	_, line := r.encryptionLinesWith(cfg, false)
	if reads != 1 || !strings.HasSuffix(line, " on "+first.CheckedAt) {
		t.Errorf("THE STATUS DOES NOT SHOW THE TIME ITS CHECK VERIFIED, FROM ONE READ: %d reads, %q (verified %s, replaced by %s)", reads, line, first.CheckedAt, later.CheckedAt)
	}

	putEscrowReceipt(t, a, first)
	reads = 0
	v := r.continuityView()
	if reads != 1 || !v.EscrowCovers || v.EscrowCheckedAt != first.CheckedAt {
		t.Errorf("THE PAGE DOES NOT SHOW THE TIME ITS CHECK VERIFIED, FROM ONE READ: %d reads, covers %v, %q (verified %s, replaced by %s)", reads, v.EscrowCovers, v.EscrowCheckedAt, first.CheckedAt, later.CheckedAt)
	}
}
