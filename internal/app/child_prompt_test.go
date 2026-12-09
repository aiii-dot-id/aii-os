package app

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/prompt"
)

// mainsHowYouAct is the sha256 of the resident's How You Act on main
// 8cb9ae9f9, before CHILDPROMPT (501 bytes). It is pinned as a number, so
// this test is not checked against the text it guards.
const mainsHowYouAct = "b07da65006630ddb042cb6368b3b2ac16249727a8eb71626ef4b8c9aa08fdf22"

// A CHILD IS NOT TOLD THAT AN OPERATOR IS BESIDE IT (CHILDPROMPT). A
// sub-agent's leg read the resident's How You Act. That text tells it to
// speak about what its operator came for, and to tell the operator beside
// it what it intends before a run of tool calls. Nobody is beside a child:
// what it returns is read when it finishes. Each real entry point is
// composed as it runs, out of SAFE and in it: a child's leg (composeLeg,
// folded and whole) and the resident's turn (composeTurn). A child reads
// the words true of a child. The resident's text does not change by a
// byte.
func TestAChildIsToldItWorksAloneAndTheResidentIsUnchanged(t *testing.T) {
	a, _ := liveIdentity(t, t.TempDir(), "https://127.0.0.1:1")
	defer stopApp(t, a)

	resident := func(name string, r safeReading) {
		t.Helper()
		p, err := a.composeTurn(r, "", "", 0, nil)
		if err != nil {
			t.Fatal(err)
		}
		if r.holds != strings.Contains(p.Text, prompt.SafeOpening) {
			t.Fatalf("rig: %s does not open as its reading of SAFE says (holds %t)", name, r.holds)
		}
		act := howYouAct(t, p.Text)
		if sum := fmt.Sprintf("%x", sha256.Sum256([]byte(act))); sum != mainsHowYouAct {
			t.Errorf("%s: How You Act is not main's (sha256 %s, want %s):\n%s", name, sum, mainsHowYouAct, act)
		}
	}
	child := func(name string, r safeReading) {
		t.Helper()
		for _, folded := range []bool{true, false} {
			leg, err := a.composeLeg(r, a.composer.MaxTokens(), 0, folded, nil)
			if err != nil {
				t.Fatal(err)
			}
			if r.holds != strings.Contains(leg.Text, prompt.SafeOpening) {
				t.Fatalf("rig: %s (folded %t) does not open as its reading of SAFE says (holds %t)", name, folded, r.holds)
			}
			act := howYouAct(t, leg.Text)
			for _, want := range []string{
				"You were started by yourself, on one goal.",
				"Nobody is beside you in this work.",
				"What you return is read when you finish, so say plainly what you did, what you found and what you could not do.",
			} {
				if !strings.Contains(act, want) {
					t.Errorf("%s (folded %t): How You Act does not say %q:\n%s", name, folded, want, act)
				}
			}
			for _, not := range []string{"beside you in the work", "your operator came for", "tell your human operator"} {
				if strings.Contains(act, not) {
					t.Errorf("%s (folded %t): How You Act still says %q:\n%s", name, folded, not, act)
				}
			}
		}
	}

	ordinary := a.readSafe()
	if ordinary.holds {
		t.Fatal("rig: SAFE holds before it is entered")
	}
	resident("the resident's turn", ordinary)
	child("a child's leg", ordinary)

	a.enterSafe("test: a child composed while SAFE holds")
	safe := a.readSafe()
	if !safe.holds {
		t.Fatal("rig: SAFE does not hold after it is entered")
	}
	resident("the resident's turn in SAFE", safe)
	child("a child's leg in SAFE", safe)
}

// howYouAct is the How You Act section of a composed system text, up to
// the next heading.
func howYouAct(t *testing.T, text string) string {
	t.Helper()
	i := strings.Index(text, "# How You Act")
	if i < 0 {
		t.Fatalf("no How You Act section:\n%.400s", text)
	}
	s := text[i:]
	if j := strings.Index(s, "\n\n#"); j >= 0 {
		s = s[:j]
	}
	return s
}
