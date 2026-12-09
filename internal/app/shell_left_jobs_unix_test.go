//go:build !windows

package app

import (
	"context"
	"fmt"
	"syscall"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/tools"
)

func leaveAJob(t *testing.T, a *App) int {
	t.Helper()
	a.toolReg = tools.NewRegistry(t.TempDir(), nil, tools.Timeouts{})

	t.Cleanup(func() { a.toolReg.EndLeftJobs(0) })
	marker := fmt.Sprintf("aii-left-job-%d", time.Now().UnixNano())
	res, err := a.toolReg.Execute(context.Background(), "shell", map[string]any{"command": `sh -c 'sleep 30; :' ` + marker + ` >/dev/null 2>&1 & echo $!`})
	if err != nil || res.Failed() {
		t.Fatalf("the command that leaves a job: %v %+v", err, res)
	}
	pgid := leftJobGroup(t, res.Output, marker)
	if err := syscall.Kill(-pgid, 0); err != nil {
		t.Fatalf("the job the command left is not running: %v", err)
	}
	return pgid
}

func jobEnded(t *testing.T, pgid int, within time.Duration, when string) {
	t.Helper()
	for deadline := time.Now().Add(within); syscall.Kill(-pgid, 0) != syscall.ESRCH; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the job the shell left running is still running %s after %s", within, when)
		}
	}
}

func TestEnteringSafeEndsWhatTheShellLeftRunning(t *testing.T) {
	a := newBareApp(t, &Config{})
	pgid := leaveAJob(t, a)
	a.enterSafe("test: the record cannot be trusted")
	defer a.resetModeForTest()
	jobEnded(t, pgid, 5*time.Second, "SAFE was entered")
}

func TestAStopOfTheIdentityEndsWhatTheShellLeftRunning(t *testing.T) {
	a := New(defaultConfig())
	pgid := leaveAJob(t, a)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := a.Shutdown(ctx); err != nil {
		t.Fatalf("the stop: %v", err)
	}

	jobEnded(t, pgid, time.Second, "the stop returned")
}
