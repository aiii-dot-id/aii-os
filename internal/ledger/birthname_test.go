package ledger

import "testing"

// THE HISTORICAL WORD IS NO NAME (UNNAMED), and nothing else is changed by reading it so.
func TestTheHistoricalWordIsReadAsNoName(t *testing.T) {
	for in, want := range map[string]string{"Unnamed": "", " Unnamed ": "", "": "", "  ": "", "TestIdentity": "TestIdentity", "unnamed": "unnamed", "Unnamed TestIdentity": "Unnamed TestIdentity"} {
		if got := BirthName(in); got != want {
			t.Errorf("BirthName(%q) = %q, want %q", in, got, want)
		}
	}
}
