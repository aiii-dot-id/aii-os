package witness

import (
	"errors"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
)

func appendRestoredRecords(t *testing.T, lg *ledger.Ledger, kp *crypto.KeyPair, n int, tag string) {
	t.Helper()
	for i := 0; i < n; i++ {
		if _, err := lg.Append(ledger.EventExperienceCreate, 3, map[string]string{"n": fmt.Sprintf("%s%d", tag, i)}, kp); err != nil {
			t.Fatal(err)
		}
	}
}

type restoreAskRig struct {
	fw       *fakeWitness
	lg       *ledger.Ledger
	kp       *crypto.KeyPair
	a        *Anchorer
	answered atomic.Int64
}

func newRestoreAskRig(t *testing.T) *restoreAskRig {
	t.Helper()
	r := &restoreAskRig{fw: newFakeWitness(t)}
	r.lg, r.kp = testLedger(t, 3)
	r.a = NewAnchorer(New(r.fw.server.URL, ""), r.lg, AsIdentityKey(r.kp), &memEnvelopeStore{}, &memReceiptStore{}, testMinter{r.lg, r.kp}, 1, "")
	if err := r.a.CheckAndAnchor(); err != nil {
		t.Fatalf("the first anchor: %v", err)
	}
	return r
}

func (r *restoreAskRig) ask(at ledger.Boundary) {
	r.a.AskAboutRestore(RestoredAsk{Seq: at.Seq, Hash: at.Hash, Answered: func() { r.answered.Add(1) }})
}

func (r *restoreAskRig) asked() []int64 {
	r.fw.mu.Lock()
	defer r.fw.mu.Unlock()
	return append([]int64(nil), r.fw.asked...)
}

func TestARestoredEntryBehindTheWitnessIsRefusedAtOnce(t *testing.T) {
	r := newRestoreAskRig(t)
	behind := r.lg.Last()
	appendRestoredRecords(t, r.lg, r.kp, 3, "after")
	if err := r.a.CheckAndAnchor(); err != nil {
		t.Fatalf("the witness moves past the restored entry: %v", err)
	}
	r.a.SetOnIntegrityConflict(func(*ConflictError) {})
	r.a.intervalEvents = 1000
	r.ask(behind)
	_ = r.a.CheckAndAnchor()
	if got := r.asked(); got[len(got)-1] != int64(behind.Seq) {
		t.Fatalf("the witness was asked about %v, want the restored entry %d last", got, behind.Seq)
	}
	if ce := r.a.IntegrityConflict(); ce == nil || !ce.IsIntegrity() {
		t.Fatalf("A RESTORED ENTRY BEHIND THE WITNESS WAS NOT REFUSED: %v", ce)
	}
	if r.answered.Load() != 0 || r.a.RestoreAskUnanswered() {
		t.Fatalf("a refusal confirmed the restore, or left it to be asked again (confirmed %d)", r.answered.Load())
	}
}

func TestTheWitnessStoredReceiptForTheRestoredEntryConfirmsIt(t *testing.T) {
	r := newRestoreAskRig(t)
	last := r.a.lastReceipt
	at := ledger.Boundary{Seq: uint64(last.LedgerOrdinal), Hash: last.LedgerHash}
	end := r.lg.LastSeq()
	r.a.intervalEvents = 1000
	r.ask(at)
	if err := r.a.CheckAndAnchor(); err != nil {
		t.Fatalf("the ask: %v", err)
	}
	if r.answered.Load() != 1 || r.a.RestoreAskUnanswered() {
		t.Fatalf("the witness's stored receipt for the restored entry did not confirm it (confirmed %d)", r.answered.Load())
	}
	if r.lg.LastSeq() != end {
		t.Fatalf("a receipt the record already carries was minted again: the record went from %d to %d", end, r.lg.LastSeq())
	}
}

