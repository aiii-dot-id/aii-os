package witness

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/ledger"
)

// THE CONTEXT REFUSALS, AT THEIR CALLER. A witness
// that knows this identity answers its next bookmark with each of server
// 0.5.0's context refusals, through a whole anchor pass. No code alone means
// SAFE:
// - context_mismatch, expected_head_mismatch and handover_mismatch carry the
// witness's receipt. Verified, attesting a record as this record holds
// it: witness-side, latched off with no SAFE and nothing kept beside the
// ledger. Attesting another hash, or a record past this record's end: the
// local contradiction, latched and kept beside the ledger, the conflict
// SAFE is for. No receipt, or one that does not verify: nothing latched;
// the refusal stands for the run.
// - target_key_mismatch and the two handover refusals with no receipt stand
// for the run, latch nothing, and keep nothing.
// Each case retires the bookmark (the witness refused before minting) and
// mints no head.
func TestEachContextRefusalIsDecidedAtTheAnchorByWhatItsEvidenceShows(t *testing.T) {
	type outcome int
	const (
		stands outcome = iota
		witnessSide
		contradiction
	)
	type evidence struct {
		name    string
		receipt func(t *testing.T, fw *fakeWitness, lg *ledger.Ledger, id string) *WitnessReceipt
		want    outcome
	}
	attesting := func(ordinal uint64, hash func(t *testing.T, lg *ledger.Ledger) string) func(*testing.T, *fakeWitness, *ledger.Ledger, string) *WitnessReceipt {
		return func(t *testing.T, fw *fakeWitness, lg *ledger.Ledger, id string) *WitnessReceipt {
			r := fw.signReceipt(t, WitnessRequest{IdentityID: id, LedgerOrdinal: int64(ordinal), LedgerHash: hash(t, lg)}, -1, ZeroLedgerHash)
			return &r
		}
	}
	held := func(seq uint64) func(*testing.T, *ledger.Ledger) string {
		return func(t *testing.T, lg *ledger.Ledger) string {
			h, err := entryHashAt(lg.Path(), seq)
			if err != nil {
				t.Fatal(err)
			}
			return h
		}
	}
	other := func(*testing.T, *ledger.Ledger) string { return strings.Repeat("e", 64) }
	cases := []evidence{
		{"a receipt that attests record 3 as the record holds it", attesting(3, held(3)), witnessSide},
		{"a receipt that attests record 3 with another hash", attesting(3, other), contradiction},
		{"a receipt that attests a record past the record's end", attesting(40, other), contradiction},
		{"a receipt that does not verify", func(t *testing.T, fw *fakeWitness, lg *ledger.Ledger, id string) *WitnessReceipt {
			r := fw.signReceipt(t, WitnessRequest{IdentityID: id, LedgerOrdinal: 3, LedgerHash: strings.Repeat("e", 64)}, -1, ZeroLedgerHash)
			r.WitnessSignature.SigB64 = "AAAA"
			return &r
		}, stands},
		{"a receipt for another identity", func(t *testing.T, fw *fakeWitness, lg *ledger.Ledger, _ string) *WitnessReceipt {
			r := fw.signReceipt(t, WitnessRequest{IdentityID: "did:aiii:identity:sha256:" + strings.Repeat("0", 64), LedgerOrdinal: 3, LedgerHash: strings.Repeat("e", 64)}, -1, ZeroLedgerHash)
			return &r
		}, stands},
		{"no receipt", func(*testing.T, *fakeWitness, *ledger.Ledger, string) *WitnessReceipt { return nil }, stands},
	}
	type refusal struct {
		code  string
		cases []evidence
	}
	var refusals []refusal
	for _, code := range []string{codeContextMismatch, codeExpectedHeadMismatch, codeHandoverMismatch} {
		refusals = append(refusals, refusal{code, cases})
	}
	for _, code := range []string{codeTargetKeyMismatch, codeHandoverUnrecognized, codeHandoverUnverified} {
		refusals = append(refusals, refusal{code, []evidence{{"no receipt", cases[len(cases)-1].receipt, stands}}})
	}
	for _, rf := range refusals {
		for _, c := range rf.cases {
			t.Run(rf.code+"/"+strings.ReplaceAll(c.name, " ", "_"), func(t *testing.T) {
				fw := newFakeWitness(t)
				lg, kp := testLedger(t, 5)
				a := NewAnchorer(New(fw.server.URL, ""), lg, AsIdentityKey(kp), &memEnvelopeStore{}, &memReceiptStore{}, testMinter{lg, kp}, 1, "")
				if err := a.CheckAndAnchor(); err != nil {
					t.Fatalf("rig: the first anchor: %v", err)
				}
				var id string
				for k := range fw.state {
					id = k
				}
				heads := len(recordHeads(t, lg))
				if _, err := lg.Append(ledger.EventExperienceCreate, 3, map[string]any{"id": "e", "content": "after the first head"}, kp); err != nil {
					t.Fatal(err)
				}
				receipt := c.receipt(t, fw, lg, id)
				fw.mu.Lock()
				fw.contextRefusal = func(WitnessRequest, *anchorState) (string, *WitnessReceipt) { return rf.code, receipt }
				fw.mu.Unlock()
				var stood []string
				var latched []*ConflictError
				a.SetOnStandingRefusal(func(_ *ConflictError, why string) { stood = append(stood, why) })
				a.SetOnIntegrityConflict(func(ce *ConflictError) { latched = append(latched, ce) })
				a.SetOnUnrecognisedConflict(func(ce *ConflictError) { t.Errorf("%s was told as a reply not recognised: %v", rf.code, ce) })

				err := a.CheckAndAnchor()
				var ce *ConflictError
				if !errors.As(err, &ce) || ce.Code != rf.code {
					t.Fatalf("want the witness's %s, got: %v", rf.code, err)
				}
				dir := filepath.Dir(lg.Path())
				if req, rerr := readPendingRequest(dir); rerr != nil || req != nil {
					t.Fatalf("the refused bookmark is kept to be sent again: %+v (%v)", req, rerr)
				}
				if got := len(recordHeads(t, lg)); got != heads {
					t.Fatalf("a head was minted: %d → %d", heads, got)
				}
				kept, kerr := ReadKeptConflict(dir)
				if kerr != nil {
					t.Fatal(kerr)
				}
				switch c.want {
				case stands:
					if len(stood) != 1 || len(latched) != 0 || a.IntegrityConflict() != nil || kept != nil {
						t.Fatalf("WANT THE REFUSAL TO STAND, NOTHING LATCHED: stood %v, latched %v, kept %v", stood, latched, kept)
					}
				case witnessSide:
					if len(latched) != 1 || !latched[0].WitnessSide || kept != nil || len(stood) != 0 {
						t.Fatalf("WANT WITNESS-SIDE, NO SAFE, NOTHING KEPT: latched %v, kept %v, stood %v", latched, kept, stood)
					}
				case contradiction:
					if len(latched) != 1 || latched[0].WitnessSide || kept == nil || len(stood) != 0 {
						t.Fatalf("WANT THE LOCAL CONTRADICTION, LATCHED AND KEPT: latched %v, kept %v, stood %v", latched, kept, stood)
					}
					// CHECKED HERE, LIVE AND AFTER A RESTART:
					// the latch is this program's finding on a receipt it
					// verified, the kept answer says the same (the boot reads
					// KeptConflict.Local as "evidence checked here",
					// app/kept_witness_answer_test.go), and the witness's code
					// stays on both.
					if !latched[0].Local || latched[0].Code != rf.code || !kept.Local || !strings.Contains(kept.Answer, rf.code) {
						t.Fatalf("A VERIFIED CONTRADICTION IS NOT SAID AS CHECKED HERE: latched local=%v code=%q; kept local=%v answer %q", latched[0].Local, latched[0].Code, kept.Local, kept.Answer)
					}
				}
			})
		}
	}
}

