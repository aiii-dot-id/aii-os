//go:build linux && !android

package install

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fakeSystemctlAnswering puts a systemctl alone on PATH (so the account's
// own systemd cannot be reached, and the script names its own tools in
// full) that takes a queued stop and answers is-active with the words
// given, one per look, the last one for every later look. It answers the
// calls it was asked, a line each.
func fakeSystemctlAnswering(t *testing.T, stop string, words ...string) func() []string {
	t.Helper()
	bin, state := t.TempDir(), t.TempDir()
	var cases strings.Builder
	for i, w := range words {
		cases.WriteString("  " + strconv.Itoa(i+1) + ") " + w + " ;;\n")
	}
	script := "#!/bin/sh\nS='" + state + "'\necho \"$*\" >> \"$S/calls\"\n" +
		"case \"$*\" in\n*' stop '*) " + stop + " ;;\n*is-active*)\n" +
		"  n=$(/bin/cat \"$S/n\" 2>/dev/null || echo 0); n=$((n+1)); echo $n > \"$S/n\"\n" +
		"  case $n in\n" + cases.String() + "  *) " + words[len(words)-1] + " ;;\n  esac ;;\nesac\nexit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "systemctl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	return func() []string {
		raw, _ := os.ReadFile(filepath.Join(state, "calls"))
		return strings.Split(strings.TrimSpace(string(raw)), "\n")
	}
}

func shortStopWait(t *testing.T, wait time.Duration) {
	t.Helper()
	prev := StopWait
	StopWait = wait
	t.Cleanup(func() { StopWait = prev })
}

// A STOP ON LINUX IS DONE WHEN SYSTEMD SHOWS THE UNIT INACTIVE, AND -WAIT
// BOUNDS IT. The stop is queued (--no-block), so systemd's own stop
// timeout does not outlast -wait, and is-active is asked until it says
// inactive. A unit still stopping when the wait ends is still running, or,
// where the last look was cut by the wait's end, not known with its last
// answer said: never stopped.
func TestAStopOnLinuxWaitsForInactiveWithinTheWait(t *testing.T) {
	ownHome(t)
	calls := fakeSystemctlAnswering(t, "exit 0", "echo deactivating; exit 3", "echo deactivating; exit 3", "echo inactive; exit 3")
	if err := Stop("identity-2"); err != nil {
		t.Fatal(err)
	}
	got := calls()
	if len(got) < 4 || got[0] != "--user --no-block stop "+Unit+"identity-2.service" {
		t.Fatalf("the stop was not queued and then watched to inactive: %q", got)
	}

	ownHome(t)
	fakeSystemctlAnswering(t, "exit 0", "echo deactivating; exit 3")
	shortStopWait(t, 2*time.Second)
	err := Stop("identity-2")
	if !errors.Is(err, ErrStillRunning) && !(errors.Is(err, ErrStopUnknown) && strings.Contains(err.Error(), "showed it running")) {
		t.Fatalf("got %v, want ErrStillRunning, or not known with the last answer showing it running", err)
	}
}

// AN ANSWER THAT SHOWS NEITHER, OR A LOOK THAT STALLS, IS NEVER A STOP ON
// LINUX. An empty answer, the bus's error and a word systemd does
// not give read as neither, and a stop that ends on one is not known. An
// is-active or a stop that never answers ends with the wait.
func TestOnLinuxAnAnswerThatShowsNeitherOrStallsIsNeverAStop(t *testing.T) {
	for out, want := range map[string]stopLook{
		"": lookNeither, "Failed to connect to bus: No such file or directory": lookNeither, "stopped": lookNeither,
		"inactive": lookGone, "failed\n": lookGone, "active": lookRunning, "deactivating": lookRunning,
	} {
		if got := readSystemd(out); got != want {
			t.Errorf("readSystemd(%q) = %v, want %v", out, got, want)
		}
	}
	ownHome(t)
	fakeSystemctlAnswering(t, "exit 0", "exit 3")
	shortStopWait(t, 2*time.Second)
	if err := Stop("identity-2"); !errors.Is(err, ErrStopUnknown) || errors.Is(err, ErrStillRunning) {
		t.Fatalf("an empty answer: got %v, want ErrStopUnknown", err)
	}
	const wait = 2 * time.Second
	for name, c := range map[string]struct{ stop, word, says string }{
		"is-active": {"exit 0", "exec /bin/sleep 30", "did not answer within"},
		"stop":      {"exec /bin/sleep 30", "echo inactive", "systemctl stop did not answer within"},
	} {
		t.Run("stalled "+name, func(t *testing.T) {
			ownHome(t)
			fakeSystemctlAnswering(t, c.stop, c.word)
			shortStopWait(t, wait)
			started := time.Now()
			err := Stop("identity-2")
			if took := time.Since(started); took > wait+3*time.Second {
				t.Fatalf("a stalled %s held the stop %s past a %s wait", name, took, wait)
			}
			if !errors.Is(err, ErrStopUnknown) || !strings.Contains(err.Error(), c.says) {
				t.Fatalf("got %v, want ErrStopUnknown saying %q", err, c.says)
			}
		})
	}
}
