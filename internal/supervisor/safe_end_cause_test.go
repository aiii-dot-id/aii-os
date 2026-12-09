package supervisor

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// SAFE STOPS A NATIVE CHILD WITH A CALL IN FLIGHT (D436.3), and the call
// is classed by how its child ended, decided ONCE (child.endCause): by the
// reaper the instant Process.Wait returns, or by CloseContext before it
// sends the end of input or any signal, whichever comes first. The
// supervisor's state read after the reap cannot say it: the reaper drains
// between Wait and its lock, and a stop can set StateStopped in that gap
// over an exit that came first (r3 item 5, control 6).

// stopSpec is childSpec with a short stop, so a child deaf to its input is
// signalled at once.
func stopSpec(mode string) Spec {
	spec := childSpec(mode)
	spec.StopGrace = 200 * time.Millisecond
	return spec
}

// currentChild is the supervisor's child now.
func currentChild(s *Supervisor) *child {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.child
}

// holdHook installs a test hook for one plugin id and answers what releases
// it and a channel that is told when it was reached. Only that id's calls
// stop at it; every other passes.
func holdHook(t *testing.T, hook *func(string), id string) (reached <-chan struct{}, release func()) {
	t.Helper()
	at := make(chan struct{})
	gate := make(chan struct{})
	var once, opened sync.Once
	*hook = func(pluginID string) {
		if pluginID != id {
			return
		}
		once.Do(func() { close(at) })
		<-gate
	}
	release = func() { opened.Do(func() { close(gate) }) }
	t.Cleanup(func() { release(); *hook = nil })
	return at, release
}

// Control 6, the exit first: the child exits on its own (it takes the
// request and dies), SAFE's stop arrives after the reaper's Wait returned
// and before its drain ends. The exit's swap already won: the call is the
// child's fault (a ChildExitError, never a HostStopError, which the tool
// layer would answer SAFE_STOPPED), and the stop still ends in the child
// reaped and its containment cleaned up (CloseContext nil).
func TestAnExitObservedBeforeTheStopIsTheChildsFault(t *testing.T) {
	spec := stopSpec("die-on-request")
	reached, release := holdHook(t, &testHookReaped, spec.PluginID)
	s := mustStart(t, spec, nil)
	c := currentChild(s)

	type answer struct {
		resp []byte
		err  error
	}
	called := make(chan answer, 1)
	go func() {
		resp, err := s.Invoke(context.Background(), []byte(testReq))
		called <- answer{resp, err}
	}()
	select {
	case <-reached:
	case <-time.After(10 * time.Second):
		t.Fatal("the child never died on the request")
	}
	// SAFE arrives now: Wait has returned, the drain has not run.
	closed := make(chan error, 1)
	go func() { closed <- s.CloseContext(context.Background()) }()
	select {
	case <-c.abandon: // the stop is past its claim on the cause
	case <-time.After(10 * time.Second):
		t.Fatal("the stop never began")
	}
	if state, _ := s.State(); state != StateStopped {
		t.Fatalf("the stop has begun and the supervisor says %s", state)
	}
	release()

	got := <-called
	var exit *ChildExitError
	var stopped *HostStopError
	if errors.As(got.err, &stopped) || !errors.As(got.err, &exit) {
		t.Fatalf("a child that died on its own before the stop is the child's fault, got %T: %v", got.err, got.err)
	}
	if err := <-closed; err != nil {
		t.Fatalf("the stop still ends with the child reaped and cleaned up: %v", err)
	}
	if c.endCause.Load() != endExited {
		t.Fatal("the stop changed an end cause already decided")
	}
}

// Control 6, the stop first: the stop's swap wins while the child holds a
// call it will never answer. The call answers HostStopError, dispatched:
// the request was the child's, and what it did with it is not known.
func TestAStopBeforeTheExitIsTheHosts(t *testing.T) {
	spec := stopSpec("sleep")
	reached, release := holdHook(t, &testHookDispatched, spec.PluginID)
	s := mustStart(t, spec, nil)
	c := currentChild(s)
	called := make(chan error, 1)
	go func() {
		_, err := s.Invoke(context.Background(), []byte(testReq))
		called <- err
	}()
	select {
	case <-reached:
	case <-time.After(10 * time.Second):
		t.Fatal("the call was never dispatched")
	}
	release()
	if err := s.CloseContext(context.Background()); err != nil {
		t.Fatalf("the stop of a child deaf to its input ends in its reap: %v", err)
	}
	err := <-called
	var stopped *HostStopError
	if !errors.As(err, &stopped) || !stopped.Dispatched {
		t.Fatalf("a call the stop cut off after it was dispatched is the host's, dispatched: %T %v", err, err)
	}
	var exit *ChildExitError
	if !errors.As(err, &exit) {
		t.Fatalf("the host's stop keeps the error the call ended with beneath it: %v", err)
	}
	if err.Error() != stopped.Err.Error() {
		t.Fatalf("a host stop's text is the call's own, unchanged: %q", err.Error())
	}
	if c.endCause.Load() != endStopped {
		t.Fatal("the stop came first and did not claim the end cause")
	}
}

