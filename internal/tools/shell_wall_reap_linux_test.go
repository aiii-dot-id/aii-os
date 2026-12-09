//go:build linux && !android

package tools

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"golang.org/x/sys/unix"
)

type sent struct {
	pgid      int
	sig       syscall.Signal
	afterReap bool
}

type watched struct {
	h      *holder
	mu     sync.Mutex
	sent   []sent
	reaped bool
	late   int

	hold chan struct{}
}

func (w *watched) signals() []sent {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]sent(nil), w.sent...)
}

func watchedHolder(t *testing.T, observe func(int) error, lateStop, endsLeader bool) *watched {
	return watchedHolderFailing(t, observe, lateStop, endsLeader, nil)
}

func watchedHolderFailing(t *testing.T, observe func(int) error, lateStop, endsLeader bool, killErr error) *watched {
	t.Helper()
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { inR.Close() })
	cmd := exec.Command("sleep", "30")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		inW.Close()
		t.Skipf("no child can be started here: %v", err)
	}
	w := &watched{}
	w.h = &holder{cmd: cmd, input: inW, exited: make(chan struct{})}
	w.h.seams = &holderSeams{
		observe: observe,
		reaped: func() {
			w.mu.Lock()
			w.reaped = true
			if lateStop {
				w.late++
			}
			hold := w.hold
			w.mu.Unlock()
			if hold != nil {
				hold <- struct{}{}
				<-hold
			}
			if lateStop {
				w.h.stop()
			}
		},
		kill: func(pgid int, sig syscall.Signal) error {
			w.mu.Lock()
			w.sent = append(w.sent, sent{pgid, sig, w.reaped})
			w.mu.Unlock()
			if endsLeader {
				return cmd.Process.Kill()
			}
			return killErr
		},
		leader: func() error {
			if killErr != nil && !endsLeader {
				return killErr
			}
			return cmd.Process.Kill()
		},
	}
	go w.h.wait(make(chan error, 1))
	return w
}

func exitedWithin(t *testing.T, w *watched, what string) {
	t.Helper()
	select {
	case <-w.h.exited:
	case <-time.After(10 * time.Second):
		_ = w.h.cmd.Process.Kill()
		<-w.h.exited
		t.Fatalf("%s: THE HOLDER WAS LEFT RUNNING", what)
	}
}

func TestAStopAfterTheReapSignalsNoGroup(t *testing.T) {
	w := watchedHolder(t, nil, true, false)
	if err := w.h.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	exitedWithin(t, w, "a leader that ended on its own")
	if w.late != 1 {
		t.Fatalf("the late stop ran %d times, want once", w.late)
	}
	if got := w.signals(); len(got) != 0 {
		t.Errorf("THE GROUP WAS SIGNALLED AFTER ITS LEADER WAS REAPED: %+v", got)
	}
}

func TestAStopWhileTheLeaderLivesSignalsItsGroupOnce(t *testing.T) {
	w := watchedHolder(t, nil, false, false)
	w.h.stop()
	exitedWithin(t, w, "a stopped holder")
	got := w.signals()
	if len(got) != 1 || got[0].pgid != w.h.cmd.Process.Pid || got[0].sig != syscall.SIGKILL || got[0].afterReap {
		t.Errorf("a stop while the leader lives signalled %+v; want one SIGKILL to group %d before the reap", got, w.h.cmd.Process.Pid)
	}
}

func TestAnExitThatCannotBeObservedEndsTheGroupBeforeTheReap(t *testing.T) {
	w := watchedHolder(t, func(int) error { return unix.ENOSYS }, false, true)
	select {
	case <-w.h.exited:
	case <-time.After(10 * time.Second):
		_ = w.h.cmd.Process.Kill()
		<-w.h.exited
		t.Fatal("AN EXIT THAT COULD NOT BE OBSERVED LEFT THE GROUP RUNNING")
	}
	w.h.stop()
	got := w.signals()
	if len(got) != 1 || got[0].pgid != w.h.cmd.Process.Pid || got[0].sig != syscall.SIGKILL || got[0].afterReap {
		t.Errorf("an unobserved exit: signals %+v; want one SIGKILL to group %d before the reap, and none after", got, w.h.cmd.Process.Pid)
	}
}

