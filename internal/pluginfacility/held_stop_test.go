package pluginfacility

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// A HOLD THAT STOPS (D436.3): SAFE names every native activation and the
// facility stops it — what serves, and an attempt on its way up — saying
// stopping until the stop answered, stopped only once the child is reaped,
// and not stopped, with why, when the stop failed. What the hold stops is
// not started again while it holds, and nothing on disk is changed by it:
// the next start that passes starts it as any start does.

// nativeRuntime is the shared runtime with native packages, a stop a hold
// can ask for (HeldStopper), a stop that can be held open or fail, and a
// start that can hold its child until it is withdrawn.
type nativeRuntime struct {
	*sharedRuntime
	native map[string]bool
	// holdStart: a package whose start stands its child up and holds it
	// until the attempt is withdrawn, then kills and reaps it, which takes
	// a moment: reaped says when that is done.
	holdStart map[string]bool
	starting  chan string
	reaped    atomic.Bool
	// stopGate holds a package's held stop open until closed (a child deaf
	// to its stop until the kill); stopErr is what its held stop answers.
	stopGate map[string]chan struct{}
	stopErr  map[string]error
}

func newNativeRuntime(native ...string) *nativeRuntime {
	n := &nativeRuntime{sharedRuntime: newSharedRuntime(), native: map[string]bool{}, holdStart: map[string]bool{},
		starting: make(chan string, 8), stopGate: map[string]chan struct{}{}, stopErr: map[string]error{}}
	for _, p := range native {
		n.native[p] = true
	}
	return n
}

func (n *nativeRuntime) Verify(ctx context.Context, pkg string) (Evidence, error) {
	ev, err := n.sharedRuntime.Verify(ctx, pkg)
	ev.Native = n.native[pkg]
	return ev, err
}

func (n *nativeRuntime) Start(ctx context.Context, p Prepared, lease *Lease) (Running, error) {
	if !n.holdStart[p.Evidence.Package] {
		return n.sharedRuntime.Start(ctx, p, lease)
	}
	n.note("start:%s", p.Evidence.Package)
	n.starting <- p.Evidence.Package
	<-ctx.Done()
	time.Sleep(150 * time.Millisecond) // the kill, and the reap of the child it stood up
	n.reaped.Store(true)
	return nil, ctx.Err()
}

func (n *nativeRuntime) MarkHeld(r Running) { n.note("mark:%s", r.(*fakeRunning).tag) }

func (n *nativeRuntime) StopHeld(ctx context.Context, r Running) error {
	tag := r.(*fakeRunning).tag
	n.note("stopheld:%s", tag)
	n.mu.Lock()
	gate, err := n.stopGate[tag], n.stopErr[tag]
	n.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return err
}

// nativeOnly is SAFE's predicate as the application gives it, over the
// stand-in: what verified native.
func nativeOnly(ev Evidence, _ Running) bool { return ev.Native }

// heldFacility is an attached facility whose log lines are kept.
func heldFacility(t *testing.T, rt Runtime) (*Facility, func() string) {
	t.Helper()
	var mu sync.Mutex
	var lines []string
	f := New(Config{Runtime: rt, Capacity: ampleCapacity{}, Log: func(format string, args ...any) {
		mu.Lock()
		lines = append(lines, fmt.Sprintf(format, args...))
		mu.Unlock()
	}})
	auditAttachFacility(t, f)
	return f, func() string {
		mu.Lock()
		defer mu.Unlock()
		return strings.Join(lines, "\n")
	}
}