// Control 6, the exit first with a reply delivered: the child answers and
// then dies; the stop arrives after its exit was seen. The reply is kept.
func TestAReplyDeliveredBeforeAnExitIsKeptWhateverStopFollows(t *testing.T) {
	spec := stopSpec("crash-after-respond")
	reached, release := holdHook(t, &testHookReaped, spec.PluginID)
	s := mustStart(t, spec, nil)
	resp, err := s.Invoke(context.Background(), []byte(testReq))
	select {
	case <-reached:
	case <-time.After(10 * time.Second):
		t.Fatal("the child never died after answering")
	}
	closed := make(chan error, 1)
	go func() { closed <- s.CloseContext(context.Background()) }()
	release()
	if err != nil || !strings.Contains(string(resp), `"answered":true`) {
		t.Fatalf("the reply delivered before the exit is the call's answer: %v %s", err, resp)
	}
	if err := <-closed; err != nil {
		t.Fatalf("the stop after the exit ends with the child reaped: %v", err)
	}
}

// Control 5: a reply already queued when the stop's swap wins is kept, with
// no HostStopError: the wait for a reply prefers a delivered frame, and only
// a call that ends with no reply is classed by the end cause.
func TestAReplyQueuedAtTheStopIsKept(t *testing.T) {
	spec := stopSpec("respond")
	var s *Supervisor
	stopErr := make(chan error, 2)
	testHookDispatched = func(pluginID string) {
		if pluginID != spec.PluginID {
			return
		}
		c := currentChild(s)
		deadline := time.Now().Add(10 * time.Second)
		for len(c.frames) == 0 {
			if time.Now().After(deadline) {
				stopErr <- errors.New("the reply was never queued")
				return
			}
			time.Sleep(time.Millisecond)
		}
		// The reply is queued and not read: the stop wins the cause now,
		// and the child, which ends on the end of its input, is reaped.
		stopErr <- s.CloseContext(context.Background())
		if !c.stoppedByHost() {
			stopErr <- errors.New("the stop did not claim the end cause")
		}
	}
	t.Cleanup(func() { testHookDispatched = nil })
	s = mustStart(t, spec, nil)
	resp, err := s.Invoke(context.Background(), []byte(testReq))
	if cerr := <-stopErr; cerr != nil {
		t.Fatalf("rig: %v", cerr)
	}
	select {
	case cerr := <-stopErr:
		t.Fatalf("rig: %v", cerr)
	default:
	}
	var stopped *HostStopError
	if err != nil || errors.As(err, &stopped) || !strings.Contains(string(resp), `"answered":true`) {
		t.Fatalf("a reply queued at the stop is the call's answer, with nothing of the stop on it: %v %s", err, resp)
	}
}

// Control 8: a child the host stopped is not started again. CloseContext
// sets StateStopped before it signals, so the reaper restarts nothing:
// several restart backoffs later there is no child, no restart and no new
// process. (Its arm, a raw kill in place of the stop, is the crash path:
// TestCrashRestartsAndServesAgain proves that one does restart.)
func TestAChildTheHostStoppedIsNotStartedAgain(t *testing.T) {
	spec := stopSpec("respond")
	s := mustStart(t, spec, nil)
	before := s.Pid()
	if before == 0 {
		t.Fatal("rig: no child")
	}
	if err := s.CloseContext(context.Background()); err != nil {
		t.Fatalf("stop: %v", err)
	}
	// Several of the spec's restart backoffs (20 ms first, 100 ms at most).
	time.Sleep(10 * spec.Backoff.Max)
	if state, _ := s.State(); state != StateStopped {
		t.Fatalf("a stopped child's supervisor is %s", state)
	}
	if n, pid := s.Restarts(), s.Pid(); n != 0 || pid != 0 {
		t.Fatalf("a child the host stopped was started again: restarts=%d pid=%d (was %d)", n, pid, before)
	}
	var unavailable *UnavailableError
	if _, err := s.Invoke(context.Background(), []byte(testReq)); !errors.As(err, &unavailable) {
		t.Fatalf("a call after the stop finds nothing to serve it: %v", err)
	}
}