func TestAheadOfTheWitnessTheCadenceAnswerWaitsForTheOrdinaryReceipt(t *testing.T) {
	r := newRestoreAskRig(t)
	r.fw.mu.Lock()
	r.fw.floor = 100
	held := r.fw.state
	var witnessAt int64
	for _, st := range held {
		witnessAt = st.ordinal
	}
	r.fw.mu.Unlock()
	appendRestoredRecords(t, r.lg, r.kp, 4, "restored")
	restored := r.lg.Last()
	if int64(restored.Seq)-witnessAt >= 100 {
		t.Fatalf("rig: the restored entry %d is not inside the floor of the witness at %d", restored.Seq, witnessAt)
	}
	r.ask(restored)
	err := r.a.CheckAndAnchor()
	var ce *ConflictError
	if !errors.As(err, &ce) || !ce.IsCadence() {
		t.Fatalf("the restore's ask inside the floor: %v, want the cadence answer", err)
	}
	if r.answered.Load() != 0 || r.a.RestoreAskUnanswered() || r.a.IntegrityConflict() != nil {
		t.Fatalf("a cadence answer confirmed the restore, refused it, or left the same bookmark to send again (confirmed %d)", r.answered.Load())
	}
	before := len(r.asked())
	if err := r.a.CheckAndAnchor(); err != nil {
		t.Fatalf("a pass inside the floor: %v", err)
	}
	if len(r.asked()) != before {
		t.Fatal("THE SAME BOOKMARK WAS SENT AGAIN after the cadence answer")
	}
	appendRestoredRecords(t, r.lg, r.kp, int(witnessAt+100-int64(r.lg.LastSeq())), "lived")
	if err := r.a.CheckAndAnchor(); err != nil {
		t.Fatalf("the ordinary pass past the floor: %v", err)
	}
	if r.answered.Load() != 1 {
		t.Fatalf("the ordinary receipt past the floor did not confirm the restore (asked %v)", r.asked())
	}
}

func TestALongerDivergentHistoryIsCaughtAtTheFirstReceipt(t *testing.T) {
	r := newRestoreAskRig(t)
	r.a.SetOnIntegrityConflict(func(*ConflictError) {})
	r.fw.mu.Lock()
	r.fw.floor = 100
	var witnessAt int64
	for _, st := range r.fw.state {
		st.hash = "sha256:" + strings.Repeat("b", 64)
		witnessAt = st.ordinal
	}
	r.fw.mu.Unlock()
	appendRestoredRecords(t, r.lg, r.kp, 4, "restored")
	r.ask(r.lg.Last())
	_ = r.a.CheckAndAnchor()
	if r.a.IntegrityConflict() != nil || r.answered.Load() != 0 {
		t.Fatal("rig: inside the floor the split is not yet seen")
	}
	appendRestoredRecords(t, r.lg, r.kp, int(witnessAt+100-int64(r.lg.LastSeq())), "lived")
	_ = r.a.CheckAndAnchor()
	if r.a.IntegrityConflict() == nil || r.answered.Load() != 0 {
		t.Fatalf("A HISTORY THAT SPLIT FROM THE WITNESS'S WAS CONFIRMED, or not refused (confirmed %d)", r.answered.Load())
	}
}

func TestWithNoAnswerTheRestoreIsAskedAgain(t *testing.T) {
	r := newRestoreAskRig(t)
	r.ask(r.lg.Last())
	r.fw.server.Close()
	_ = r.a.CheckAndAnchor()
	_ = r.a.CheckAndAnchor()
	if !r.a.RestoreAskUnanswered() || r.answered.Load() != 0 {
		t.Fatalf("with no answer the restore was confirmed or no longer asked (confirmed %d)", r.answered.Load())
	}
}

func TestTheAskNamesTheRestoredEntryNotTheRecordsEnd(t *testing.T) {
	r := newRestoreAskRig(t)
	restored := r.lg.Last()
	appendRestoredRecords(t, r.lg, r.kp, 1, "the_start")
	r.ask(restored)
	_ = r.a.CheckAndAnchor()
	if got := r.asked(); got[len(got)-1] != int64(restored.Seq) {
		t.Fatalf("the ask named %d, want the restored entry %d", got[len(got)-1], restored.Seq)
	}
}

