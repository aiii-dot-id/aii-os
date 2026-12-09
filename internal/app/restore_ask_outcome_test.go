package app

import (
	"errors"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/witness"
)

func TestARestoreAskConfirmsOnlyWithAReceiptForTheRestoredEntry(t *testing.T) {
	const through = 9
	cadence := &witness.ConflictError{Code: "cadence", Message: "witness bookmark cadence below hosted minimum"}
	for _, c := range []struct {
		name string
		h    heldAnswer
		want restoreAnswer
	}{
		{"a receipt for the restored entry", heldAnswer{cleared: true, kept: true, keptOrdinal: 9}, restoreConfirmed},
		{"a receipt past it", heldAnswer{cleared: true, kept: true, keptOrdinal: 12}, restoreConfirmed},
		{"a receipt for an earlier bookmark the restore brought back", heldAnswer{cleared: true, kept: true, keptOrdinal: 6}, restoreUnanswered},
		{"cleared with nothing kept", heldAnswer{cleared: true}, restoreUnanswered},
		{"the witness's side", heldAnswer{cleared: true, conflict: &witness.ConflictError{WitnessSide: true}}, restoreWitnessSide},
		{"a refusal", heldAnswer{conflict: &witness.ConflictError{Code: "rollback"}}, restoreRefused},
		{"the witness's cadence", heldAnswer{err: cadence}, restoreWaits},
		{"no answer", heldAnswer{err: errors.New("dial tcp: connection refused")}, restoreUnanswered},
	} {
		if got := restoreOutcome(c.h, through); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
}