func untilReaping(t *testing.T, w *watched) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		w.h.mu.Lock()
		r := w.h.reaping
		w.h.mu.Unlock()
		if r {
			return
		}
	}
	t.Fatal("the waiter never marked reaping")
}

func endOwn(t *testing.T, w *watched) {
	t.Helper()
	_ = w.h.cmd.Process.Kill()
	exitedWithin(t, w, "the test's own child")
}

func TestAnObservationWithNoChildSignalsNoGroup(t *testing.T) {
	log := logsink.CaptureForTest(t)
	w := watchedHolder(t, func(int) error { return unix.ECHILD }, false, false)
	untilReaping(t, w)
	if got := w.signals(); len(got) != 0 {
		t.Errorf("A NUMBER THAT IS NO CHILD OF THIS PROCESS WAS SIGNALLED AS A GROUP: %+v", got)
	}
	w.h.mu.Lock()
	unwatched := w.h.unwatched
	w.h.mu.Unlock()
	if !errors.Is(unwatched, unix.ECHILD) && (unwatched == nil || !strings.Contains(unwatched.Error(), "not signalled")) {
		t.Errorf("the waiter does not say it could not watch the first process: %v", unwatched)
	}
	endOwn(t, w)
	w.h.stop()
	if got := w.signals(); len(got) != 0 {
		t.Errorf("a stop after the lost child signalled a group: %+v", got)
	}
	if !logLine(log.String(), "shell.error: ", "not signalled") {
		t.Errorf("the host log does not say, as shell.error, that the first process could not be watched and its group is not signalled: %s", log.String())
	}
}

func logLine(text string, parts ...string) bool {
	for _, line := range strings.Split(text, "\n") {
		all := true
		for _, p := range parts {
			all = all && strings.Contains(line, p)
		}
		if all {
			return true
		}
	}
	return false
}

func untilLogged(t *testing.T, log *logsink.Capture, parts ...string) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if logLine(log.String(), parts...) {
			return
		}
	}
	t.Fatalf("the host log never said %q: %s", parts, log.String())
}

func TestAFailedGroupSignalIsNeverReportedAsCleanup(t *testing.T) {
	log := logsink.CaptureForTest(t)
	w := watchedHolderFailing(t, func(int) error { return unix.ENOSYS }, false, false, unix.EPERM)
	untilLogged(t, log, "shell.error: ", "ending its process group failed")
	if got := w.signals(); len(got) != 1 || got[0].pgid != w.h.cmd.Process.Pid || got[0].afterReap {
		t.Errorf("the group's ending was tried %+v; want once, to its own group, before the reap", got)
	}
	w.h.mu.Lock()
	unwatched := w.h.unwatched
	w.h.mu.Unlock()
	if unwatched == nil || !strings.Contains(unwatched.Error(), "failed") || strings.Contains(unwatched.Error(), "was ended") {
		t.Errorf("A FAILED GROUP SIGNAL IS REPORTED AS CLEANUP, OR NOT AT ALL: %v", unwatched)
	}
	if strings.Contains(log.String(), "was ended") {
		t.Errorf("the host log reports the failed ending as cleanup: %s", log.String())
	}
	endOwn(t, w)
}