func TestASettledReceiptNeverConfirmsTheRestore(t *testing.T) {
	fw := newFakeWitness(t)
	lg, kp := testLedger(t, 3)
	failing := NewAnchorer(New(fw.server.URL, ""), lg, AsIdentityKey(kp), &memEnvelopeStore{}, &memReceiptStore{}, failingMinter{}, 1, "")
	_ = failing.CheckAndAnchor()
	restored := lg.Last()
	r := &restoreAskRig{fw: fw, lg: lg, kp: kp}
	r.a = NewAnchorer(New(fw.server.URL, ""), lg, AsIdentityKey(kp), &memEnvelopeStore{}, &memReceiptStore{}, testMinter{lg, kp}, 1, "")
	r.ask(restored)
	if err := r.a.SettlePending(); err != nil {
		t.Fatalf("rig: the kept receipt was not settled: %v", err)
	}
	if lg.LastSeq() == restored.Seq {
		t.Fatal("rig: the kept receipt was not minted")
	}
	fw.server.Close()
	_ = r.a.CheckAndAnchor()
	if r.answered.Load() != 0 || !r.a.RestoreAskUnanswered() {
		t.Fatalf("A RECEIPT THE RESTORE BROUGHT BACK CONFIRMED IT (confirmed %d)", r.answered.Load())
	}
}

func TestWithNoRestoreNothingIsAskedOutsideTheCadence(t *testing.T) {
	r := newRestoreAskRig(t)
	before := len(r.asked())
	r.a.intervalEvents = 1000
	appendRestoredRecords(t, r.lg, r.kp, 2, "lived")
	if err := r.a.CheckAndAnchor(); err != nil {
		t.Fatal(err)
	}
	if len(r.asked()) != before {
		t.Fatalf("a start with no restore asked the witness outside the cadence: %v", r.asked())
	}
}

func TestAWitnessSideAnswerIsCarriedIntoTheRunningAnchorer(t *testing.T) {
	r := newRestoreAskRig(t)
	var told atomic.Int64
	r.a.SetOnIntegrityConflict(func(*ConflictError) { told.Add(1) })
	r.a.CarryWitnessSide(&ConflictError{Local: true, Message: "a fork, not the witness's side"})
	if r.a.IntegrityConflict() != nil || told.Load() != 0 {
		t.Fatal("an answer that is not the witness's side was carried")
	}
	r.a.CarryWitnessSide(&ConflictError{Local: true, WitnessSide: true, Message: "the witness's row does not continue this record"})
	if ce := r.a.IntegrityConflict(); ce == nil || !ce.WitnessSide || told.Load() != 1 {
		t.Fatalf("the witness-side answer was not carried: %v, told %d", ce, told.Load())
	}
	before := len(r.asked())
	appendRestoredRecords(t, r.lg, r.kp, 2, "lived")
	_ = r.a.CheckAndAnchor()
	if len(r.asked()) != before {
		t.Fatal("ANCHORING WENT ON after the witness's side was carried")
	}
}

func newRestoreAskRigBehindFront(t *testing.T) (*restoreAskRig, *losingFront) {
	t.Helper()
	r := &restoreAskRig{fw: newFakeWitness(t)}
	front := &losingFront{witness: r.fw.server.Config.Handler}
	srv := httptest.NewServer(front)
	t.Cleanup(srv.Close)
	r.lg, r.kp = testLedger(t, 3)
	r.a = NewAnchorer(New(srv.URL, ""), r.lg, AsIdentityKey(r.kp), &memEnvelopeStore{}, &memReceiptStore{}, testMinter{r.lg, r.kp}, 1, "")
	if err := r.a.CheckAndAnchor(); err != nil {
		t.Fatalf("the first anchor: %v", err)
	}
	return r, front
}

func (f *losingFront) loseNext() {
	f.mu.Lock()
	f.lose = 1
	f.mu.Unlock()
}

