package witness

import (
	"fmt"
	"strings"
)

func (a *Anchorer) classifyEvidenceRefusal(ce *ConflictError, identityID string, witnessKey *PublicKeyEnvelope) error {
	r, why := a.evidenceReceipt(ce, identityID, witnessKey)
	if r == nil {
		a.stand(ce, "the witness refused with "+ce.Code+", and its evidence shows nothing about the record ("+why+")")
		return fmt.Errorf("anchor refused (%s): its evidence shows nothing about the record (%s); nothing latched: %w", ce.Code, why, ce)
	}
	hash, err := entryHashAt(a.ledger.Path(), uint64(r.LedgerOrdinal))
	a.mu.Lock()
	held := a.askOnly
	a.mu.Unlock()
	switch {
	case err == nil && hash == r.LedgerHash && held:

		return fmt.Errorf("asked while held, the witness refused with %s, and its receipt agrees with the record at record %d only: that does not show the conflict the hold stands on is resolved, so the hold stays: %w", ce.Code, r.LedgerOrdinal, ce)
	case err == nil && hash == r.LedgerHash:
		ce.WitnessSide = true
		ce.Message = fmt.Sprintf("%s — the witness's own receipt attests record %d as this record holds it: its refusal is about its row, not the record", ce.Message, r.LedgerOrdinal)
	case err == nil:

		ce.Local = true
		ce.Message = fmt.Sprintf("this program verified the witness's signed receipt in its %s refusal: it attests record %d with hash %s, and this record holds it with %s", ce.Code, r.LedgerOrdinal, short(r.LedgerHash), short(hash))
	case uint64(r.LedgerOrdinal) > a.ledger.LastSeq():
		ce.Local = true
		ce.Message = fmt.Sprintf("this program verified the witness's signed receipt in its %s refusal: it attests record %d, and this record ends at %d", ce.Code, r.LedgerOrdinal, a.ledger.LastSeq())
	default:
		a.stand(ce, fmt.Sprintf("the witness refused with %s, and record %d, which its receipt attests, could not be read here: %v", ce.Code, r.LedgerOrdinal, err))
		return fmt.Errorf("anchor refused (%s): record %d could not be read to hold the witness's receipt to (%v); nothing latched: %w", ce.Code, r.LedgerOrdinal, err, ce)
	}
	a.recordIntegrityConflict(ce)
	if ce.WitnessSide {
		return fmt.Errorf("anchor refused (%s), witness-side: %w", ce.Code, ce)
	}
	return fmt.Errorf("witness integrity conflict (%s): %w", ce.Code, ce)
}

func (a *Anchorer) evidenceReceipt(ce *ConflictError, identityID string, witnessKey *PublicKeyEnvelope) (*WitnessReceipt, string) {
	ev := ce.Evidence
	switch {
	case ev == nil || ev.Receipt == nil:
		if ev != nil && ev.Unreadable != "" {
			return nil, "it does not read: " + ev.Unreadable
		}
		return nil, "it carries no receipt"
	case ev.Unreadable != "":
		return nil, "it does not read: " + ev.Unreadable
	case ev.Receipt.IdentityID != identityID:
		return nil, fmt.Sprintf("its receipt names %s, the bookmark %s", ev.Receipt.IdentityID, identityID)
	case ev.Receipt.LedgerOrdinal < 1:
		return nil, fmt.Sprintf("its receipt attests record %d", ev.Receipt.LedgerOrdinal)
	}
	if err := verifyReceiptSignature(*ev.Receipt, witnessKey); err != nil {
		return nil, "its receipt does not verify under the witness key: " + err.Error()
	}
	return ev.Receipt, ""
}

func short(h string) string {
	if len(h) > 20 {
		return h[:20] + "..."
	}
	return strings.TrimSpace(h)
}
