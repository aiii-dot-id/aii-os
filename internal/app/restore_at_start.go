package app

import (
	"github.com/aiii-dot-id/aii-os/internal/continuity"
	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func (a *App) settleOwedRestore(st *store.Store, cfg Config, owed bool, settle continuity.RestoreSettlement, through ledger.Boundary) (bool, *store.Restore, error) {
	if !owed {
		return false, nil, nil
	}
	settledBefore := false
	if last, ok, err := st.LastRestore(); err == nil && ok && last.At.Equal(settle.At) {
		settledBefore = true
	}
	if err := a.continuity.SettleRestore(a.claimedContinuitySettings(cfg), settle, through); err != nil {
		return settledBefore, nil, err
	}
	return settledBefore, &store.Restore{At: settle.At, ThroughSeq: through.Seq, ThroughHash: through.Hash}, nil
}

func (a *App) settleAndAskAboutRestore(st *store.Store, cfg Config, kp *crypto.KeyPair, owed bool, settle continuity.RestoreSettlement, through ledger.Boundary) (settledBefore, stop bool, err error) {
	settledBefore, settled, err := a.settleOwedRestore(st, cfg, owed, settle, through)
	if err != nil {
		return settledBefore, true, stopped("settle the restore", err)
	}
	stop, err = a.askAboutRestoreAtStart(cfg, kp, st, settled)
	return settledBefore, stop, err
}

func (a *App) assertRestoresAtStart(cfg Config, door *ledgerAdapter, owed bool, settle continuity.RestoreSettlement, settledBefore bool) {
	var native *continuity.RestoreSettlement
	if owed {
		native = &settle
	}
	if err := a.continuity.AssertRestores(a.claimedContinuitySettings(cfg), native, settledBefore, func(p continuity.RestoreAssertion) error {
		_, err := door.Append(ledger.EventExperienceCreate, 3, map[string]any(p), "")
		return err
	}); err != nil {
		logsink.Error("restore.error", "a restore is not yet said in the record: %v — the next start asserts it", err)
	}
}
