//go:build linux && !android

package supervisor

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const sandboxScript = `/bin/sleep 60 </dev/null >/dev/null 2>&1 & echo $! > "$PIDFILE"; echo "{ \"child-pid\": $! }" >&3; exec /bin/sleep 60`

func sandboxSpec(t *testing.T, id string) (Spec, string) {
	t.Helper()
	pidfile := filepath.Join(t.TempDir(), "pid1")
	return Spec{PluginID: id, Argv: []string{"/bin/sh", "-c", sandboxScript}, Env: []string{"PIDFILE=" + pidfile},
		ArgvContainment: Containment{StatusRecord: true}}, pidfile
}

func losingKills(t *testing.T) (deliver func()) {
	t.Helper()
	lose := true
	sandboxSignal = func(fd int, sig unix.Signal, info *unix.Siginfo, flags int) error {
		if lose {
			return nil
		}
		return unix.PidfdSendSignal(fd, sig, info, flags)
	}
	grace := closeGraceKill
	closeGraceKill = 300 * time.Millisecond
	t.Cleanup(func() { sandboxSignal, closeGraceKill = unix.PidfdSendSignal, grace })
	return func() { lose = false }
}

func runningPid1(t *testing.T, pidfile string) int {
	t.Helper()
	b, err := os.ReadFile(pidfile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 0 {
		t.Fatalf("the stand-in wrote no pid 1: %q", b)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	if serr := syscall.Kill(pid, 0); serr != nil {
		t.Fatalf("the pid 1 a pending retirement names is not running: %v", serr)
	}
	return pid
}

func gone(t *testing.T, pid int) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the sandbox's pid 1, %d, is still there after its retirement was finished", pid)
		}
	}
}

type countingCloser struct{ closed int }

func (c *countingCloser) Close() error { c.closed++; return nil }

func TestARefusedStartsLateRetirementIsFinishedByItsOwner(t *testing.T) {
	deliver := losingKills(t)
	spec, pidfile := sandboxSpec(t, "org.example.late-refused")
	spec.ReadyMark, spec.ReadyTimeout = "never-ready", 300*time.Millisecond
	_, err := Start(spec, nil)
	var cleanup *ContainmentCleanupError
	if !errors.As(err, &cleanup) {
		t.Fatalf("a start refused with its sandbox still running was not the pending clean-up error: %v", err)
	}
	if cleanup.Retry == nil {
		t.Fatal("a pending retirement was handed to its caller with no way to finish it")
	}
	pid := runningPid1(t, pidfile)
	deliver()
	if err := cleanup.Retry(); err != nil {
		t.Fatalf("the retirement, possible now, was not finished: %v", err)
	}
	gone(t, pid)
	if err := cleanup.Retry(); err != nil {
		t.Fatalf("a finished retirement asked again did not answer clean: %v", err)
	}
}

func TestAPublishedChildsLateRetirementIsFinishedByALaterClose(t *testing.T) {
	deliver := losingKills(t)
	artifact := &countingCloser{}
	spec, pidfile := sandboxSpec(t, "org.example.late-closed")
	spec.StopGrace, spec.Artifact = 200*time.Millisecond, artifact
	s, err := Start(spec, nil)
	if err != nil {
		t.Fatal(err)
	}
	first := s.Close()
	var cleanup *ContainmentCleanupError
	if !errors.As(first, &cleanup) {
		t.Fatalf("a close with its sandbox still running did not answer pending: %v", first)
	}
	if artifact.closed != 0 {
		t.Fatal("the artifact was released with its retirement pending")
	}
	pid := runningPid1(t, pidfile)
	deliver()
	if err := s.Close(); err != nil {
		t.Fatalf("a later close, the retirement possible now, did not finish it: %v", err)
	}
	gone(t, pid)
	if artifact.closed != 1 {
		t.Fatalf("the artifact was released %d times, not once, when the retirement was finished", artifact.closed)
	}
	if err := s.Close(); err != nil || artifact.closed != 1 {
		t.Fatalf("a close after the finish did not answer clean once: %v, released %d times", err, artifact.closed)
	}
	if state, _ := s.State(); state != StateStopped || s.Pid() != 0 {
		t.Fatalf("the plugin was restarted after its retirement was finished: state %v pid %d", state, s.Pid())
	}
}

func TestAStartRefusedBeforePublicationFinishesItsRetirementLate(t *testing.T) {
	deliver := losingKills(t)
	applyLimit = func(int, uint64) (string, error) { return "", errors.New("the envelope was refused") }
	t.Cleanup(func() { applyLimit = applyAddressSpaceLimit })
	spec, pidfile := sandboxSpec(t, "org.example.late-unpublished")
	spec.RLimitASBytes = 1 << 30
	_, err := Start(spec, nil)
	var cleanup *ContainmentCleanupError
	if !errors.As(err, &cleanup) || cleanup.Retry == nil {
		t.Fatalf("a start refused before publication with its sandbox running was not a pending clean-up error with an owner: %v", err)
	}
	pid := runningPid1(t, pidfile)
	deliver()
	start := time.Now()
	if err := cleanup.Retry(); err != nil {
		t.Fatalf("the retirement, possible now, was not finished: %v", err)
	}
	if took := time.Since(start); took > closeGraceKill+time.Second {
		t.Fatalf("the retry waited %s for a reaper that never ran", took)
	}
	gone(t, pid)
}

func TestAFinishedRetirementSurvivesTheReapersLateStore(t *testing.T) {
	deliver := losingKills(t)
	artifact := &countingCloser{}
	spec, pidfile := sandboxSpec(t, "org.example.late-store")
	spec.StopGrace, spec.Artifact = 200*time.Millisecond, artifact
	woken, release, stored := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	let := func() { releaseOnce.Do(func() { close(release) }) }
	testHookExitedClosed = func(id string) {
		if id == spec.PluginID {
			close(woken)
			<-release
		}
	}
	testHookReapStored = func(id string) {
		if id == spec.PluginID {
			close(stored)
		}
	}
	t.Cleanup(func() { let(); testHookExitedClosed, testHookReapStored = nil, nil })
	s, err := Start(spec, nil)
	if err != nil {
		t.Fatal(err)
	}
	pid := runningPid1(t, pidfile)
	first := make(chan error, 1)
	go func() { first <- s.Close() }()
	<-woken
	if err := <-first; err == nil {
		t.Fatal("the first close answered clean with the sandbox still running")
	}
	deliver()
	if err := s.Close(); err != nil {
		t.Fatalf("a close with the reaper held did not finish the retirement: %v", err)
	}
	gone(t, pid)
	let()
	select {
	case <-stored:
	case <-time.After(5 * time.Second):
		t.Fatal("the reaper did not reach its store within 5 s of being let go")
	}
	if err := s.Close(); err != nil {
		t.Fatalf("after the reaper's store a finished retirement answered pending again: %v", err)
	}
	if artifact.closed != 1 {
		t.Fatalf("the artifact was released %d times, not once", artifact.closed)
	}
}
