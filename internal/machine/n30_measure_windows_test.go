//go:build windows

package machine

import (
	"path/filepath"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
)

func TestN30RowASlotRegisteredAgainThroughAJunction(t *testing.T) {
	root := t.TempDir()
	slot := slotIn(t, root, "identity-0")
	junction := filepath.Join(filepath.Dir(slot), "identity-0-junction")
	if err := atomicfile.LinkDir(slot, junction); err != nil {
		t.Fatalf("N30_ROW machine register: NOT MEASURED, the junction was not made: %v", err)
	}
	r := newStoreRig(t, "", newFetches(), Options{})
	_, byName := r.linkAs(newKey(t), slot, true)
	_, byJunction := r.linkAs(newKey(t), junction, true)
	var slots []string
	for _, rec := range r.diskState().Identities {
		slots = append(slots, rec.Slot)
	}
	t.Logf("N30_ROW machine register: the slot by its own name: err=%v; the same folder through a junction, with another key: err=%v; records after: %d %q", byName, byJunction, len(slots), slots)
}
