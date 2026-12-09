//go:build linux

package tools

import (
	"os/exec"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

func stillRunning(t *testing.T, pid int) bool {
	t.Helper()
	var info unix.Siginfo
	if err := unix.Waitid(unix.P_PID, pid, &info, unix.WEXITED|unix.WNOHANG|unix.WNOWAIT, nil); err != nil {
		t.Fatalf("fixture: %d is not this process's child: %v", pid, err)
	}
	return info.Signo == 0
}

func startKeeperFor(t *testing.T, acts *jobsActs) *keeper {
	t.Helper()
	k, err := acts.start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = k.cmd.Process.Kill()
		_ = k.cmd.Wait()
		_ = k.hold.Close()
	})
	return k
}

func TestTheHolderControlFailsWithoutSignallingAnything(t *testing.T) {
	for _, c := range []struct {
		name, want string
		send       func(log *holderLog, acts *jobsActs, k *keeper, other int)
	}{
		{"signal zero to the keeper", "is not SIGKILL", func(_ *holderLog, acts *jobsActs, k *keeper, _ int) { _ = acts.send(k.n, 0) }},
		{"SIGKILL to another child", "not a keeper this test started", func(_ *holderLog, acts *jobsActs, _ *keeper, other int) { _ = acts.send(other, syscall.SIGKILL) }},
		{"SIGKILL after the keeper's recorded reap", "after its keeper was reaped", func(log *holderLog, acts *jobsActs, k *keeper, _ int) {
			log.reaped(k.n)
			_ = acts.send(k.n, syscall.SIGKILL)
		}},
		{"SIGKILL with no reap after it", "never reaped after it", func(_ *holderLog, acts *jobsActs, k *keeper, _ int) { _ = acts.send(k.n, syscall.SIGKILL) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			log, acts := holderCheckingSender(t)
			k := startKeeperFor(t, acts)
			other := exec.Command("sleep", "30")
			other.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			if err := other.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				_ = other.Process.Kill()
				_ = other.Wait()
			})
			c.send(log, acts, k, other.Process.Pid)
			if p := strings.Join(log.problems(false), "; "); !strings.Contains(p, c.want) {
				t.Fatalf("CONTROL self-test: the control did not fail with %q: %q", c.want, p)
			}
			if !stillRunning(t, k.n) || !stillRunning(t, other.Process.Pid) {
				t.Fatal("CONTROL self-test: a process was signalled while the control failed")
			}
		})
	}
}
