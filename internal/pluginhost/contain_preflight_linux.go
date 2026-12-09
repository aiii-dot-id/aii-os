//go:build linux || android

package pluginhost

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/aiii-dot-id/aii-os/internal/oswall"
	"github.com/aiii-dot-id/aii-os/internal/supervisor"
)

type ContainmentUnavailableError struct {
	Mechanism string

	Observed string

	Remedy string
}

func (e *ContainmentUnavailableError) Error() string {
	msg := "pluginhost: " + e.Mechanism + " is installed but cannot build a sandbox on this host, so native T3 plugins are not run (they are never run uncontained)"
	if e.Observed != "" {
		msg += ": " + e.Observed
	}
	if e.Remedy != "" {
		msg += "\n" + e.Remedy
	}
	return msg
}

var bwrapProfileRemedy = oswall.ProfileRemedy("the plugin")

var namespaceProven atomic.Bool

func checkNamespace(ctx context.Context, bwrap string, wait time.Duration) error {
	if namespaceProven.Load() {
		return nil
	}
	truth := "/bin/true"
	if _, err := os.Stat(truth); err != nil {
		truth = "/usr/bin/true"
		if _, err := os.Stat(truth); err != nil {
			return nil
		}
	}
	probe, cancel := context.WithTimeout(ctx, wait)
	defer cancel()

	var out []byte
	var err error
	left := ""
	for attempt := 0; attempt < supervisor.ContainmentBuildAttempts && probe.Err() == nil; attempt++ {
		var unended error
		out, unended, err = runProbe(probe, bwrap, truth)
		if unended != nil {
			left = fmt.Sprintf("; the probe's process group could not be ended (%v), so a process it started may still be running", unended)
		}
		if err == nil && left == "" {
			namespaceProven.Store(true)
			return nil
		}
		if err == nil {

			return fmt.Errorf("pluginhost: containment preflight: %s", strings.TrimPrefix(left, "; "))
		}
	}

	if cerr := ctx.Err(); cerr != nil {
		return fmt.Errorf("pluginhost: containment preflight interrupted%s: %w", left, cerr)
	}
	if probe.Err() != nil {
		return &ContainmentUnavailableError{Mechanism: "bubblewrap",
			Observed: fmt.Sprintf("the probe did not finish within %s, so whether a sandbox can be built here could not be decided%s", wait, left)}
	}
	if left != "" {
		return &ContainmentUnavailableError{Mechanism: "bubblewrap", Observed: strings.TrimPrefix(left, "; ")}
	}
	return classifyContainmentFailure(strings.TrimSpace(string(out)), oswall.UsernsRestricted())
}

var (
	probeKill   = unix.Kill
	probeWaitid = unix.Waitid
)

const probeEndWait = 2 * time.Second

func runProbe(ctx context.Context, bwrap, truth string) (out []byte, unended, err error) {

	kill, waitid := probeKill, probeWaitid
	f, err := os.CreateTemp("", "aii-containment-probe-")
	if err != nil {
		return nil, nil, err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	cmd := exec.Command(bwrap, "--unshare-all", "--ro-bind", "/", "/", "--proc", "/proc", truth)
	cmd.Stdout, cmd.Stderr = f, f
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	pid := cmd.Process.Pid
	exited := make(chan error, 1)
	go func() {
		var info unix.Siginfo
		for {

			if err := waitid(unix.P_PID, pid, &info, unix.WEXITED|unix.WNOWAIT, nil); err != unix.EINTR {
				exited <- err
				return
			}
		}
	}()
	end := func() {
		if kerr := kill(-pid, unix.SIGKILL); kerr != nil && !errors.Is(kerr, unix.ESRCH) && unended == nil {
			unended = kerr
		}
	}
	var seen error
	observed := false
	select {
	case seen = <-exited:
		observed = true
	case <-ctx.Done():
		select {
		case seen = <-exited:
			observed = true
		default:
			end()
			select {
			case seen = <-exited:
				observed = true
			case <-time.After(probeEndWait):
			}
		}
	}
	switch {
	case !observed:

		go func() { <-exited; _ = cmd.Wait() }()
		if unended == nil {
			unended = fmt.Errorf("the probe had not exited %s after its SIGKILL", probeEndWait)
		}
		return nil, unended, ctx.Err()
	case seen != nil:

		go func() { _ = cmd.Wait() }()
		if unended == nil {
			unended = fmt.Errorf("its exit could not be observed: %w", seen)
		}
		return nil, unended, seen
	}
	end()
	err = cmd.Wait()
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if _, serr := f.Seek(0, io.SeekStart); serr == nil {
		out, _ = io.ReadAll(io.LimitReader(f, 64<<10))
	}
	return out, unended, err
}

func classifyContainmentFailure(observed string, restricted bool) *ContainmentUnavailableError {
	out := &ContainmentUnavailableError{Mechanism: "bubblewrap", Observed: observed}
	if observed == "" {
		out.Observed = "the probe failed without saying why"
	}

	if restricted && oswall.UsernsDenial(observed) {
		out.Remedy = bwrapProfileRemedy
	}
	return out
}
