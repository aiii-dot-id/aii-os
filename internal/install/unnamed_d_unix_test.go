//go:build unix

package install

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
)

func TestUnnamedDBornAtSealedSymlinkFailureControls(t *testing.T) {
	kp, err := crypto.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	linesNamed := marshalEventLine(t, kp, []struct {
		typ     ledger.EventType
		ring    int
		payload map[string]any
	}{
		{ledger.EventRing0Genesis, 0, map[string]any{"name": "Lark", "fingerprint": kp.Fingerprint()}},
		{ledger.EventSystemWitnessed, 0, map[string]any{}},
	})

	newSealedSlot := func(t *testing.T) (string, string) {
		t.Helper()
		slot, err := Create(t.TempDir(), 0)
		if err != nil {
			t.Fatal(err)
		}
		writeSlotUIName(t, slot, "FileAlias")
		lp := filepath.Join(slot, "data", "ledger.jsonl")
		writeGzipSegment(t, filepath.Join(filepath.Dir(lp), "segment-1-2.jsonl.gz"), linesNamed)
		return slot, lp
	}

	t.Run("dangling symlink at active tail returns CouldNotTell", func(t *testing.T) {
		slot, lp := newSealedSlot(t)
		if err := os.Symlink(filepath.Join(t.TempDir(), "missing-tail.jsonl"), lp); err != nil {
			t.Fatal(err)
		}
		b := BornAt(slot, lp)
		if b.State != CouldNotTell || b.Name != "" {
			t.Fatalf("dangling symlink tail: got %+v, want CouldNotTell with empty name", b)
		}
	})

	t.Run("ELOOP symlink cycle at active tail returns CouldNotTell", func(t *testing.T) {
		slot, lp := newSealedSlot(t)
		loopB := filepath.Join(filepath.Dir(lp), "loop-b.jsonl")
		if err := os.Symlink(loopB, lp); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(lp, loopB); err != nil {
			t.Fatal(err)
		}
		b := BornAt(slot, lp)
		if b.State != CouldNotTell || b.Name != "" {
			t.Fatalf("ELOOP tail: got %+v, want CouldNotTell with empty name", b)
		}
	})

	t.Run("dangling symlink at second sealed segment returns CouldNotTell", func(t *testing.T) {
		slot, lp := newSealedSlot(t)
		seg2 := filepath.Join(filepath.Dir(lp), "segment-3-4.jsonl.gz")
		if err := os.Symlink(filepath.Join(t.TempDir(), "missing-seg.jsonl.gz"), seg2); err != nil {
			t.Fatal(err)
		}
		b := BornAt(slot, lp)
		if b.State != CouldNotTell || b.Name != "" {
			t.Fatalf("dangling symlink seg2: got %+v, want CouldNotTell with empty name", b)
		}
	})

	t.Run("ELOOP symlink cycle at second sealed segment returns CouldNotTell", func(t *testing.T) {
		slot, lp := newSealedSlot(t)
		seg2 := filepath.Join(filepath.Dir(lp), "segment-3-4.jsonl.gz")
		loopSeg := filepath.Join(filepath.Dir(lp), "loop-seg.jsonl.gz")
		if err := os.Symlink(loopSeg, seg2); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(seg2, loopSeg); err != nil {
			t.Fatal(err)
		}
		b := BornAt(slot, lp)
		if b.State != CouldNotTell || b.Name != "" {
			t.Fatalf("ELOOP seg2: got %+v, want CouldNotTell with empty name", b)
		}
	})
}
