package store

import (
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/ledger"
)

// THE HOST READS THE NAME IN ONE PLACE: the birth record's name as a name, the
// historical "Unnamed" as none, a mirror with no birth as none read, and a mirror that could not
// be read as not read, about which nothing is said.
func TestTheIdentitysNameIsReadAsTheRecordGivesIt(t *testing.T) {
	for _, c := range []struct {
		recorded, want string
	}{
		{"TestIdentity", "TestIdentity"},
		{"Unnamed", ""},
		{"  ", ""},
		{"", ""},
	} {
		f := &anchorFixture{t: t, s: testStore(t)}
		f.mat(ledger.EventRing0Genesis, 0, map[string]any{"name": c.recorded})
		if name, ok := f.s.IdentityName(); !ok || name != c.want {
			t.Errorf("a birth naming %q: IdentityName = %q, %v; want %q, true", c.recorded, name, ok, c.want)
		}
	}
	if name, ok := testStore(t).IdentityName(); !ok || name != "" {
		t.Errorf("no birth in the mirror: IdentityName = %q, %v; want none, read", name, ok)
	}
	closed := testStore(t)
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}
	if name, ok := closed.IdentityName(); ok || name != "" {
		t.Errorf("a mirror that could not be read: IdentityName = %q, %v; want not read", name, ok)
	}
}
