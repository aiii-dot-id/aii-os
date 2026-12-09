package genesis

import (
	"encoding/json"

	"github.com/aiii-dot-id/aii-os/internal/rootlist"
)

// CheckRing0PayloadUnder is checkRing0PayloadUnder for the external tests
// (ring0_check_test.go), which take the live root from genesistest.
func CheckRing0PayloadUnder(raw json.RawMessage, roots []rootlist.Root) (bool, error) {
	return checkRing0PayloadUnder(raw, roots)
}

// SetFixtureAllowed sets whether a test's record loads, and answers the
// undo.
func SetFixtureAllowed(allowed bool) (undo func()) {
	prev := fixtureAllowed
	fixtureAllowed = func() bool { return allowed }
	return func() { fixtureAllowed = prev }
}

// LawsAre is lawsAre for the external tests.
func LawsAre(payload json.RawMessage, content string) error { return lawsAre(payload, content) }