// Control 2: an activation on its way up when SAFE begins. Its start holds
// its child up; the hold withdraws the attempt, and the child it stood up is
// killed and reaped as the attempt ends. Stopped is said only after that —
// never while the reap is still to come.
func TestAnAttemptOnItsWayUpAtSAFEIsStoppedOnlyOnceItsChildIsReaped(t *testing.T) {
	rt := newNativeRuntime("rising.aiiospkg")
	rt.holdStart["rising.aiiospkg"] = true
	f, logged := heldFacility(t, rt)
	rising := idOf("rising.aiiospkg")
	f.Observe(obs("rising.aiiospkg"), Policy{Revision: 1})
	select {
	case <-rt.starting:
	case <-time.After(5 * time.Second):
		t.Fatal("the start never began")
	}
	work := f.HoldStopping("the identity is in SAFE", nativeOnly)
	if work == nil {
		t.Fatal("the hold named nothing of an attempt that verified native and is starting its child")
	}
	if v := viewOf(f, rising); v.HeldStop != HeldStopStopping {
		t.Fatalf("named by the hold, it is stopping from that instant: %q", v.HeldStop)
	}
	done := make(chan struct{})
	go func() { defer close(done); work() }()
	deadline := time.Now().Add(10 * time.Second)
	for {
		state := viewOf(f, rising).HeldStop
		if state == HeldStopStopped && !rt.reaped.Load() {
			t.Fatal("stopped was said before the child the attempt stood up was reaped")
		}
		if state == HeldStopStopped {
			break
		}
		if state == HeldStopNotStopped {
			t.Fatalf("the withdrawn attempt's stop did not complete: %s", viewOf(f, rising).HeldStopError)
		}
		if time.Now().After(deadline) {
			t.Fatalf("never said stopped: %q", state)
		}
		time.Sleep(time.Millisecond)
	}
	<-done
	if v := viewOf(f, rising); v.State == StateActive || v.Refusal == nil || v.Refusal.Stage != StageCancelled {
		t.Fatalf("the attempt is withdrawn, not served: state=%s refusal=%+v", v.State, v.Refusal)
	}
	if !strings.Contains(logged(), "plugin "+rising+": stopped because the host holds still; its child is reaped") ||
		!strings.Contains(logged(), "the hold's stop has ended: 1 native activation(s) stopped") {
		t.Fatalf("the log does not say the stop's end:\n%s", logged())
	}
}

// Control 3: a retirement that is delayed, and one that fails. A stop held
// open — a child deaf to its stop until the kill — is stopping until its
// stop answers, then stopped; a stop that answers with a cleanup error is
// not stopped, with that error, its authorization withdrawn so nothing of
// it is offered. The log says each end, and one line names what did not
// stop.
func TestAHeldStopIsStoppingUntilItAnswersAndNotStoppedWithItsError(t *testing.T) {
	rt := newNativeRuntime("slow.aiiospkg", "broken.aiiospkg") // module.aiiospkg is not native
	gate := make(chan struct{})
	rt.stopGate["slow.aiiospkg"] = gate
	cleanup := errors.New("containment cleanup: the job object would not close")
	rt.stopErr["broken.aiiospkg"] = cleanup
	rt.stopPendingFor["broken.aiiospkg"] = true // its ordinary retirement cannot establish either: the same child
	f, logged := heldFacility(t, rt)
	slow, broken, module := idOf("slow.aiiospkg"), idOf("broken.aiiospkg"), idOf("module.aiiospkg")
	f.Observe(obs("slow.aiiospkg", "broken.aiiospkg", "module.aiiospkg"), Policy{Revision: 1})
	auditWaitFacility(t, "all three to serve", func() bool {
		return viewOf(f, slow).State == StateActive && viewOf(f, broken).State == StateActive && viewOf(f, module).State == StateActive
	})
	f.mu.Lock()
	brokenLease := f.instances[broken].Active().Lease
	f.mu.Unlock()
	work := f.HoldStopping("the identity is in SAFE", nativeOnly)
	done := make(chan struct{})
	go func() { defer close(done); work() }()

	auditWaitFacility(t, "the failed stop to be said", func() bool { return viewOf(f, broken).HeldStop == HeldStopNotStopped })
	if v := viewOf(f, broken); v.HeldStopError != cleanup.Error() {
		t.Fatalf("a stop that failed keeps its error: %q", v.HeldStopError)
	}
	if brokenLease.Authorized() {
		t.Fatal("a plugin whose stop failed is still authorized: its tools would be offered")
	}
	// The delayed stop is stopping for as long as its stop has not answered.
	for i := 0; i < 50; i++ {
		if s := viewOf(f, slow).HeldStop; s != HeldStopStopping {
			t.Fatalf("a stop that has not answered is said %q", s)
		}
		time.Sleep(4 * time.Millisecond)
	}
	close(gate)
	<-done
	if s := viewOf(f, slow).HeldStop; s != HeldStopStopped {
		t.Fatalf("once its stop answered, the delayed one is stopped: %q", s)
	}
	if v := viewOf(f, module); v.HeldStop != "" || v.State != StateActive {
		t.Fatalf("a brokered module is not stopped by SAFE: held-stop=%q state=%s", v.HeldStop, v.State)
	}
	if strings.Contains(rt.seen(), "stopheld:module.aiiospkg") || strings.Contains(rt.seen(), "stop:module.aiiospkg") {
		t.Fatalf("the hold stopped a module it does not name: %s", rt.seen())
	}
	log := logged()
	for _, want := range []string{
		"plugin " + slow + ": stopped because the host holds still; its child is reaped",
		"plugin " + broken + ": the host holds still, and its stop did not complete",
		"the hold's stop has ended: 1 native activation(s) stopped; 1 did not: " + broken,
	} {
		if !strings.Contains(log, want) {
			t.Errorf("the log does not say %q:\n%s", want, log)
		}
	}
}

