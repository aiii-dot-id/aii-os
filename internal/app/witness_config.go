package app

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/witness"
)

func (a *App) witnessConfigState(c Config) dashboard.WitnessConfigState {
	w := dashboard.WitnessConfigState{
		URL: c.Witness.URL, IntervalEvents: c.Witness.IntervalEvents,
		PlatformPubkeyPath: c.Witness.PlatformPubkeyPath, TLSSPKISHA256: c.Witness.TLSSPKISHA256,
		RequestBytesUsual: witness.DefaultRequestBytesMax,
	}
	if a.store != nil {
		n, stated, err := a.store.WitnessRequestBytesMax(witness.DefaultRequestBytesMax, witness.MinRequestBytesMax, witness.MaxRequestBytesMax)
		switch {
		case err != nil:
			w.RequestBytesUnread = err.Error()
		case stated:
			w.RequestBytesMax = n
		}
	}
	return w
}

func (a *App) witnessRequestAllowance() (int64, error) {
	n, _, err := a.store.WitnessRequestBytesMax(witness.DefaultRequestBytesMax, witness.MinRequestBytesMax, witness.MaxRequestBytesMax)
	return n, err
}

type requestAllowanceChange struct {
	set   bool
	value *int64
}

func applyWitnessChange(cfg *Config, key string, v any, str func(string, any) (string, error), integer func(string, any) (int, error), allowance *requestAllowanceChange) error {
	switch key {
	case "witness.url", "witness.platform_pubkey_path", "witness.tls_spki_sha256":
		s, err := str(key, v)
		if err != nil {
			return err
		}
		switch key {
		case "witness.url":
			cfg.Witness.URL = s
		case "witness.platform_pubkey_path":
			cfg.Witness.PlatformPubkeyPath = s
		default:
			cfg.Witness.TLSSPKISHA256 = s
		}
		return nil
	case "witness.interval_events":
		n, err := integer(key, v)
		if err != nil {
			return err
		}
		if n < 0 {
			return fmt.Errorf("witness.interval_events: negative")
		}
		cfg.Witness.IntervalEvents = n
		return nil
	case "witness.request_bytes_max":
		allowance.set = true
		if v != nil {
			n, err := integer(key, v)
			if err != nil {
				return err
			}
			if n < witness.MinRequestBytesMax || n > witness.MaxRequestBytesMax {
				return fmt.Errorf("%s: %d bytes is outside %d to %d", key, n, witness.MinRequestBytesMax, witness.MaxRequestBytesMax)
			}
			b := int64(n)
			allowance.value = &b
		}
		return nil
	case "witness.ask_again_seconds":

		n := 0
		if v != nil {
			got, err := integer(key, v)
			if err != nil {
				return err
			}
			n = got
		}
		w := cfg.Witness
		w.AskAgainSeconds = n
		if err := validWitnessAskAgain(key, w); err != nil {
			return err
		}
		cfg.Witness = w
		return nil
	}
	return fmt.Errorf("%s: not a witness setting", key)
}

func (a *App) saveRequestAllowance(allowance requestAllowanceChange) (string, error) {
	if !allowance.set {
		return "", nil
	}
	var werr error
	if allowance.value == nil {
		werr = a.store.ClearWitnessRequestBytesMax()
	} else {
		werr = a.store.SetWitnessRequestBytesMax(*allowance.value, witness.MinRequestBytesMax, witness.MaxRequestBytesMax)
	}
	if werr != nil {
		return "", fmt.Errorf("witness.request_bytes_max: %w; nothing in this change was saved", werr)
	}
	n, stated, rerr := a.store.WitnessRequestBytesMax(witness.DefaultRequestBytesMax, witness.MinRequestBytesMax, witness.MaxRequestBytesMax)
	switch {
	case rerr != nil:
		return "witness.request_bytes_max was written, and the value in force is not confirmed (" + rerr.Error() + ")", nil
	case stated:
		return fmt.Sprintf("witness.request_bytes_max was saved and is in force (%d bytes)", n), nil
	}
	return fmt.Sprintf("witness.request_bytes_max was saved and is in force (the usual %d bytes)", n), nil
}

func allowanceCommitError(allowanceSaved string, configPublished bool, restart []string, commitErr error) error {
	switch {
	case allowanceSaved != "" && configPublished:
		waits := ""
		if len(restart) > 0 {
			waits = "; these take effect at the next start: " + strings.Join(restart, ", ")
		}
		return fmt.Errorf("%s; the rest of this change was published%s; only whether its file will survive a crash is not confirmed: %w", allowanceSaved, waits, commitErr)
	case allowanceSaved != "":
		return fmt.Errorf("%s; the rest of this change was not saved: %w", allowanceSaved, commitErr)
	}
	return commitErr
}

func (a *App) newWitnessAnchorer(cfg Config, client *witness.Client, lg *ledger.Ledger, kp *crypto.KeyPair, door *ledgerAdapter) *witness.Anchorer {
	var producerGate witness.ProducerGate
	if g, gerr := producerGateFor(filepath.Dir(a.claimedLedgerPath(cfg))); gerr == nil {
		producerGate = g
	} else {
		logsink.Warn("witness.decision", "no producer gate in this process, so receipts are asked for in the older form: %v", gerr)
	}
	anchorer := witness.NewAnchorer(client, lg, witness.AsIdentityKey(kp), a.store, a.store,
		witnessMinter{door: door, successor: a.successor, gate: producerGate},
		cfg.Witness.IntervalEvents, cfg.Witness.PlatformPubkeyPath)
	if producerGate != nil {
		anchorer.SetProducerGate(producerGate)
	}
	anchorer.SetRequestAllowance(a.witnessRequestAllowance)
	return anchorer
}
