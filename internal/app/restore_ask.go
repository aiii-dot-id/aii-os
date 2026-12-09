package app

import (
	"errors"
	"fmt"
	"path/filepath"
	"sync"

	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/store"
	"github.com/aiii-dot-id/aii-os/internal/witness"
)

type restoreAskState struct {
	mu            sync.Mutex
	asked         restoreAnswer
	about         store.Restore
	met           *witness.ConflictError
	retry         func() bool
	retryInFlight bool
}

func (s *restoreAskState) record(asked restoreAnswer, about store.Restore, met *witness.ConflictError) {
	s.mu.Lock()
	s.asked, s.about, s.met = asked, about, met
	s.mu.Unlock()
}

func (s *restoreAskState) snapshot() (restoreAnswer, store.Restore, *witness.ConflictError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.asked, s.about, s.met
}

func (s *restoreAskState) setRetry(fn func() bool) {
	s.mu.Lock()
	s.retry = fn
	s.retryInFlight = false
	s.mu.Unlock()
}

func (s *restoreAskState) tryRetry() bool {
	s.mu.Lock()
	if s.retry == nil {
		s.mu.Unlock()
		return false
	}
	if s.retryInFlight {
		s.mu.Unlock()
		return true
	}
	fn := s.retry
	s.retryInFlight = true
	s.mu.Unlock()

	done := false
	defer func() {
		s.mu.Lock()
		if done {
			s.retry = nil
		}
		s.retryInFlight = false
		s.mu.Unlock()
	}()
	done = fn()
	return !done
}

type restoreAnswer int

const (
	restoreNotAsked restoreAnswer = iota
	restoreConfirmed
	restoreRefused
	restoreWaits
	restoreUnanswered
	restoreWitnessSide
	restoreUnread
)

type heldAnswer struct {
	cleared     bool
	conflict    *witness.ConflictError
	err         error
	keptOrdinal int64
	kept        bool
}

func restoreOutcome(h heldAnswer, through uint64) restoreAnswer {
	var paced *witness.ConflictError
	switch {
	case h.conflict != nil && h.conflict.WitnessSide:
		return restoreWitnessSide
	case h.cleared && h.kept && h.keptOrdinal >= int64(through):
		return restoreConfirmed
	case h.cleared:
		return restoreUnanswered
	case h.conflict != nil:
		return restoreRefused
	case errors.As(h.err, &paced) && paced.IsCadence():
		return restoreWaits
	}
	return restoreUnanswered
}

func (a *App) askWitnessAboutRestore(cfg Config, kp *crypto.KeyPair, st *store.Store, settled *store.Restore) (restoreAnswer, store.Restore, *witness.ConflictError) {
	r, ok, err := st.LastRestore()
	switch {
	case err != nil && settled != nil:
		logsink.Warn("witness.error", "the restore this start settled does not read back (%v): the witness is asked about the entry this start settled", err)
		r, ok = *settled, true
	case err != nil:
		logsink.Error("witness.error", "the restore this database came through does not read, so the witness cannot be asked about it: %v", err)
		return restoreUnread, r, nil
	}
	if !ok || !r.AsksTheWitness() || cfg.Witness.URL == "" {
		return restoreNotAsked, r, nil
	}

	if last := a.ledger.Last(); last.Seq != r.ThroughSeq || last.Hash != r.ThroughHash {
		return restoreUnanswered, r, nil
	}
	asker := witness.NewAnchorer(witnessClientFor(cfg), a.ledger, witness.AsIdentityKey(kp), st, st, nil,
		cfg.Witness.IntervalEvents, cfg.Witness.PlatformPubkeyPath)
	h := heldAnswer{}
	h.cleared, h.err = asker.AskWhileHeld(a.lifetime())
	h.conflict = asker.IntegrityConflict()
	if h.cleared {
		var kerr error
		h.keptOrdinal, h.kept, kerr = witness.PendingReceiptOrdinal(filepath.Dir(a.ledger.Path()))
		if kerr != nil {
			logsink.Warn("witness.error", "the receipt the witness's answer left beside the ledger does not read: the restore is not taken as confirmed: %v", kerr)
		}
	}
	answer := restoreOutcome(h, r.ThroughSeq)
	switch answer {
	case restoreConfirmed:
		if err := st.RestoreWitnessAnswered(r.At); err != nil {
			logsink.Warn("witness.error", "the witness confirmed the restore, and that could not be kept: the next start asks again: %v", err)
		}
		logsink.Info("witness.decision", "asked about the restored record through %d, the witness answered with a receipt for record %d that stands as its next head: the restore is confirmed", r.ThroughSeq, h.keptOrdinal)
	case restoreRefused:
		logsink.Error("witness.refusal", "asked about the restored record through %d, the witness refused it: %v", r.ThroughSeq, h.conflict)
	case restoreWaits:
		logsink.Info("witness.decision", "asked about the restored record through %d, the witness answered with its cadence: it holds nothing past that entry, and the first receipt past its floor confirms the restore", r.ThroughSeq)
	case restoreWitnessSide:
		logsink.Warn("witness.refusal", "asked about the restored record through %d, the witness answered from its own row: anchoring is off for this run, and the restore is not confirmed: %v", r.ThroughSeq, h.conflict)
	default:
		logsink.Warn("witness.error", "asked about the restored record through %d, the witness gave no answer for it (cleared %v, a receipt kept for %d): the identity runs, and every witness pass asks again: %v", r.ThroughSeq, h.cleared, h.keptOrdinal, h.err)
	}
	return answer, r, h.conflict
}

func (a *App) askAboutRestoreAtStart(cfg Config, kp *crypto.KeyPair, st *store.Store, settled *store.Restore) (stop bool, err error) {
	asked, askedAbout, met := a.askWitnessAboutRestore(cfg, kp, st, settled)
	if asked == restoreRefused {
		t, detail, kerr := keptWitnessAnswer(cfg)
		if kerr != nil {
			return true, stopped("read the witness's answer kept beside the ledger", kerr)
		}
		if t != 0 {
			return true, a.holdOnKeptWitnessAnswer(cfg, kp, t, detail)
		}
		return true, a.startSafeBoot(safeWitnessSays, fmt.Sprintf("witness rollback/fork conflict: %v (the answer could not be kept beside the ledger)", met))
	}
	a.restoreAsk.record(asked, askedAbout, met)
	return false, nil
}
