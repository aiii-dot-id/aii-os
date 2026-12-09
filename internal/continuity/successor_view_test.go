package continuity

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/escrow"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

// A STORE THAT DOES NOT READ IS NOT AN EMPTY HISTORY. The view's two parts, read from the
// store and the file beside the key: an empty store records nothing; the same store closed is "unreadable", never
// "none"; a successor set aside is "waiting"; one cut short is "unreadable".
func TestTheSuccessorViewTellsAStoreThatDoesNotReadFromAnEmptyHistory(t *testing.T) {
	st, err := store.NewMemory()
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(t.TempDir(), "identity.sec")
	cfg := Settings{Identity: Identity{KeyPath: keyPath}}
	// A start a witness anchors: on one it does not, the set-aside reads
	// no_witness (TestTheSuccessorLinesFollowTheWitnessInForce).
	r := New(Wires{
		Settings:  func() Settings { return cfg },
		Active:    func(id Identity) Identity { return id },
		Store:     func() *store.Store { return st },
		Anchoring: func() bool { return true },
	})
	view := func(why string, record, aside string) {
		t.Helper()
		sv := r.successorView(cfg)
		if sv == nil || sv.Record != record || sv.SetAside != aside {
			t.Fatalf("%s: %+v, want record %q and set aside %q", why, sv, record, aside)
		}
	}
	view("an empty history, nothing set aside", "none", "none")

	successor, err := escrow.NewSuccessorKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := escrow.SetSuccessorAside(successor, keyPath); err != nil {
		t.Fatal(err)
	}
	view("a successor set aside", "none", "waiting")
	raw, err := os.ReadFile(escrow.SuccessorPendingPath(keyPath))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(escrow.SuccessorPendingPath(keyPath), raw[:len(raw)/2], 0o600); err != nil {
		t.Fatal(err)
	}
	view("the file set aside cut short", "none", "unreadable")

	if _, err := escrow.SetSuccessorAside(successor, keyPath); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	// the file reads and the record does not, so whether the record already carries the key cannot be
	// told, and the page is not told it waits.
	view("a store that does not read, beside a file that does", "unreadable", "unknown")
	if err := os.WriteFile(escrow.SuccessorPendingPath(keyPath), raw[:len(raw)/2], 0o600); err != nil {
		t.Fatal(err)
	}
	view("a store that does not read", "unreadable", "unreadable")
}
