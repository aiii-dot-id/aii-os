package prompt

import (
	"strings"
	"testing"
)

// The opening greets a named identity by name. One whose record holds no name is told so, and
// nothing more; one whose record could not be read is told that (UNNAMED). The
// composer is given names as the store read them: the historical "Unnamed" is no name there
// (ledger.BirthName), and the composer compares no word of its own.
func TestTheOpeningTellsAnUnnamedIdentityHowToRecordItsName(t *testing.T) {
	var named Composer
	named.SetName("Walker")
	if s := named.buildOpening(); !strings.Contains(s, "You are Walker.") || strings.Contains(s, "data/ui/name") {
		t.Fatalf("a named identity is greeted by name and needs no hint: %.120q", s)
	}
	var none Composer
	none.SetName("")
	if s := none.buildOpening(); !strings.HasPrefix(s, "Your record holds no name.\n\nYou are an AI identity") || strings.Contains(s, NameFile) {
		t.Fatalf("a record that holds no name: the opening says so and nothing more: %.160q", s)
	}
}

// An identity whose record holds no name and who wrote one to NameFile
// is told both truths: the record holds none, and the name they chose is
// the one the operator sees. The file never says who a named identity is.
func TestAnUnnamedIdentityThatChoseANameIsToldTheRecordHoldsNoneAndTheOperatorSeesIt(t *testing.T) {
	const told = "Your record holds no name. The name you chose, Aria, is the one your operator sees.\n\n"
	var c Composer
	c.SetName("")
	c.SetChosenName(func() string { return "Aria" })
	s := c.buildOpening()
	if !strings.HasPrefix(s, told) || strings.Contains(s, "You are Aria") || strings.Contains(s, NameFile) {
		t.Fatalf("a chosen name: the opening must say the record holds none and the operator sees Aria: %.160q", s)
	}
	c.SetChosenName(func() string { return "" })
	if s := c.buildOpening(); !strings.HasPrefix(s, "Your record holds no name.\n\nYou are an AI identity") || strings.Contains(s, NameFile) {
		t.Fatalf("none chosen: the opening says the record holds no name, and nothing more: %.160q", s)
	}
	var named Composer
	named.SetName("Walker")
	named.SetChosenName(func() string { return "Aria" })
	if s := named.buildOpening(); !strings.HasPrefix(s, "You are Walker.\n\n") || strings.Contains(s, "Aria") {
		t.Fatalf("a recorded name is who the identity is; the file is display only: %.160q", s)
	}
}

// WHAT THE OPENING SAYS OF THE NAME FOLLOWS WHAT THIS BOOT VERIFIED,
// the same in SAFE as out of it. A record whose name was not
// read is never said to hold none or to hold the copy's name: a copy's name is said as the copy's,
// after "could not be verified" only where the walk did not verify the record; with none, that it
// could not be read; a name file adds the name the operator sees, never "you chose".
func TestTheOpeningSaysOfTheNameOnlyWhatThisBootVerified(t *testing.T) {
	const (
		failed  = "Your record could not be verified on this boot. "
		stopped = "This boot stopped before it took a name from your record. "
		copied  = "The copy kept from before holds the name Mira."
		unread  = "Whether your record holds a name could not be read."
		sees    = " The name your operator sees is TestIdentity."
	)
	for _, c := range []struct {
		how          string
		copyName     string
		walkVerified bool
		file         string
		first        string
	}{
		{"a walk that failed, a copy that holds Mira", "Mira", false, "", failed + copied},
		{"a walk that failed, a copy that holds Mira, a name file", "Mira", false, "TestIdentity", failed + copied + sees},
		{"a walk that failed, no copy name", "", false, "", unread},
		{"a walk that failed, no copy name, a name file", "", false, "TestIdentity", unread + sees},
		{"a walk that verified, stopped before the name, a copy that holds Mira", "Mira", true, "", stopped + copied},
		{"a walk that verified, stopped before the name, a copy that holds Mira, a name file", "Mira", true, "TestIdentity", stopped + copied + sees},
		{"a walk that verified, stopped before the name, no copy name", "", true, "", unread},
	} {
		var co Composer
		co.SetNameUnverified(c.copyName, c.walkVerified)
		co.SetChosenName(func() string { return c.file })
		for which, s := range map[string]string{"ordinary": co.buildOpening(), "SAFE": co.buildSafeOpening(false)} {
			if !strings.HasPrefix(s, c.first+"\n\n") {
				t.Errorf("%s, %s opening: it does not begin %q: %.200q", c.how, which, c.first, s)
			}
			never := []string{"Your record holds no name", "You are Mira", "You are TestIdentity", "you chose", NameFile}
			if c.walkVerified {
				never = append(never, "could not be verified")
			}
			for _, never := range never {
				if strings.Contains(s, never) {
					t.Errorf("%s, %s opening: it says %q: %.200q", c.how, which, never, s)
				}
			}
		}
	}
	// A verified record: its name, or that it holds none, in SAFE as out of it.
	var named, none Composer
	named.SetName("Walker")
	none.SetName("")
	for which, s := range map[string]string{"ordinary": named.buildOpening(), "SAFE": named.buildSafeOpening(false)} {
		if !strings.HasPrefix(s, "You are Walker.\n\n") {
			t.Errorf("verified Walker, %s opening: %.120q", which, s)
		}
	}
	for which, s := range map[string]string{"ordinary": none.buildOpening(), "SAFE": none.buildSafeOpening(false)} {
		if !strings.HasPrefix(s, "Your record holds no name.\n\n") {
			t.Errorf("verified, holding no name, %s opening: %.120q", which, s)
		}
	}
}
