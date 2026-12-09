//go:build darwin || linux

package tools

import (
	"runtime"
	"syscall"
	"testing"
	"time"
)

func TestAKillToAGroupWhoseOnlyMemberHasExitedIsRefusedOnlyOnTheMac(t *testing.T) {
	k, err := startKeeperOS()
	if err != nil {
		t.Fatal(err)
	}
	reaped := false
	t.Cleanup(func() {
		if !reaped {
			_ = k.cmd.Process.Kill()
			reapKeeperOS(k)
		}
	})
	if err := k.cmd.Process.Kill(); err != nil {
		t.Fatalf("the keeper's own handle: %v", err)
	}
	for deadline := time.Now().Add(5 * time.Second); !keeperHasExited(k.n); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("CONTROL exited-group: the keeper %d has not exited five seconds after its kill", k.n)
		}
	}
	got := sendGroupOS(k.n, syscall.SIGKILL)
	var want error
	if runtime.GOOS == "darwin" {
		want = syscall.EPERM
	}
	reapKeeperOS(k)
	reaped = true
	if got != want {
		t.Fatalf("CONTROL exited-group: a KILL to a group whose only member has exited answered %v on %s, want %v", got, runtime.GOOS, want)
	}
}
