//go:build linux || darwin

package continuity

import (
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/escrow"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func TestAReceiptReplacedDuringInspectionNeitherHoldsTheBootNorMakesAKey(t *testing.T) {
	a, _, _ := maintApp(t)
	r, cfg := a.continuity, a.configSnapshot()
	path, receipt := r.snapshotKeyPath(cfg), r.escrowReceiptPath(cfg)
	old, recipient := hostSnapshotKey(t, a)
	defer escrow.Wipe(old)
	checkedEscrow(t, a, a.door.kp, recipient)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	receiptOpenSeam = func() {
		if err := os.Remove(receipt); err != nil {
			t.Error(err)
		}
		if err := syscall.Mkfifo(receipt, 0600); err != nil {
			t.Error(err)
		}
	}
	defer func() { receiptOpenSeam = nil }()
	log := logsink.CaptureForTest(t)
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.EnsureSnapshotKey(cfg)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):

		go func() {
			if w, err := os.OpenFile(receipt, os.O_WRONLY, 0); err == nil {
				w.Close()
			}
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
		t.Fatal("THE BOOT WAITED ON A PIPE PUT WHERE THE RECEIPT WAS")
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("a replacement snapshot key was made: %v", err)
	}
	if !strings.Contains(log.String(), "history could not be established") {
		t.Fatalf("the boot did not say the key history is unknown: %s", log.String())
	}
}

func boundedCall(t *testing.T, receipt, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f()
	}()
	select {
	case <-done:
		return
	case <-time.After(5 * time.Second):
	}
	go func() {
		if w, err := os.OpenFile(receipt, os.O_WRONLY, 0); err == nil {
			w.Close()
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}
	t.Fatalf("%s WAITED ON A PIPE PUT WHERE THE RECEIPT WAS", what)
}

func TestTheBackupsPageAndTheStatusReadTheReceiptOnceThroughTheBound(t *testing.T) {
	a, _, _ := maintApp(t)
	r, cfg := a.continuity, a.configSnapshot()
	receipt := r.escrowReceiptPath(cfg)
	key, recipient := hostSnapshotKey(t, a)
	defer escrow.Wipe(key)
	checkedEscrow(t, a, a.door.kp, recipient)

	var v dashboard.ContinuityView
	boundedCall(t, receipt, "THE BACKUPS PAGE", func() { v = r.continuityView() })
	var escrowLine string
	boundedCall(t, receipt, "THE STATUS", func() { _, escrowLine = r.encryptionLinesWith(cfg, false) })
	if !v.EscrowCovers || v.EscrowCheckedAt == "" || !strings.Contains(escrowLine, " on "+v.EscrowCheckedAt) {
		t.Fatalf("a verified receipt's time is not on the page and the status alike: covers %v, page %q, status %q", v.EscrowCovers, v.EscrowCheckedAt, escrowLine)
	}

	if err := os.Remove(receipt); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(receipt, 0600); err != nil {
		t.Fatal(err)
	}
	v = dashboard.ContinuityView{}
	boundedCall(t, receipt, "THE BACKUPS PAGE", func() { v = r.continuityView() })
	if v.Unencrypted != store.UnencryptedReceiptUnread || v.EscrowCovers || v.EscrowCheckedAt != "" {
		t.Fatalf("the page does not say the receipt is unread, or shows a time: reason %q, covers %v, time %q", v.Unencrypted, v.EscrowCovers, v.EscrowCheckedAt)
	}
	var encryption string
	boundedCall(t, receipt, "THE STATUS", func() { encryption, escrowLine = r.encryptionLinesWith(cfg, false) })
	if !strings.HasPrefix(encryption, "new snapshots paused") || escrowLine != escrowStateFor(store.UnencryptedReceiptUnread) {
		t.Fatalf("the status does not say what the check found: %q / %q", encryption, escrowLine)
	}
}
