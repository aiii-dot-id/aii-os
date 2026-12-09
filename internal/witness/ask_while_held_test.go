package witness

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/ledger"
)

func TestAskedAgainWhileHeldARefusalIsNotCleared(t *testing.T) {
	fw := newFakeWitness(t)
	var bookmarks atomic.Int64
	srv := conflictServer(t, fw, conflictMsgRollbackFork, &bookmarks)
	lg, kp := testLedger(t, 3)
	dir := filepath.Dir(lg.Path())
	if err := keepConflict(dir, KeptConflict{WitnessURL: srv.URL, Answer: "earlier", Record: 3, KeptAt: "2026-10-20T12:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	held := NewAnchorer(New(srv.URL, ""), lg, AsIdentityKey(kp), &memEnvelopeStore{}, &memReceiptStore{}, nil, 100, "")
	cleared, err := held.AskWhileHeld(context.Background())
	if cleared || err == nil || bookmarks.Load() != 1 {
		t.Fatalf("a refusal asked again cleared the hold, or the witness was not asked under no cadence (cleared %v, %d bookmarks): %v", cleared, bookmarks.Load(), err)
	}
	kept, kerr := ReadKeptConflict(dir)
	if kerr != nil || kept == nil || !strings.Contains(kept.Answer, conflictMsgRollbackFork) || kept.Answer == "earlier" {
		t.Fatalf("the answer was not kept again: %+v (%v)", kept, kerr)
	}
	if lg.LastSeq() != 3 {
		t.Fatalf("a held ask appended to the record: it ends at %d", lg.LastSeq())
	}
	if p, perr := readPendingReceipt(dir); perr != nil || p != nil {
		t.Fatalf("a refusal left a receipt beside the ledger: %+v (%v)", p, perr)
	}
	// Asked again, again: the latch of one ask does not refuse the next.
	if cleared, _ := held.AskWhileHeld(context.Background()); cleared || bookmarks.Load() != 2 {
		t.Fatalf("the second ask was not made (%d bookmarks)", bookmarks.Load())
	}
}

// A RECEIPT PENDING BESIDE THE LEDGER IS SETTLED BY A RUNNING IDENTITY ONLY:
// the witness's next receipt would chain from it, so a held start does not
// ask over it.
func TestAskedAgainWhileHeldNotOverAPendingReceipt(t *testing.T) {
	fw := newFakeWitness(t)
	var bookmarks atomic.Int64
	srv := conflictServer(t, fw, conflictMsgRollbackFork, &bookmarks)
	lg, kp := testLedger(t, 3)
	dir := filepath.Dir(lg.Path())
	if err := writePendingReceipt(dir, WitnessReceipt{IdentityID: "id", LedgerOrdinal: 2, LedgerHash: "sha256:" + strings.Repeat("a", 64)}, time.Now()); err != nil {
		t.Fatal(err)
	}
	held := NewAnchorer(New(srv.URL, ""), lg, AsIdentityKey(kp), &memEnvelopeStore{}, &memReceiptStore{}, nil, 100, "")
	if cleared, err := held.AskWhileHeld(context.Background()); cleared || err == nil || bookmarks.Load() != 0 {
		t.Fatalf("a held start asked over a pending receipt (cleared %v, %d bookmarks): %v", cleared, bookmarks.Load(), err)
	}
}

// SET ASIDE, NOT DELETED: the kept answer stays beside the record under its
// cleared name, with the time.
func TestAKeptAnswerIsSetAsideWithItsTime(t *testing.T) {
	dir := t.TempDir()
	if err := keepConflict(dir, KeptConflict{WitnessURL: "https://w.example", Answer: "a fork", Record: 3, KeptAt: "2026-10-20T12:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	name, err := SetKeptConflictAside(dir, time.Date(2026, 10, 20, 21, 30, 0, 0, time.UTC))
	if err != nil || name != "witness-conflict.cleared-20261020T213000Z.json" {
		t.Fatalf("set aside as %q: %v", name, err)
	}
	if _, err := os.Lstat(ConflictPath(dir)); !os.IsNotExist(err) {
		t.Fatalf("the kept answer still holds: %v", err)
	}
	if raw, err := os.ReadFile(filepath.Join(dir, name)); err != nil || !strings.Contains(string(raw), "a fork") {
		t.Fatalf("the answer set aside is not the answer: %q (%v)", raw, err)
	}
}

type countingMinter struct {
	inner testMinter
	calls atomic.Int64
}

func (m *countingMinter) MintWitnessed(receipt WitnessReceipt, witnessKeyID string) (*ledger.Event, error) {
	m.calls.Add(1)
	return m.inner.MintWitnessed(receipt, witnessKeyID)
}

func (fw *fakeWitness) bookmarkCount() int {
	fw.mu.Lock()
	defer fw.mu.Unlock()
	return len(fw.asked)
}

func (fw *fakeWitness) askedOrdinals() []int64 {
	fw.mu.Lock()
	defer fw.mu.Unlock()
	out := make([]int64, len(fw.asked))
	copy(out, fw.asked)
	return out
}

func (fw *fakeWitness) onlyReceipt(t *testing.T) WitnessReceipt {
	t.Helper()
	fw.mu.Lock()
	defer fw.mu.Unlock()
	if len(fw.state) != 1 {
		t.Fatalf("fixture: fakeWitness holds %d identity rows, want 1", len(fw.state))
	}
	for _, st := range fw.state {
		return st.receipt
	}
	panic("unreachable")
}

type bookmarkStageGuard struct {
	fw              *fakeWitness
	failAtBookmarks int
	err             error
	failed          atomic.Int64
}

func (g *bookmarkStageGuard) WitnessFiles(fn func() error) error {
	if g.fw.bookmarkCount() == g.failAtBookmarks {
		g.failed.Add(1)
		return g.err
	}
	return fn()
}

// ASKED AGAIN WHILE HELD, A STANDING RECEIPT IS KEPT AND NEVER MINTED:
// AskWhileHeld returns cleared=true both after a standing receipt and after a
// witness-side conflict, so this pin verifies one bookmark, no latched
// conflict, exact readback of the receipt the witness returned, zero mints,
// and an unchanged ledger.
func TestAskedAgainWhileHeldStandingReceiptIsKeptAndNeverMinted(t *testing.T) {
	fw := newFakeWitness(t)
	lg, kp := testLedger(t, 3)
	dir := filepath.Dir(lg.Path())
	minter := &countingMinter{inner: testMinter{lg, kp}}
	held := NewAnchorer(New(fw.server.URL, ""), lg, AsIdentityKey(kp), &memEnvelopeStore{}, &memReceiptStore{}, minter, 100, "")

	cleared, err := held.AskWhileHeld(context.Background())
	if !cleared || err != nil {
		t.Fatalf("AskWhileHeld = (cleared=%v, err=%v), want (true, nil)", cleared, err)
	}
	if held.IntegrityConflict() != nil {
		t.Fatalf("standing receipt latched conflict: %v", held.IntegrityConflict())
	}
	if got := fw.askedOrdinals(); !reflect.DeepEqual(got, []int64{3}) {
		t.Fatalf("witness asked ordinals = %v, want [3]", got)
	}
	wantReceipt := fw.onlyReceipt(t)
	kept, kerr := readPendingReceipt(dir)
	if kerr != nil || kept == nil {
		t.Fatalf("readPendingReceipt = (%+v, %v), want stored pending receipt", kept, kerr)
	}
	if !reflect.DeepEqual(kept.Receipt, wantReceipt) {
		t.Fatalf("kept pending receipt = %+v, want witness receipt %+v", kept.Receipt, wantReceipt)
	}
	if minter.calls.Load() != 0 {
		t.Fatalf("AskWhileHeld minted %d times, want 0", minter.calls.Load())
	}
	if lg.LastSeq() != 3 {
		t.Fatalf("AskWhileHeld appended to ledger: LastSeq=%d, want 3", lg.LastSeq())
	}
	if held.LastAnchoredSeq() != 0 {
		t.Fatalf("AskWhileHeld advanced LastAnchoredSeq=%d, want 0", held.LastAnchoredSeq())
	}
}

// FAILURE TO KEEP THE RECEIPT WHILE HELD RETURNS AN ERROR: distinct from the
// warning-only failure to keep a newly constructed outgoing bookmark before
// sending it.
func TestAskedAgainWhileHeldUnwritablePendingReceiptReturnsError(t *testing.T) {
	fw := newFakeWitness(t)
	lg, kp := testLedger(t, 3)
	dir := filepath.Dir(lg.Path())
	envStore := &memEnvelopeStore{}
	if _, _, err := EnsureIdentityEnvelopeUnder(Unguarded{}, AsIdentityKey(kp), envStore, dir); err != nil {
		t.Fatalf("pre-persist envelope: %v", err)
	}
	minter := &countingMinter{inner: testMinter{lg, kp}}
	held := NewAnchorer(New(fw.server.URL, ""), lg, AsIdentityKey(kp), envStore, &memReceiptStore{}, minter, 100, "")
	errKeepFailed := errors.New("simulated pending receipt write failure")
	guard := &bookmarkStageGuard{fw: fw, failAtBookmarks: 1, err: errKeepFailed}
	held.SetFileGuard(guard)

	cleared, err := held.AskWhileHeld(context.Background())
	if cleared || !errors.Is(err, errKeepFailed) || !strings.Contains(err.Error(), "could not be kept beside the ledger") {
		t.Fatalf("AskWhileHeld = (cleared=%v, err=%v), want (false, wrapping errKeepFailed)", cleared, err)
	}
	if fw.bookmarkCount() != 1 {
		t.Fatalf("bookmarks sent = %d, want 1", fw.bookmarkCount())
	}
	if guard.failed.Load() != 1 {
		t.Fatalf("guard fail count = %d, want 1", guard.failed.Load())
	}
	if minter.calls.Load() != 0 || lg.LastSeq() != 3 || held.LastAnchoredSeq() != 0 {
		t.Fatalf("unexpected state after keepReceipt error: mints=%d lastSeq=%d anchored=%d", minter.calls.Load(), lg.LastSeq(), held.LastAnchoredSeq())
	}
	if kept, kerr := readPendingReceipt(dir); kerr != nil || kept != nil {
		t.Fatalf("readPendingReceipt after write failure = (%+v, %v), want (nil, nil)", kept, kerr)
	}
	wantReceipt := fw.onlyReceipt(t)
	req, rerr := readPendingRequest(dir)
	if rerr != nil || req == nil {
		t.Fatalf("readPendingRequest after receipt write failure = (%+v, %v), want kept outgoing bookmark", req, rerr)
	}
	if req.IdentityID != wantReceipt.IdentityID || req.LedgerOrdinal != wantReceipt.LedgerOrdinal || req.LedgerHash != wantReceipt.LedgerHash {
		t.Fatalf("kept pending request summary = (%s, %d, %s), want witnessed (%s, %d, %s)",
			req.IdentityID, req.LedgerOrdinal, req.LedgerHash,
			wantReceipt.IdentityID, wantReceipt.LedgerOrdinal, wantReceipt.LedgerHash)
	}
	if req.Request.IdentityID != wantReceipt.IdentityID || req.Request.LedgerOrdinal != wantReceipt.LedgerOrdinal || req.Request.LedgerHash != wantReceipt.LedgerHash || req.Request.IdentitySignature.SigB64 == "" {
		t.Fatalf("kept pending request payload = %+v, want signed request matching witnessed (%s, %d, %s)",
			req.Request, wantReceipt.IdentityID, wantReceipt.LedgerOrdinal, wantReceipt.LedgerHash)
	}
}

// FAILURE TO KEEP AN OUTGOING BOOKMARK IS A WARNING ONLY: the pass still sends
// the bookmark, and while held still keeps the returned standing receipt.
func TestAskedAgainWhileHeldUnwritablePendingRequestStillSendsBookmark(t *testing.T) {
	fw := newFakeWitness(t)
	lg, kp := testLedger(t, 3)
	dir := filepath.Dir(lg.Path())
	envStore := &memEnvelopeStore{}
	if _, _, err := EnsureIdentityEnvelopeUnder(Unguarded{}, AsIdentityKey(kp), envStore, dir); err != nil {
		t.Fatalf("pre-persist envelope: %v", err)
	}
	minter := &countingMinter{inner: testMinter{lg, kp}}
	held := NewAnchorer(New(fw.server.URL, ""), lg, AsIdentityKey(kp), envStore, &memReceiptStore{}, minter, 100, "")
	errReqFailed := errors.New("simulated pending request write failure")
	guard := &bookmarkStageGuard{fw: fw, failAtBookmarks: 0, err: errReqFailed}
	held.SetFileGuard(guard)

	cleared, err := held.AskWhileHeld(context.Background())
	if !cleared || err != nil {
		t.Fatalf("AskWhileHeld = (cleared=%v, err=%v), want (true, nil)", cleared, err)
	}
	if guard.failed.Load() != 1 {
		t.Fatalf("guard fail count = %d, want 1", guard.failed.Load())
	}
	if got := fw.askedOrdinals(); !reflect.DeepEqual(got, []int64{3}) {
		t.Fatalf("witness asked ordinals = %v, want [3]", got)
	}
	if _, statErr := os.Stat(PendingRequestPath(dir)); !os.IsNotExist(statErr) {
		t.Fatalf("pending request file should be absent after failed write, stat err = %v", statErr)
	}
	wantReceipt := fw.onlyReceipt(t)
	kept, kerr := readPendingReceipt(dir)
	if kerr != nil || kept == nil || !reflect.DeepEqual(kept.Receipt, wantReceipt) {
		t.Fatalf("kept pending receipt = (%+v, %v), want %+v", kept, kerr, wantReceipt)
	}
	if minter.calls.Load() != 0 || lg.LastSeq() != 3 || held.LastAnchoredSeq() != 0 {
		t.Fatalf("unexpected state after held pass: mints=%d lastSeq=%d anchored=%d", minter.calls.Load(), lg.LastSeq(), held.LastAnchoredSeq())
	}
}
