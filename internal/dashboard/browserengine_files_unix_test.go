//go:build !windows

package dashboard

import (
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/browsertest"
)

const browserFiles = browsertest.OpenFiles

func mustSh(t *testing.T) string {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh to stand in for a browser")
	}
	return sh
}

func TestABrowserInheritsEnoughOpenFiles(t *testing.T) {
	if os.Getenv("AII_RIG_FILES_CHILD") == "silent" {
		browserBudget = 300 * time.Millisecond
		rec := &runRecorder{failureRecorder: failureRecorder{TB: t}}
		stand := browserEngine{name: "stands-in", args: func(string, string) []string { return standInArgs("sleep") }}
		done := make(chan struct{})
		go func() {
			defer close(done)
			runServerInOneEngine(rec, stand, os.Args[0], "http://127.0.0.1:1/", make(chan string), 0, 0, 0)
		}()
		<-done
		fmt.Printf("IT SAID %s\n", rec.failed)
		return
	}
	if os.Getenv("AII_RIG_FILES_CHILD") != "" {
		out := filepath.Join(t.TempDir(), "limit")
		results := make(chan string, 1)
		stand := browserEngine{
			name: "stands-in",
			args: func(string, string) []string {
				return []string{"-c", `ulimit -n > "$0.part"; mv "$0.part" "$0"; sleep 60`, out}
			},
		}
		go func() {
			for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
				if _, err := os.Stat(out); err == nil {
					break
				}
			}
			results <- "OK"
		}()
		runServerInOneEngine(t, stand, mustSh(t), "http://127.0.0.1:1/", results, 0, 0, 0)
		raw, err := os.ReadFile(out)
		if err != nil {
			t.Fatalf("the stand-in said nothing: %v", err)
		}
		fmt.Printf("A BROWSER HOLDS %s\n", strings.TrimSpace(string(raw)))
		return
	}
	var limit syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &limit); err != nil {
		t.Fatal(err)
	}
	holds := func(t *testing.T, soft uint64) uint64 {
		t.Helper()
		child := exec.Command(mustSh(t), "-c", fmt.Sprintf(`ulimit -S -n %d && exec "$0" -test.run='^TestABrowserInheritsEnoughOpenFiles$' -test.count=1`, soft), os.Args[0])
		child.Env = append(os.Environ(), "AII_RIG_FILES_CHILD=1")
		out, err := child.CombinedOutput()
		if err != nil {
			t.Fatalf("the child under %d: %v\n%s", soft, err, out)
		}
		said := regexp.MustCompile(`A BROWSER HOLDS (\S+)`).FindSubmatch(out)
		if said == nil {
			t.Fatalf("the child under %d said nothing:\n%s", soft, out)
		}
		if string(said[1]) == "unlimited" {
			return math.MaxUint64
		}
		got, err := strconv.ParseUint(string(said[1]), 10, 64)
		if err != nil {
			t.Fatalf("the child under %d said %q", soft, said[1])
		}
		return got
	}
	t.Run("a low limit is raised to the floor", func(t *testing.T) {
		low := min(1024, limit.Max)
		if got, want := holds(t, low), min(browserFiles, limit.Max); got < want {
			t.Fatalf("under a shell's %d a browser may hold %d open files; the rig means at least %d", low, got, want)
		}
	})
	t.Run("a floor it cannot reach is said", func(t *testing.T) {
		hard := min(2048, limit.Max)
		child := exec.Command(mustSh(t), "-c", fmt.Sprintf(`ulimit -n %d && exec "$0" -test.run='^TestABrowserInheritsEnoughOpenFiles$' -test.count=1`, hard), os.Args[0])
		child.Env = append(os.Environ(), "AII_RIG_FILES_CHILD=silent")
		out, err := child.CombinedOutput()
		if err != nil {
			t.Fatalf("the child: %v\n%s", err, out)
		}
		if want := fmt.Sprintf("a browser may hold only %d open files", hard); !strings.Contains(string(out), want) {
			t.Fatalf("a silent page under a hard limit of %d does not say so:\n%s", hard, out)
		}
	})
	t.Run("a higher limit is not lowered", func(t *testing.T) {
		const high = 200_000
		if limit.Max < high {
			t.Skipf("the hard limit here is %d", limit.Max)
		}
		if got := holds(t, high); got < high {
			t.Fatalf("under %d a browser may hold only %d open files", high, got)
		}
	})
}
