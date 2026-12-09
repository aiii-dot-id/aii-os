//go:build (darwin && !ios) || (linux && !android) || windows

package tools

import (
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
)

func TestWithTheSandboxSwitchOffTheShellsDescriptionSaysNoWall(t *testing.T) {
	r := NewRegistry(t.TempDir(), firewall.DefaultPolicy(), Timeouts{})
	shell, ok := r.Get("shell")
	if !ok {
		t.Fatal("fixture: the registry offers no shell")
	}
	describe := func(off bool) string {
		t.Helper()
		r.SetSandboxOff(off)
		if r.SandboxOff() != off {
			t.Fatalf("fixture: the switch reads off %v after it was set to %v", r.SandboxOff(), off)
		}
		return shell.Description()
	}
	forEachShellAccount(t, func(account string, walledWhenOn bool) {
		on := describe(false)
		onOff, onReach, onScope := r.AccountHomeState()
		if onOff {
			t.Fatalf("%s, sandbox on: AccountHomeState reported off=true", account)
		}
		onHome := shellAccountHomeSuffixFor(onReach, false, onScope)

		off := describe(true)
		offFlag, _, _ := r.AccountHomeState()
		if !offFlag {
			t.Fatalf("%s, sandbox off: AccountHomeState reported off=false", account)
		}

		want := 0
		if walledWhenOn {
			want = 1
		}
		if got := strings.Count(on, shellWallSentence); got != want {
			t.Errorf("%s, sandbox on: the wall's sentence is said %d times, want %d: %q", account, got, want, on)
		}
		if got := strings.Count(off, shellWallSentence); got != 0 {
			t.Errorf("%s, sandbox off: the wall's sentence is said %d times, want none: %q", account, got, off)
		}
		if got := strings.Count(on, shellAccountHomeOffSentence); got != 0 {
			t.Errorf("%s, sandbox on: the sandbox-off home sentence is said %d times, want none: %q", account, got, on)
		}
		if onHome != "" {
			if got := strings.Count(on, onHome); got != 1 {
				t.Errorf("%s, sandbox on: the on-state home sentence is said %d times, want 1: %q", account, got, on)
			}
			if got := strings.Count(off, onHome); got != 0 {
				t.Errorf("%s, sandbox off: the on-state home sentence is said %d times, want none: %q", account, got, off)
			}
		}
		if got := strings.Count(off, shellAccountHomeOffSentence); got != 1 {
			t.Errorf("%s, sandbox off: the sandbox-off home sentence is said %d times, want 1: %q", account, got, off)
		}

		less := strings.Replace(on, shellWallSentence, "", 1)
		var wantOff string
		if onHome != "" {
			wantOff = strings.Replace(less, onHome, shellAccountHomeOffSentence, 1)
		} else if shellRelayDescription != "" && strings.HasSuffix(less, shellRelayDescription) {
			wantOff = strings.TrimSuffix(less, shellRelayDescription) + shellAccountHomeOffSentence + shellRelayDescription
		} else {
			wantOff = less + shellAccountHomeOffSentence
		}
		if off != wantOff {
			t.Errorf("%s: with the switch off the description does not match switch-on less wall plus off-state home sentence:\n  on: %q\n off: %q\nwant: %q", account, on, off, wantOff)
		}

		safe := false
		r.SetSafeSource(func() (string, bool) { return "a test's hold", safe })
		t.Cleanup(func() { r.SetSafeSource(nil) })
		r.SetSandboxOff(true)
		for _, hold := range []bool{true, false} {
			safe = hold
			if r.SandboxOff() == hold {
				t.Fatalf("fixture: with the hold %v the effective switch reads off %v", hold, r.SandboxOff())
			}
			want := wantOff
			if hold {
				want = on
			}
			if got := shell.Description(); got != want {
				t.Errorf("%s, the operator's switch off, a SAFE hold %v: the description does not follow the effective switch:\n got: %q\nwant: %q", account, hold, got, want)
			}
		}
		r.SetSafeSource(nil)
	})
}