func TestAnUnwatchedHolderIsNeitherAdmittedNorReused(t *testing.T) {
	log := logsink.CaptureForTest(t)
	w := watchedHolderFailing(t, func(int) error { return unix.ENOSYS }, false, false, unix.EPERM)
	untilLogged(t, log, "shell.error: ", "ending its process group failed")
	if err := w.h.cmd.Process.Signal(syscall.Signal(0)); err != nil {
		t.Fatalf("rig: the leader is not alive: %v", err)
	}
	if w.h.alive() {
		t.Error("AN UNWATCHED HOLDER IS TAKEN AS ALIVE, SO ACQUIRE WOULD REUSE IT")
	}
	if err := w.h.admitted(); err == nil || !strings.Contains(err.Error(), "could not be watched") {
		t.Errorf("AN UNWATCHED HOLDER IS ADMITTED, or refused without the waiter's words: %v", err)
	}
	start := time.Now()
	if w.h.endWithin(200 * time.Millisecond) {
		t.Error("an unwatched holder whose group could not be ended is said to have ended")
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("ending it within 200ms took %s", took)
	}
	endOwn(t, w)
}

func TestAHolderWhoseExitWasSeenIsNeitherAliveNorAdmitted(t *testing.T) {
	w := watchedHolder(t, nil, false, false)
	hold := make(chan struct{})
	w.mu.Lock()
	w.hold = hold
	w.mu.Unlock()
	if err := w.h.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-hold:
	case <-time.After(10 * time.Second):
		t.Fatal("rig: the waiter never reached its reap callback")
	}
	alive := w.h.alive()
	admitted := w.h.admitted()
	hold <- struct{}{}
	exitedWithin(t, w, "a leader whose exit was seen")
	if alive {
		t.Error("A HOLDER WHOSE EXIT WAS SEEN IS TAKEN AS ALIVE, SO ACQUIRE WOULD REUSE IT")
	}
	if admitted == nil || !strings.Contains(admitted.Error(), "it ended as it was entered") {
		t.Errorf("A HOLDER WHOSE EXIT WAS SEEN IS ADMITTED, or refused in other words: %v", admitted)
	}
}

func TestAProbeWhoseHolderCouldNotBeWatchedSaysSo(t *testing.T) {
	log := logsink.CaptureForTest(t)
	w := watchedHolder(t, func(int) error { return unix.ENOSYS }, false, true)
	err := w.h.probeEnded(10 * time.Second)
	if err == nil || !strings.Contains(err.Error(), "could not be watched") {
		t.Errorf("THE PROBE SAID ITS WALL ENDED WELL, though its first process could not be watched: %v", err)
	} else if !logLine(log.String(), "shell.error: ", err.Error()) {
		t.Errorf("the probe's answer is not what the host log said: %v; log %s", err, log.String())
	}
	c := watchedHolder(t, nil, false, false)
	if err := c.h.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := c.h.probeEnded(10 * time.Second); err != nil {
		t.Errorf("control: a probe whose holder ended, watched, answered %v", err)
	}
}

func TestARefusedStartAnswersWithinItsBound(t *testing.T) {
	log := logsink.CaptureForTest(t)
	w := watchedHolderFailing(t, func(int) error { return unix.ENOSYS }, false, false, unix.EPERM)
	untilLogged(t, log, "shell.error: ", "ending its process group failed")
	out := &cappedBuffer{cap: 64}
	answer := make(chan error, 1)
	go func() { answer <- w.h.refused("it was not built within 1s", out, 200*time.Millisecond) }()
	select {
	case err := <-answer:
		if err == nil || !strings.Contains(err.Error(), "it was not built within 1s; its first process did not end within 200ms") {
			t.Errorf("a refusal of a holder that did not end says: %v", err)
		}
		endOwn(t, w)
	case <-time.After(10 * time.Second):
		endOwn(t, w)
		<-answer
		t.Fatal("A REFUSED START WAITED PAST ITS BOUND")
	}
	c := watchedHolder(t, nil, false, false)
	words := &cappedBuffer{cap: 64}
	words.Write([]byte("bwrap: the words it wrote\n"))
	if err := c.h.refused("it ended before the wall was built", words, 10*time.Second); err == nil || err.Error() != (&wallNotBuilt{observed: "bwrap: the words it wrote"}).Error() {
		t.Errorf("control: a holder that ended is refused as %v", err)
	}
}
