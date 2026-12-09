//go:build !windows

package tools

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestShellTimeoutKillsProcessTree(t *testing.T) {
	st := &ShellTool{timeout: 400 * time.Millisecond, sandbox: t.TempDir()}
	t.Cleanup(func() { _, _ = st.left.end(0) })

	start := time.Now()
	res, err := st.Execute(context.Background(), map[string]any{
		"command": `sleep 60 & echo child:$!; wait`,
	})
	if err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(start)
	if elapsed > 5*time.Second {
		t.Fatalf("Run held for %s — the orphan still owns the ceiling", elapsed)
	}
	if !strings.Contains(res.Output, "timed out after") {
		t.Fatalf("expected the timeout report, got: %q", res.Output)
	}

	// The child must be DEAD, not just disowned.
	for _, line := range strings.Split(res.Output, "\n") {
		if strings.HasPrefix(line, "child:") {
			pid, perr := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "child:")))
			if perr != nil {
				t.Fatalf("could not parse child pid from %q", line)
			}
			// A number not above 1 cannot be this test's child (0 and -1
			// name a group or every process to a signal call, 1 is the
			// system's first process): it fails here, before any signal
			// call.
			if pid <= 1 {
				t.Fatalf("the shell gave the child the number %d, which cannot be this test's child", pid)
			}
			// Gone is the passing grade (shellProcess finds it by the
			// number the shell gave it). One grace beat for the kernel to
			// reap. Nothing is signalled by that number: nothing shows the
			// process it names is still the test's, so a child that
			// survives fails the test and ends by itself (sleep 60).
			deadline := time.Now().Add(2 * time.Second)
			for {
				_, alive := shellProcess(t, st, pid)
				if !alive {
					return
				}
				if time.Now().After(deadline) {
					t.Fatalf("child %d survived the ceiling", pid)
				}
				time.Sleep(50 * time.Millisecond)
			}
		}
	}
	t.Fatalf("child pid line missing from output: %q", res.Output)
}

func TestShellDialectIsDeclaredUnix(t *testing.T) {
	st := &ShellTool{}
	if !strings.Contains(st.Description(), "bash") {
		t.Fatalf("unix shell tool does not declare its dialect: %q", st.Description())
	}
}
