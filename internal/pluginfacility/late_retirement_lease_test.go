package pluginfacility

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

type pendingStartErr struct{}

func (pendingStartErr) Error() string           { return "start refused; child retirement still pending" }
func (pendingStartErr) RetirementPending() bool { return true }

type lateRetirementRuntime struct {
	*sharedRuntime
	possible atomic.Bool
	released atomic.Int32
	refused  atomic.Bool
	starts   atomic.Int32
}

func (r *lateRetirementRuntime) Start(ctx context.Context, p Prepared, lease *Lease) (Running, error) {
	if r.refused.CompareAndSwap(false, true) {
		if err := lease.Hold("child retirement", func() error {
			if !r.possible.Load() {
				return errors.New("the sandbox's pid 1 has not ended")
			}
			r.released.Add(1)
			return nil
		}); err != nil {
			return nil, err
		}
		return nil, pendingStartErr{}
	}
	r.starts.Add(1)
	return r.sharedRuntime.Start(ctx, p, lease)
}

func TestARefusedStartsHeldRetirementIsFinishedByTheLeaseAndTheNextStartServes(t *testing.T) {
	rt := &lateRetirementRuntime{sharedRuntime: newSharedRuntime()}
	var passes atomic.Int64
	f := New(Config{Runtime: rt, Capacity: ampleCapacity{}, BeforePass: func() { passes.Add(1) }})
	auditAttachFacility(t, f)
	id := idOf("one.aiiospkg")
	f.Observe(obs("one.aiiospkg"), Policy{Revision: 1})
	auditWaitFacility(t, "the refused start", rt.refused.Load)

	auditWaitFacility(t, "the recorded refusal", func() bool { return viewOf(f, id).Refusal != nil })
	if !f.Retry(id) {
		t.Fatal("the operator's Try again was not taken")
	}

	for _, why := range []string{"a pass that begins after Try again", "the pass after it"} {
		seen := passes.Load()
		f.Poke(why)
		auditWaitFacility(t, why, func() bool { return passes.Load() > seen })
	}
	f.mu.Lock()
	inst := f.instances[id]
	owing, admitted := 0, 0
	retryClear := inst != nil && inst.RetryAt.IsZero()
	if inst != nil {
		for _, a := range inst.Activations {
			switch {
			case a.Role == RoleStarting || a.Role == RoleCandidate || a.Role == RoleActive:
				admitted++
			case owes(a):
				owing++
			}
		}
	}
	f.mu.Unlock()
	if owing != 1 || admitted != 0 || !retryClear {
		t.Fatalf("after Try again, beside a retirement that cannot be finished: %d activations owe, %d admitted, backoff clear %t; want 1, 0 and true", owing, admitted, retryClear)
	}
	if n, r := rt.starts.Load(), rt.released.Load(); n != 0 || r != 0 {
		t.Fatalf("beside a retirement that cannot be finished: %d real starts and %d releases, want 0 and 0", n, r)
	}
	rt.possible.Store(true)
	f.Settle(id)
	for deadline := time.Now().Add(15 * time.Second); viewOf(f, id).State != StateActive; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the next start did not serve after the retirement became possible: %+v\n%s", viewOf(f, id), rt.seen())
		}
	}
	if n, r := rt.starts.Load(), rt.released.Load(); n != 1 || r != 1 {
		t.Fatalf("after the retirement became possible: %d real starts and %d releases, want exactly 1 and 1", n, r)
	}
}
