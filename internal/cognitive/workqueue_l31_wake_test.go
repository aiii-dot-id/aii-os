package cognitive

import (
	"context"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/quiesce"
	"github.com/aiii-dot-id/aii-os/internal/store"
	"github.com/aiii-dot-id/aii-os/internal/store/rows"
)

type signalHandler struct {
	kind string
	ran  chan string
}

func (h *signalHandler) WorkKinds() []string { return []string{h.kind} }
func (h *signalHandler) RunWork(_ context.Context, w *rows.WorkItem) error {
	h.ran <- w.ID
	return nil
}

func TestExecutorScheduledWakeDrainsBackedOffWorkBeforeHeartbeat(t *testing.T) {
	_, st := newTIME(t)
	e := NewExecutor(st)

	e.poll = 60 * time.Second
	h := &signalHandler{kind: "alarm.*", ran: make(chan string, 1)}
	e.RegisterHandler(h)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	e.Start(ctx)
	defer e.Stop()

	dueAt := time.Now().UTC().UnixMilli() + 150
	id, err := e.Enqueue("alarm.timers", `{}`, "backoff@1", "time", 1, dueAt, 60_000)
	if err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	select {
	case got := <-h.ran:
		if got != id {
			t.Fatalf("ran id=%q; want %q", got, id)
		}
		if elapsed := time.Since(start); elapsed > 5*time.Second {
			t.Fatalf("backed-off row waited %s instead of waking near 150ms", elapsed)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("backed-off row stalled waiting for 60s heartbeat instead of waking via scheduled timer")
	}
}

type claimAdvancingStore struct {
	*store.Store
	onEmptyClaim func()
}

func (c *claimAdvancingStore) ClaimWork(kinds []string, nowMs int64) (*rows.WorkItem, error) {
	w, err := c.Store.ClaimWork(kinds, nowMs)
	if err == nil && w == nil && c.onEmptyClaim != nil {
		c.onEmptyClaim()
	}
	return w, err
}

type hookedWakeStore struct {
	QueueWork
	onNextLookup func() (int64, bool, error)
}

func (h *hookedWakeStore) NextPendingScheduledMs() (int64, bool, error) {
	return h.onNextLookup()
}

func TestExecutorScheduledWakeCatchesDeadlineBetweenClaimAndLookup(t *testing.T) {
	t.Run("deadline_between_empty_claim_and_lookup_wakes_immediately", func(t *testing.T) {
		_, st := newTIME(t)
		var clock atomic.Int64
		clock.Store(1_700_000_000_000)
		dueAt := clock.Load() + 50

		id, err := st.EnqueueWork(&rows.WorkItem{
			Kind: "alarm.timers", Payload: `{}`, DedupKey: "boundary@1", Source: "time",
			Priority: 1, Scheduled: dueAt, LeaseMs: 60_000,
		})
		if err != nil {
			t.Fatal(err)
		}

		var stepped sync.Once
		wrapped := &claimAdvancingStore{
			Store: st,
			onEmptyClaim: func() {

				stepped.Do(func() { clock.Store(dueAt + 10) })
			},
		}

		e := NewExecutor(wrapped)
		e.poll = 60 * time.Second
		e.nowMs = clock.Load
		h := &signalHandler{kind: "alarm.*", ran: make(chan string, 1)}
		e.RegisterHandler(h)

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		e.Start(ctx)
		defer e.Stop()

		e.Wake()

		select {
		case got := <-h.ran:
			if got != id {
				t.Fatalf("ran id=%q; want %q", got, id)
			}
		case <-time.After(1 * time.Second):
			t.Fatal("job whose deadline fell between empty ClaimWork and NextPendingScheduledMs stalled on 60s poll")
		}
	})

	t.Run("lookup_spanning_deadline_wakes_immediately_without_adding_lookup_latency", func(t *testing.T) {
		_, st := newTIME(t)
		var clock atomic.Int64
		clock.Store(1_700_000_000_000)

		dueAt := clock.Load() + 10_000

		id, err := st.EnqueueWork(&rows.WorkItem{
			Kind: "alarm.timers", Payload: `{}`, DedupKey: "span@1", Source: "time",
			Priority: 1, Scheduled: dueAt, LeaseMs: 60_000,
		})
		if err != nil {
			t.Fatal(err)
		}

		var spanned sync.Once
		wrapped := &hookedWakeStore{
			QueueWork: st,
			onNextLookup: func() (int64, bool, error) {
				var next int64
				var has bool
				var err error
				if r, ok := any(st).(interface {
					NextPendingScheduledMs() (int64, bool, error)
				}); ok {
					next, has, err = r.NextPendingScheduledMs()
				}

				spanned.Do(func() { clock.Store(dueAt + 40) })
				return next, has, err
			},
		}

		e := NewExecutor(wrapped)
		e.poll = 60 * time.Second
		e.nowMs = clock.Load
		h := &signalHandler{kind: "alarm.*", ran: make(chan string, 1)}
		e.RegisterHandler(h)

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		e.Start(ctx)
		defer e.Stop()

		e.Wake()

		select {
		case got := <-h.ran:
			if got != id {
				t.Fatalf("ran id=%q; want %q", got, id)
			}
		case <-time.After(1 * time.Second):
			t.Fatal("job whose deadline passed during NextPendingScheduledMs lookup did not wake immediately")
		}
	})
}

type countingWakeStore struct {
	*store.Store
	claims          atomic.Int64
	lookups         atomic.Int64
	claimOnce       sync.Once
	lookupOnce      sync.Once
	firstEmptyClaim chan struct{}
	firstLookupDone chan struct{}
}

func newCountingWakeStore(st *store.Store) *countingWakeStore {
	return &countingWakeStore{
		Store:           st,
		firstEmptyClaim: make(chan struct{}),
		firstLookupDone: make(chan struct{}),
	}
}

func (c *countingWakeStore) ClaimWork(kinds []string, nowMs int64) (*rows.WorkItem, error) {
	c.claims.Add(1)
	w, err := c.Store.ClaimWork(kinds, nowMs)
	if err == nil && w == nil {
		c.claimOnce.Do(func() { close(c.firstEmptyClaim) })
	}
	return w, err
}

func (c *countingWakeStore) NextPendingScheduledMs() (int64, bool, error) {
	next, has, err := c.Store.NextPendingScheduledMs()
	c.lookups.Add(1)
	c.lookupOnce.Do(func() { close(c.firstLookupDone) })
	return next, has, err
}

func TestExecutorScheduledWakeSafeFreezeAndDistantFutureNoSpin(t *testing.T) {
	waitFirstPass := func(t *testing.T, c *countingWakeStore) (int64, int64) {
		t.Helper()
		select {
		case <-c.firstEmptyClaim:
		case <-time.After(2 * time.Second):
			t.Fatal("executor never reached first empty ClaimWork")
		}
		select {
		case <-c.firstLookupDone:
		case <-time.After(2 * time.Second):
			t.Fatal("executor never reached first NextPendingScheduledMs lookup")
		}
		return c.claims.Load(), c.lookups.Load()
	}

	t.Run("frozen_store_with_due_row_does_not_spin_executor_while_foreground_open", func(t *testing.T) {
		_, st := newTIME(t)
		now := time.Now().UTC().UnixMilli()
		id, err := st.EnqueueWork(&rows.WorkItem{
			Kind: "alarm.timers", Payload: `{}`, DedupKey: "safe-due@1", Source: "time",
			Priority: 1, Scheduled: now - 1000, LeaseMs: 60_000,
		})
		if err != nil {
			t.Fatal(err)
		}
		st.SetFrozen(true, "mid-run SAFE integrity trigger")

		counted := newCountingWakeStore(st)
		e := NewExecutor(counted)
		e.poll = 60 * time.Second
		e.SetQuiesceGate(quiesce.NewGate())
		h := &signalHandler{kind: "alarm.*", ran: make(chan string, 1)}
		e.RegisterHandler(h)

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		e.Start(ctx)
		defer e.Stop()

		e.Wake()
		baseClaims, baseLookups := waitFirstPass(t, counted)
		time.Sleep(200 * time.Millisecond)

		select {
		case got := <-h.ran:
			t.Fatalf("handler ran under SAFE freeze: %q", got)
		default:
		}
		if extraClaims := counted.claims.Load() - baseClaims; extraClaims > 1 {
			t.Fatalf("executor spun under SAFE freeze with open foreground gate: %d extra ClaimWork calls after first lookup (total=%d)", extraClaims, counted.claims.Load())
		}
		if extraLookups := counted.lookups.Load() - baseLookups; extraLookups > 1 {
			t.Fatalf("executor spun under SAFE freeze with open foreground gate: %d extra NextPendingScheduledMs lookups after first lookup (total=%d)", extraLookups, counted.lookups.Load())
		}
		var state string
		if err := st.DB().QueryRow(`SELECT state FROM work_queue WHERE id=?`, id).Scan(&state); err != nil {
			t.Fatal(err)
		}
		if state != "PENDING" {
			t.Fatalf("due row state=%q under SAFE freeze; want PENDING preserved", state)
		}
	})

	t.Run("distant_future_scheduled_ms_does_not_overflow_into_immediate_wake", func(t *testing.T) {
		_, st := newTIME(t)

		const distantFutureMs = math.MaxInt64 - 1000
		id, err := st.EnqueueWork(&rows.WorkItem{
			Kind: "alarm.timers", Payload: `{}`, DedupKey: "distant@1", Source: "time",
			Priority: 1, Scheduled: distantFutureMs, LeaseMs: 60_000,
		})
		if err != nil {
			t.Fatal(err)
		}

		counted := newCountingWakeStore(st)
		e := NewExecutor(counted)
		e.poll = 60 * time.Second
		h := &signalHandler{kind: "alarm.*", ran: make(chan string, 1)}
		e.RegisterHandler(h)

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		e.Start(ctx)
		defer e.Stop()

		e.Wake()
		baseClaims, baseLookups := waitFirstPass(t, counted)
		time.Sleep(200 * time.Millisecond)

		select {
		case got := <-h.ran:
			t.Fatalf("distant-future job ran unexpectedly: %q", got)
		default:
		}
		if extraClaims := counted.claims.Load() - baseClaims; extraClaims > 1 {
			t.Fatalf("distant-future timestamp overflowed into immediate wake spin: %d extra ClaimWork calls after first lookup (total=%d)", extraClaims, counted.claims.Load())
		}
		if extraLookups := counted.lookups.Load() - baseLookups; extraLookups > 1 {
			t.Fatalf("distant-future timestamp overflowed into immediate wake spin: %d extra NextPendingScheduledMs lookups after first lookup (total=%d)", extraLookups, counted.lookups.Load())
		}
		var state string
		if err := st.DB().QueryRow(`SELECT state FROM work_queue WHERE id=?`, id).Scan(&state); err != nil {
			t.Fatal(err)
		}
		if state != "PENDING" {
			t.Fatalf("distant-future row state=%q; want PENDING preserved", state)
		}
	})
}