// Control 8, the facility's half: what the hold stopped is not started
// again while it holds — not by the plan, the retry clock or Try again —
// for several of a backoff's periods. (The supervisor's half,
// TestAChildTheHostStoppedIsNotStartedAgain, shows the stop's own child is
// not respawned.)
//
// Control 11: and it comes back. Nothing on disk changed and nothing marks
// it held: once the hold ends, and at the next start that passes (a fresh
// facility over the same packages), it is wanted, admitted and serves.
func TestWhatTheHoldStoppedStaysStoppedAndComesBackAtTheNextStart(t *testing.T) {
	rt := newNativeRuntime("engine.aiiospkg")
	f, _ := heldFacility(t, rt)
	engine := idOf("engine.aiiospkg")
	f.Observe(obs("engine.aiiospkg"), Policy{Revision: 1})
	auditWaitFacility(t, "it to serve", func() bool { return viewOf(f, engine).State == StateActive })
	starts := strings.Count(rt.seen(), "start:engine.aiiospkg")
	work := f.HoldStopping("the identity is in SAFE", nativeOnly)
	work()
	if v := viewOf(f, engine); v.HeldStop != HeldStopStopped || v.State == StateActive {
		t.Fatalf("the hold stopped what serves: held-stop=%q state=%s", v.HeldStop, v.State)
	}
	if !strings.Contains(rt.seen(), "mark:engine.aiiospkg,stopheld:engine.aiiospkg") {
		t.Fatalf("the mark comes before the stop: %s", rt.seen())
	}
	for i := 0; i < 5; i++ {
		f.Observe(obs("engine.aiiospkg"), Policy{Revision: 1, Hold: true})
		f.Retry(engine)
		auditWaitPass(t, f)
		time.Sleep(50 * time.Millisecond)
	}
	if n := strings.Count(rt.seen(), "start:engine.aiiospkg"); n != starts {
		t.Fatalf("what the hold stopped was started again %d time(s) while it held", n-starts)
	}
	if v := viewOf(f, engine); !v.Wanted || v.Package != "engine.aiiospkg" {
		t.Fatalf("the stop changed what is wanted: %+v", v)
	}

	// The next start that passes: a fresh facility over the same packages.
	next, _ := heldFacility(t, newNativeRuntime("engine.aiiospkg"))
	next.Observe(obs("engine.aiiospkg"), Policy{Revision: 1})
	auditWaitFacility(t, "the next start to serve it", func() bool { return viewOf(next, engine).State == StateActive })
	// And the same facility, once the hold ends.
	if !f.Unhold(func() bool { return false }) {
		t.Fatal("the hold could not be released")
	}
	f.Observe(obs("engine.aiiospkg"), Policy{Revision: 1})
	auditWaitFacility(t, "it to serve once the hold ends", func() bool { return viewOf(f, engine).State == StateActive })
	if v := viewOf(f, engine); v.HeldStop != "" {
		t.Fatalf("the stop's record outlived the hold: %q", v.HeldStop)
	}
}