// ASKED WHILE HELD, AGREEMENT AT AN EARLIER POINT CLEARS NOTHING. A start held by a kept conflict asks the witness again;
// the witness refuses with an evidence code whose receipt agrees with the
// record at its own ordinal, the common earlier history. That says nothing
// about the point the hold stands on: not cleared, nothing latched, the
// kept answer still there.
func TestAgreementAtAnEarlierPointDoesNotClearAHeldStart(t *testing.T) {
	for _, code := range []string{codeContextMismatch, codeExpectedHeadMismatch, codeHandoverMismatch} {
		t.Run(code, func(t *testing.T) {
			fw := newFakeWitness(t)
			lg, kp := testLedger(t, 5)
			a := NewAnchorer(New(fw.server.URL, ""), lg, AsIdentityKey(kp), &memEnvelopeStore{}, &memReceiptStore{}, testMinter{lg, kp}, 1, "")
			if err := a.CheckAndAnchor(); err != nil {
				t.Fatalf("rig: the first anchor: %v", err)
			}
			var id string
			for k := range fw.state {
				id = k
			}
			dir := filepath.Dir(lg.Path())
			kept := KeptConflict{WitnessURL: fw.server.URL, Local: true, Answer: "the conflict the hold stands on", Record: lg.LastSeq(), KeptAt: "2026-11-19T00:00:00Z"}
			if err := keepConflict(dir, kept); err != nil {
				t.Fatal(err)
			}
			hash, err := entryHashAt(lg.Path(), 3)
			if err != nil {
				t.Fatal(err)
			}
			r := fw.signReceipt(t, WitnessRequest{IdentityID: id, LedgerOrdinal: 3, LedgerHash: hash}, -1, ZeroLedgerHash)
			fw.mu.Lock()
			fw.contextRefusal = func(WitnessRequest, *anchorState) (string, *WitnessReceipt) { return code, &r }
			fw.mu.Unlock()
			held := NewAnchorer(New(fw.server.URL, ""), lg, AsIdentityKey(kp), &memEnvelopeStore{}, &memReceiptStore{}, testMinter{lg, kp}, 1, "")
			held.SetOnIntegrityConflict(func(ce *ConflictError) { t.Errorf("asked while held, agreement latched a conflict: %v", ce) })
			cleared, err := held.AskWhileHeld(context.Background())
			if cleared || err == nil || !strings.Contains(err.Error(), "the hold stays") {
				t.Fatalf("AGREEMENT AT RECORD 3 CLEARED A HOLD (cleared %v): %v", cleared, err)
			}
			if again, kerr := ReadKeptConflict(dir); kerr != nil || again == nil || again.Answer != kept.Answer {
				t.Fatalf("the kept answer the hold stands on is gone or changed: %+v (%v)", again, kerr)
			}
		})
	}
}
