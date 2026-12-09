//go:build !windows

package app

import (
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/browsertest"
)

// startJourneyBrowser starts a journey's browser in an anchored process group
// (the same owned-group lifetime the dashboard rig uses, preventing PGID reuse
// on early exit), holding at least browsertest.OpenFiles open files.
func startJourneyBrowser(t *testing.T, cmd *exec.Cmd) (<-chan struct{}, func() bool, func() error, error) {
	t.Helper()
	if why := browsertest.RaiseOpenFiles(); why != "" {
		t.Log(why)
	}
	g, err := browsertest.StartUnixGroup(cmd)
	if err != nil {
		return nil, nil, nil, err
	}
	return g.Exited(), g.Running, g.Stop, nil
}

func journeyBrowserEnv(_ *testing.T, _ string) []string {
	return append(os.Environ(), "DBUS_SESSION_BUS_ADDRESS=disabled:")
}

// journeyFilesOutEnv names, to a child this test runs of its binary, the file
// its stand-in browser writes the limit it inherited to.
const journeyFilesOutEnv = "AII_APP_JOURNEY_FILES_OUT"

// A journey's browser may hold at least the floor of open files under a shell's
// low limit, and a higher limit is not lowered. The test runs its own binary
// under a set soft limit; the child starts a stand-in browser the way
// openInChrome starts Chrome, and the stand-in writes the limit it inherited.
func TestAJourneyBrowserInheritsEnoughOpenFiles(t *testing.T) {
	if out := os.Getenv(journeyFilesOutEnv); out != "" {
		stand := exec.Command("/bin/sh", "-c", `ulimit -n > "$0.part" && mv "$0.part" "$0"`, out)
		g, err := browsertest.StartUnixGroup(stand)
		if err != nil {
			t.Fatalf("the stand-in browser: %v", err)
		}
		waitErr := g.WaitErr()
		stopErr := g.Stop()
		if waitErr != nil {
			t.Fatalf("the stand-in browser: %v", waitErr)
		}
		if stopErr != nil {
			t.Fatalf("the stand-in browser cleanup: %v", stopErr)
		}
		return
	}
	var limit syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &limit); err != nil {
		t.Fatal(err)
	}
	holds := func(t *testing.T, soft uint64) uint64 {
		t.Helper()
		out := filepath.Join(t.TempDir(), "limit")
		child := exec.Command("/bin/sh", "-c", fmt.Sprintf(`ulimit -S -n %d && exec "$0" -test.run='^TestAJourneyBrowserInheritsEnoughOpenFiles$' -test.count=1`, soft), os.Args[0])
		child.Env = append(os.Environ(), journeyFilesOutEnv+"="+out)
		said, err := child.CombinedOutput()
		if err != nil {
			t.Fatalf("the child under %d: %v\n%s", soft, err, said)
		}
		raw, err := os.ReadFile(out)
		if err != nil {
			t.Fatalf("the stand-in under %d wrote nothing: %v\n%s", soft, err, said)
		}
		got := strings.TrimSpace(string(raw))
		if got == "unlimited" {
			return math.MaxUint64
		}
		n, err := strconv.ParseUint(got, 10, 64)
		if err != nil {
			t.Fatalf("the stand-in under %d wrote %q", soft, got)
		}
		return n
	}
	t.Run("a low limit is raised to the floor", func(t *testing.T) {
		low := min(1024, limit.Max)
		if got, want := holds(t, low), min(browsertest.OpenFiles, limit.Max); got < want {
			t.Fatalf("under a shell's %d a journey's browser may hold %d open files; a journey means at least %d", low, got, want)
		}
	})
	t.Run("a higher limit is not lowered", func(t *testing.T) {
		const high = 200_000
		if limit.Max < high {
			t.Skipf("the hard limit here is %d", limit.Max)
		}
		if got := holds(t, high); got < high {
			t.Fatalf("under %d a journey's browser may hold only %d open files", high, got)
		}
	})
}
