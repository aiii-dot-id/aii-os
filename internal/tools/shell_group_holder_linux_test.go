//go:build linux

package tools

import (
	"fmt"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

type holderEvent struct {
	reap     bool
	n        int
	sig      syscall.Signal
	held     bool
	known    bool
	expected bool
	cancel   bool
}

type holderLog struct {
	mu     sync.Mutex
	events []holderEvent
}

func (h *holderLog) reaped(n int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.events = append(h.events, holderEvent{reap: true, n: n})
}

func fromCancel() bool {
	pc := make([]uintptr, 32)
	frames := runtime.CallersFrames(pc[:runtime.Callers(3, pc)])
	for {
		f, more := frames.Next()
		if strings.HasSuffix(f.Function, ".(*leftJobs).cancel") || strings.HasSuffix(f.Function, ".(*shellTree).kill") {
			return true
		}
		if !more {
			return false
		}
	}
}

func holderCheckingSender(t *testing.T) (*holderLog, *jobsActs) {
	t.Helper()
	log := &holderLog{}
	acts := osActs
	expected := keeperHook(t, log, &acts)
	acts.send = func(n int, sig syscall.Signal) error {
		var info unix.Siginfo
		held := unix.Waitid(unix.P_PID, n, &info, unix.WEXITED|unix.WSTOPPED|unix.WCONTINUED|unix.WNOHANG|unix.WNOWAIT, nil) == nil
		known, exp := expected(n)
		cancel := fromCancel()
		log.mu.Lock()
		defer log.mu.Unlock()
		log.events = append(log.events, holderEvent{n: n, sig: sig, held: held, known: known, expected: exp, cancel: cancel})
		return nil
	}
	return log, &acts
}

func (h *holderLog) problems(wantCancel bool) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []string
	sends, cancels := 0, 0
	for i, e := range h.events {
		if e.reap {
			continue
		}
		sends++
		if e.cancel {
			cancels++
		}
		reapedBefore, reapedAfter := false, false
		for j, r := range h.events {
			if r.reap && r.n == e.n {
				if j < i {
					reapedBefore = true
				} else {
					reapedAfter = true
				}
			}
		}
		switch {
		case e.sig != syscall.SIGKILL:
			out = append(out, fmt.Sprintf("signal %d to group %d is not SIGKILL", e.sig, e.n))
		case !e.held:
			out = append(out, fmt.Sprintf("SIGKILL to group %d: no unreaped child of the host has that number", e.n))
		case e.known && !e.expected:
			out = append(out, fmt.Sprintf("SIGKILL to group %d: not a keeper this test started", e.n))
		case e.known && reapedBefore:
			out = append(out, fmt.Sprintf("SIGKILL to group %d after its keeper was reaped", e.n))
		case e.known && !reapedAfter:
			out = append(out, fmt.Sprintf("SIGKILL to group %d: its keeper was never reaped after it", e.n))
		}
	}
	if sends == 0 {
		out = append(out, "no group signal was asked for")
	}
	if wantCancel && cancels == 0 {
		out = append(out, "no group signal came through the cancel hook")
	}
	return out
}

func (h *holderLog) check(t *testing.T, path string, wantCancel bool) {
	t.Helper()
	for _, p := range h.problems(wantCancel) {
		t.Errorf("CONTROL unheld-number %s: %s", path, p)
	}
}

func TestASignalToACommandsGroupGoesOnlyWhileAnUnreapedChildHoldsItsNumber(t *testing.T) {
	log, acts := holderCheckingSender(t)
	st := leftShell(t)
	st.left.acts = acts
	if _, err := st.left.end(0); err != nil {
		t.Fatalf("fixture: an ending with nothing kept: %v", err)
	}
	run(t, st, `sleep 3 >/dev/null 2>&1 &`)
	log.check(t, "ended-path", false)
}

func TestTheCancelSignalGoesOnlyWhileAnUnreapedChildHoldsItsNumber(t *testing.T) {
	log, acts := holderCheckingSender(t)
	st := leftShell(t)
	st.left.acts = acts
	st.timeout = 300 * time.Millisecond
	if _, err := st.Execute(t.Context(), map[string]any{"command": "sleep 30"}); err != nil {
		t.Fatal(err)
	}
	log.check(t, "cancel-path", true)
}
