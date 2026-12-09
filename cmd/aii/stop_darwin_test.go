//go:build darwin && !ios

package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/install"
)

func TestStopOnAnAgentWithNoProcessSucceeds(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SUDO_USER", "")
	// Stop acts on the account's own launchd labels: the home is taken
	// for the account's (install.OwnAccount).
	t.Cleanup(install.AccountHomeForTest(home))
	if err := os.MkdirAll(filepath.Join(home, install.Dir, "identity-90"), 0o700); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	fake := "#!/bin/sh\necho 'No process to signal.'\nexit 3\n"
	if err := os.WriteFile(filepath.Join(bin, "launchctl"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	// PATH is only the fake: the real launchctl is in /bin, and a fake that
	// went missing must not let this signal the operator's own agents.
	t.Setenv("PATH", bin)
	if code := runStop([]string{"identity-90"}, io.Discard, io.Discard); code != 0 {
		t.Fatalf("stopping a stopped identity exits %d, want 0", code)
	}
}

// AII STOP SAYS STOPPED ONLY WHEN THE IDENTITY IS GONE.
// launchctl kill returns once the signal is sent; while launchd still shows
// the process at the end of -wait, aii stop says the stop was asked and the
// identity still runs, and exits 1.
func TestStopSaysStillRunningRatherThanStopped(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SUDO_USER", "")
	t.Cleanup(install.AccountHomeForTest(home))
	if err := os.MkdirAll(filepath.Join(home, install.Dir, "identity-90"), 0o700); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	fake := "#!/bin/sh\ncase \"$1\" in\nkill) exit 0 ;;\nprint) printf '\\tstate = running\\n\\tpid = 4242\\n'; exit 0 ;;\nesac\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "launchctl"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	prev := install.StopWait
	t.Cleanup(func() { install.StopWait = prev })
	var stdout, stderr strings.Builder
	code := runStop([]string{"-wait", "2s", "identity-90"}, &stdout, &stderr)
	// A look still under way when the wait ends is cut, and the stop says the
	// last answer showed it running: the other honest ending.
	said := strings.Contains(stderr.String(), "to stop; it was still running: launchd showed a process") || strings.Contains(stderr.String(), "showed it running")
	if code != 1 || strings.Contains(stdout.String(), "Stopped") || !said {
		t.Fatalf("exit %d, stdout %q, stderr %q: want 1, no Stopped, and still running said", code, stdout.String(), stderr.String())
	}
}

// AII STOP SAYS NOT KNOWN WHERE LAUNCHD'S ANSWER SHOWS NEITHER. An
// answer that shows neither a process nor none is never said as Stopped:
// aii stop says the stop was asked and that whether it stopped is not
// known, with what the answer showed, and exits 1.
func TestStopSaysNotKnownRatherThanStopped(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SUDO_USER", "")
	t.Cleanup(install.AccountHomeForTest(home))
	if err := os.MkdirAll(filepath.Join(home, install.Dir, "identity-90"), 0o700); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	fake := "#!/bin/sh\ncase \"$1\" in\nkill) exit 0 ;;\nprint) exit 0 ;;\nesac\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "launchctl"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	prev := install.StopWait
	t.Cleanup(func() { install.StopWait = prev })
	var stdout, stderr strings.Builder
	code := runStop([]string{"-wait", "2s", "identity-90"}, &stdout, &stderr)
	if code != 1 || strings.Contains(stdout.String(), "Stopped") ||
		!strings.Contains(stderr.String(), "to stop, but whether it stopped is not known") || !strings.Contains(stderr.String(), "neither a process nor none") {
		t.Fatalf("exit %d, stdout %q, stderr %q: want 1, no Stopped, and not known said with what launchd showed", code, stdout.String(), stderr.String())
	}
}

// A REQUEST THAT DID NOT ANSWER IS NOT SAID AS ASKED. Where
// launchctl kill itself does not answer within the wait, the signal may never
// have reached launchd: aii stop says whether it was asked is not known, and
// never "Asked", and exits 1.
func TestStopSaysNotAskedWhereTheRequestDidNotAnswer(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SUDO_USER", "")
	t.Cleanup(install.AccountHomeForTest(home))
	if err := os.MkdirAll(filepath.Join(home, install.Dir, "identity-90"), 0o700); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	fake := "#!/bin/sh\ncase \"$1\" in\nkill) exec /bin/sleep 30 ;;\nprint) exit 0 ;;\nesac\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "launchctl"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	prev := install.StopWait
	t.Cleanup(func() { install.StopWait = prev })
	var stdout, stderr strings.Builder
	code := runStop([]string{"-wait", "2s", "identity-90"}, &stdout, &stderr)
	if code != 1 || strings.Contains(stdout.String(), "Stopped") || strings.Contains(stderr.String(), "Asked") ||
		!strings.Contains(stderr.String(), "was asked to stop is not known: launchctl kill did not answer within 2s") {
		t.Fatalf("exit %d, stdout %q, stderr %q: want 1, neither Stopped nor Asked, and not known whether asked", code, stdout.String(), stderr.String())
	}
}
