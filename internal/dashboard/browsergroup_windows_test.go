//go:build windows

package dashboard

import (
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/browsertest"
	"golang.org/x/sys/windows"
)

type browserGroupHooks struct {
	afterCreate  func(pid uint32) error
	beforeResume func(pid uint32) error
	terminateJob func(job windows.Handle) error
	stopTimeout  time.Duration
}

type browserGroup struct {
	exited chan struct{}
	job    *browsertest.WindowsJob
	term   bool
	ended  string
}

func startBrowserGroup(cmd *exec.Cmd) (*browserGroup, error) {
	return startBrowserGroupWithHooks(cmd, browserGroupHooks{})
}

func startBrowserGroupWithHooks(cmd *exec.Cmd, hooks browserGroupHooks) (*browserGroup, error) {
	j, err := browsertest.StartWindowsJobWithHooks(cmd, browsertest.WindowsJobHooks{
		AfterCreate:  hooks.afterCreate,
		BeforeResume: hooks.beforeResume,
		TerminateJob: hooks.terminateJob,
		StopTimeout:  hooks.stopTimeout,
	})
	if err != nil {
		return nil, err
	}
	return &browserGroup{exited: j.Exited(), job: j}, nil
}

func (b *browserGroup) exitStatus() string          { return b.job.ExitStatus() }
func (b *browserGroup) running() bool               { return b.job.Running() }
func (b *browserGroup) checkRunning() (bool, error) { return b.job.CheckRunning() }
func (b *browserGroup) stop() error {
	select {
	case <-b.exited:
		b.ended = endedByItself
	default:
		b.ended = endedByGroupKill
	}
	return b.job.Stop()
}

func isTransientWindowsRemoveErr(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) ||
		errors.Is(err, windows.ERROR_LOCK_VIOLATION) ||
		errors.Is(err, windows.ERROR_ACCESS_DENIED) ||
		errors.Is(err, windows.ERROR_DIR_NOT_EMPTY)
}

func removeBrowserRunDirAll(path string) error {
	return removeBrowserRunDirAllWith(path, os.RemoveAll, time.Sleep, 2*time.Second)
}

func removeBrowserRunDirAllWith(path string, remove func(string) error, sleep func(time.Duration), budget time.Duration) error {
	delay := 20 * time.Millisecond
	var waited time.Duration
	for {
		err := remove(path)
		if err == nil || errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if !isTransientWindowsRemoveErr(err) || waited >= budget {
			return err
		}
		step := delay
		if remaining := budget - waited; step > remaining {
			step = remaining
		}
		sleep(step)
		waited += step
		if delay < 250*time.Millisecond {
			delay *= 2
			if delay > 250*time.Millisecond {
				delay = 250 * time.Millisecond
			}
		}
	}
}

func TestRemoveBrowserRunDirAllRetriesTransientWindowsSharingErrors(t *testing.T) {
	sharingErr := &os.PathError{Op: "unlinkat", Path: `C:\tmp\aiic\sample.tmp`, Err: windows.ERROR_SHARING_VIOLATION}

	t.Run("retries_sharing_violation_until_cleared", func(t *testing.T) {
		var calls, sleeps int
		err := removeBrowserRunDirAllWith(`C:\tmp\aiic`, func(string) error {
			calls++
			if calls < 3 {
				return sharingErr
			}
			return nil
		}, func(time.Duration) { sleeps++ }, 2*time.Second)
		if err != nil {
			t.Fatalf("unexpected error after transient sharing violation cleared: %v", err)
		}
		if calls != 3 || sleeps != 2 {
			t.Fatalf("got calls=%d sleeps=%d, want calls=3 sleeps=2", calls, sleeps)
		}
	})

	t.Run("fails_immediately_on_non_transient_error", func(t *testing.T) {
		var calls, sleeps int
		wantErr := &os.PathError{Op: "unlinkat", Path: `C:\tmp\aiic\bad`, Err: os.ErrInvalid}
		err := removeBrowserRunDirAllWith(`C:\tmp\aiic`, func(string) error {
			calls++
			return wantErr
		}, func(time.Duration) { sleeps++ }, 2*time.Second)
		if !errors.Is(err, os.ErrInvalid) {
			t.Fatalf("got err=%v, want os.ErrInvalid", err)
		}
		if calls != 1 || sleeps != 0 {
			t.Fatalf("non-transient error must not retry: calls=%d sleeps=%d", calls, sleeps)
		}
	})

	t.Run("returns_error_when_sharing_violation_outlives_budget", func(t *testing.T) {
		var calls int
		var totalWait time.Duration
		err := removeBrowserRunDirAllWith(`C:\tmp\aiic`, func(string) error {
			calls++
			return sharingErr
		}, func(d time.Duration) { totalWait += d }, 100*time.Millisecond)
		if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			t.Fatalf("got err=%v, want ERROR_SHARING_VIOLATION", err)
		}
		if totalWait != 100*time.Millisecond || calls < 2 {
			t.Fatalf("got calls=%d totalWait=%v, want calls>=2 totalWait=100ms", calls, totalWait)
		}
	})
}