func TestTheRestoresAskSentAgainAfterALostAnswerIsStillTheAsk(t *testing.T) {
	r, front := newRestoreAskRigBehindFront(t)
	r.a.SetOnIntegrityConflict(func(*ConflictError) {})
	last := r.a.lastReceipt
	at := ledger.Boundary{Seq: uint64(last.LedgerOrdinal), Hash: last.LedgerHash}
	end := r.lg.LastSeq()
	r.a.intervalEvents = 1000
	r.ask(at)
	front.loseNext()
	if err := r.a.CheckAndAnchor(); err == nil {
		t.Fatal("rig: the ask's answer was to be lost")
	}
	if r.answered.Load() != 0 || !r.a.RestoreAskUnanswered() {
		t.Fatalf("rig: a lost answer confirmed the restore or ended the ask (confirmed %d)", r.answered.Load())
	}
	if err := r.a.CheckAndAnchor(); err != nil {
		t.Fatalf("the ask sent again: %v", err)
	}
	if r.answered.Load() != 1 || r.a.RestoreAskUnanswered() {
		t.Fatalf("THE ASK SENT AGAIN WAS NOT TAKEN AS THE ASK: confirmed %d, still asking %v", r.answered.Load(), r.a.RestoreAskUnanswered())
	}
	if ce := r.a.IntegrityConflict(); ce != nil {
		t.Fatalf("the witness's stored receipt for the restored entry was judged again and latched: %v", ce)
	}
	if r.lg.LastSeq() != end {
		t.Fatalf("a receipt the record already carries was minted again: the record went from %d to %d", end, r.lg.LastSeq())
	}
	if got := front.sent(); len(got) < 3 || got[len(got)-1] != int64(at.Seq) || got[len(got)-2] != int64(at.Seq) {
		t.Fatalf("the bookmarks sent were %v, want the restored entry %d twice last", got, at.Seq)
	}
}

func TestACadenceAnswerToTheAskSentAgainEndsTheAsk(t *testing.T) {
	r, front := newRestoreAskRigBehindFront(t)
	r.fw.mu.Lock()
	r.fw.floor = 100
	r.fw.mu.Unlock()
	appendRestoredRecords(t, r.lg, r.kp, 4, "restored")
	restored := r.lg.Last()
	r.ask(restored)
	front.loseNext()
	_ = r.a.CheckAndAnchor()
	if !r.a.RestoreAskUnanswered() {
		t.Fatal("rig: a lost answer ended the ask")
	}
	err := r.a.CheckAndAnchor()
	var ce *ConflictError
	if !errors.As(err, &ce) || !ce.IsCadence() {
		t.Fatalf("the ask sent again inside the floor: %v, want the cadence answer", err)
	}
	if r.answered.Load() != 0 || r.a.RestoreAskUnanswered() || r.a.IntegrityConflict() != nil {
		t.Fatalf("a cadence answer to the ask sent again confirmed it, refused it, or left it to send again (confirmed %d, asking %v)", r.answered.Load(), r.a.RestoreAskUnanswered())
	}
	before := len(front.sent())
	if err := r.a.CheckAndAnchor(); err != nil {
		t.Fatalf("a pass inside the floor: %v", err)
	}
	if len(front.sent()) != before {
		t.Fatalf("THE SAME BOOKMARK WAS SENT AGAIN after the cadence answer: %v", front.sent())
	}
}

func TestAKeptBookmarkForAnotherEntryGoesFirstAndTheRestoreStaysOwed(t *testing.T) {
	r, front := newRestoreAskRigBehindFront(t)
	appendRestoredRecords(t, r.lg, r.kp, 2, "older")
	front.loseNext()
	if err := r.a.CheckAndAnchor(); err == nil {
		t.Fatal("rig: the ordinary bookmark's answer was to be lost")
	}
	kept, err := readPendingRequest(filepath.Dir(r.lg.Path()))
	if err != nil || kept == nil {
		t.Fatalf("rig: no bookmark kept beside the ledger: %v", err)
	}
	appendRestoredRecords(t, r.lg, r.kp, 2, "restored")
	restored := r.lg.Last()
	r.ask(restored)
	if err := r.a.CheckAndAnchor(); err != nil {
		t.Fatalf("the kept bookmark sent again: %v", err)
	}
	if got := front.sent(); got[len(got)-1] != kept.LedgerOrdinal {
		t.Fatalf("the pass sent %v, want the kept bookmark %d first", got, kept.LedgerOrdinal)
	}
	if r.answered.Load() != 0 || !r.a.RestoreAskUnanswered() {
		t.Fatalf("THE ANSWER TO ANOTHER ENTRY'S BOOKMARK ENDED THE RESTORE'S ASK (confirmed %d)", r.answered.Load())
	}
	_ = r.a.CheckAndAnchor()
	if got := front.sent(); got[len(got)-1] != int64(restored.Seq) {
		t.Fatalf("after the kept bookmark the pass sent %v, want the restored entry %d", got, restored.Seq)
	}
}