// THE ORDER THE NEWS ARRIVES IN DOES NOT DECIDE (codex, 212117Z). For what
// serves, the hold's stop asks the runtime's direct stop and then retires
// the activation as any retirement is, at once; the retirement's word can
// therefore reach the facility before the direct stop's answer is
// recorded. A retirement established is the reap observed: kept whenever
// it came, so a direct stop that failed or timed out, followed by a
// retirement that established, ends stopped.
func TestAFailedDirectStopThenAnEstablishedRetirementEndsStopped(t *testing.T) {
	rt := newNativeRuntime("flaky.aiiospkg")
	rt.stopErr["flaky.aiiospkg"] = errors.New("the stop's own bound passed before the reap was seen")
	f, logged := heldFacility(t, rt)
	flaky := idOf("flaky.aiiospkg")
	f.Observe(obs("flaky.aiiospkg"), Policy{Revision: 1})
	auditWaitFacility(t, "it to serve", func() bool { return viewOf(f, flaky).State == StateActive })
	f.HoldStopping("the identity is in SAFE", nativeOnly)()
	if !strings.Contains(rt.seen(), "stopheld:flaky.aiiospkg") || !strings.Contains(rt.seen(), "stop:flaky.aiiospkg") {
		t.Fatalf("rig: the direct stop and the ordinary retirement both ran: %s", rt.seen())
	}
	if v := viewOf(f, flaky); v.HeldStop != HeldStopStopped || v.HeldStopError != "" {
		t.Fatalf("a retirement that established is the reap observed: held-stop=%q error=%q", v.HeldStop, v.HeldStopError)
	}
	if !strings.Contains(logged(), "the hold's stop has ended: 1 native activation(s) stopped") || strings.Contains(logged(), "did not complete") {
		t.Fatalf("the log says it did not stop:\n%s", logged())
	}
}

// And where neither the direct stop nor the ordinary retirement
// establishes anything, it ends not stopped, with the direct stop's error,
// and stays so while the retirement is asked again and does not establish.
func TestNeitherStopEstablishingEndsNotStoppedWithTheError(t *testing.T) {
	rt := newNativeRuntime("stuck.aiiospkg")
	stuck := errors.New("containment cleanup: the job object would not close")
	rt.stopErr["stuck.aiiospkg"] = stuck
	rt.stopPendingFor["stuck.aiiospkg"] = true
	f, logged := heldFacility(t, rt)
	id := idOf("stuck.aiiospkg")
	f.Observe(obs("stuck.aiiospkg"), Policy{Revision: 1})
	auditWaitFacility(t, "it to serve", func() bool { return viewOf(f, id).State == StateActive })
	f.HoldStopping("the identity is in SAFE", nativeOnly)()
	asked := strings.Count(rt.seen(), "stop:stuck.aiiospkg")
	auditWaitFacility(t, "the retirement to be asked again", func() bool { return strings.Count(rt.seen(), "stop:stuck.aiiospkg") > asked })
	if v := viewOf(f, id); v.HeldStop != HeldStopNotStopped || v.HeldStopError != stuck.Error() {
		t.Fatalf("neither stop established anything: held-stop=%q error=%q", v.HeldStop, v.HeldStopError)
	}
	if !strings.Contains(logged(), "0 native activation(s) stopped; 1 did not: "+id) {
		t.Fatalf("the log does not name what did not stop:\n%s", logged())
	}
}
