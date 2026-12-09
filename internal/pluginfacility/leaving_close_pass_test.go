package pluginfacility

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestNothingAsksAStopAfterTheLeavingsAsk(t *testing.T) {
	const pkg = "one.aiiospkg"
	stops := func(rt *busyRuntime) (asked int64, started int) {
		for _, c := range strings.Split(rt.seen(), ",") {
			if strings.HasPrefix(c, "start:") {
				started++
			}
		}
		return rt.asked.Load(), started
	}

	t.Run("a pass begun before Close", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			rt := &busyRuntime{sharedRuntime: newSharedRuntime(), pendingOnly: true}
			var hold atomic.Bool
			held, release := make(chan struct{}), make(chan struct{})
			f := New(Config{Runtime: rt, Capacity: ampleCapacity{}, RetireTimeout: 5 * time.Second, BeforePass: func() {
				if hold.CompareAndSwap(true, false) {
					close(held)
					<-release
				}
			}})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			f.Attach(ctx)
			f.Observe(obs(pkg), Policy{Revision: 1})
			synctest.Wait()
			if viewOf(f, idOf(pkg)).State != StateActive {
				t.Fatalf("rig: the package serves: %+v", f.Snapshot())
			}
			_, startedBefore := stops(rt)
			rt.busy.Store(-1)
			hold.Store(true)
			f.Poke("a pass begun before Close")
			<-held
			f.Close()
			close(release)
			synctest.Wait()
			asked, started := stops(rt)
			if asked != 1 || started != startedBefore {
				t.Fatalf("a pass begun before Close asked the stop after the leaving's ask: asked %d times, started %d after Close; want one ask and no start", asked, started-startedBefore)
			}
			if left := f.Unretired(); len(left) != 0 {
				t.Fatalf("nothing is named as left behind: %v", left)
			}
		})
	})

	t.Run("a retry admitted before Close", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var hold atomic.Bool
			held, release := make(chan struct{}), make(chan struct{})

			var rt *busyRuntime
			spawn := func(fn func()) bool {
				if hold.Load() && rt.asked.Load() >= 1 && hold.CompareAndSwap(true, false) {
					go func() {
						close(held)
						<-release
						fn()
					}()
					return true
				}
				go fn()
				return true
			}
			rt = &busyRuntime{sharedRuntime: newSharedRuntime(), pendingOnly: true}
			f := New(Config{Runtime: rt, Capacity: ampleCapacity{}, RetireTimeout: 5 * time.Second, Spawn: spawn})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			f.Attach(ctx)
			f.Observe(obs(pkg), Policy{Revision: 1})
			synctest.Wait()
			if viewOf(f, idOf(pkg)).State != StateActive {
				t.Fatalf("rig: the package serves: %+v", f.Snapshot())
			}
			rt.busy.Store(-1)
			hold.Store(true)
			f.Observe(nil, Policy{Revision: 2})
			<-held
			synctest.Wait()
			if got := rt.asked.Load(); got != 1 {
				t.Fatalf("rig: the retirement was asked once before Close, got %d", got)
			}
			f.Close()
			close(release)
			synctest.Wait()
			if got := rt.asked.Load(); got != 2 {
				t.Fatalf("a retry admitted before Close asked the stop after the leaving's ask: asked %d times; want two, the first retirement's and the leaving's", got)
			}
		})
	})

	t.Run("a retry asking when Close begins", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			rt := &heldAskRuntime{busyRuntime: &busyRuntime{sharedRuntime: newSharedRuntime(), pendingOnly: true}, at: 2, held: make(chan struct{}), release: make(chan struct{})}
			f := New(Config{Runtime: rt, Capacity: ampleCapacity{}, RetireTimeout: 5 * time.Second})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			f.Attach(ctx)
			f.Observe(obs(pkg), Policy{Revision: 1})
			synctest.Wait()
			if viewOf(f, idOf(pkg)).State != StateActive {
				t.Fatalf("rig: the package serves: %+v", f.Snapshot())
			}
			rt.busy.Store(-1)
			f.Observe(nil, Policy{Revision: 2})
			<-rt.held
			closed := make(chan struct{})
			go func() { defer close(closed); f.Close() }()
			synctest.Wait()
			select {
			case <-closed:
				close(rt.release)
				t.Fatalf("Close returned while a retry was still asking the stop: the leaving's ask was made before it ended, or not at all (asked %d times)", rt.asked.Load())
			default:
			}
			close(rt.release)
			synctest.Wait()
			<-closed
			if got := rt.asked.Load(); got != 3 {
				t.Fatalf("asked %d times; want three, the leaving's the last", got)
			}
		})
	})

	t.Run("a retry asking when the host's lifetime ends before Close", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			rt := &heldAskRuntime{busyRuntime: &busyRuntime{sharedRuntime: newSharedRuntime(), pendingOnly: true}, at: 2, held: make(chan struct{}), release: make(chan struct{})}
			f := New(Config{Runtime: rt, Capacity: ampleCapacity{}, RetireTimeout: 5 * time.Second})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			f.Attach(ctx)
			f.Observe(obs(pkg), Policy{Revision: 1})
			synctest.Wait()
			if viewOf(f, idOf(pkg)).State != StateActive {
				t.Fatalf("rig: the package serves: %+v", f.Snapshot())
			}
			rt.busy.Store(-1)
			f.Observe(nil, Policy{Revision: 2})
			<-rt.held
			cancel()
			synctest.Wait()
			close(rt.release)
			synctest.Wait()
			f.Close()
			synctest.Wait()
			if asked, left := rt.asked.Load(), f.Unretired(); asked != 3 && len(left) == 0 {
				t.Fatalf("the host's lifetime ended while a retry was asking, and the leaving made no last ask and named nothing: asked %d times", asked)
			}
		})
	})

	t.Run("a retry that ends near the leaving's bound leaves the last ask what remains", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			const bound = time.Second
			rt := &heldAskRuntime{busyRuntime: &busyRuntime{sharedRuntime: newSharedRuntime(), pendingOnly: true}, at: 2, honor: 3, held: make(chan struct{}), release: make(chan struct{})}
			f, cancel := serveHeld(t, rt, bound)
			cancel()
			began := time.Now()
			synctest.Wait()
			time.Sleep(bound - 30*time.Millisecond)
			close(rt.release)
			f.Close()
			synctest.Wait()
			if got := rt.asked.Load(); got != 3 {
				t.Fatalf("rig: the leaving made its last ask after the retry's: asked %d times, want 3", got)
			}
			if given := rt.givenDeadline(); given.IsZero() || given.After(began.Add(bound)) {
				t.Fatalf("the leaving's last ask was given until %s after the leaving began, past its bound of %s", given.Sub(began), bound)
			}
		})
	})

	t.Run("a retry that holds the ledger past the leaving's bound is named", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			const bound = time.Second
			rt := &heldAskRuntime{busyRuntime: &busyRuntime{sharedRuntime: newSharedRuntime(), pendingOnly: true}, at: 2, held: make(chan struct{}), release: make(chan struct{})}
			f, cancel := serveHeld(t, rt, bound)
			cancel()
			began := time.Now()
			closed := make(chan struct{})
			go func() { defer close(closed); f.Close() }()
			synctest.Wait()
			<-closed
			took := time.Since(began)
			left := f.Unretired()
			close(rt.release)
			synctest.Wait()
			if took > bound {
				t.Errorf("Close waited %s behind a retry holding the ledger; the leaving's bound is %s", took, bound)
			}
			if len(left) != 1 || !strings.Contains(left[0], idOf(pkg)) || !strings.Contains(left[0], "another release of its activation") {
				t.Errorf("the lease the leaving could not ask within its bound is not named with why: %v", left)
			}
			if got := rt.asked.Load(); got != 2 {
				t.Errorf("asked %d times; want two, the first retirement's and the retry's", got)
			}
		})
	})

	t.Run("a retry that discharges the lease during the leaving's last pause leaves nothing named", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			const bound = time.Second
			rt := &heldAskRuntime{busyRuntime: &busyRuntime{sharedRuntime: newSharedRuntime(), pendingOnly: true}, at: 2, held: make(chan struct{}), release: make(chan struct{})}
			f, cancel := serveHeld(t, rt, bound)
			rt.busy.Store(0)
			cancel()
			synctest.Wait()
			time.Sleep(bound - 15*time.Millisecond)
			close(rt.release)
			f.Close()
			synctest.Wait()
			if left := f.Unretired(); len(left) != 0 {
				t.Errorf("the retry discharged the lease before the bound, and Close names it: %v", left)
			}
			if got := rt.asked.Load(); got != 2 {
				t.Errorf("asked %d times; want two, the first retirement's and the retry's", got)
			}
		})
	})
}

func serveHeld(t *testing.T, rt *heldAskRuntime, bound time.Duration) (*Facility, context.CancelFunc) {
	t.Helper()
	const pkg = "one.aiiospkg"
	f := New(Config{Runtime: rt, Capacity: ampleCapacity{}, RetireTimeout: bound})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	f.Attach(ctx)
	f.Observe(obs(pkg), Policy{Revision: 1})
	synctest.Wait()
	if viewOf(f, idOf(pkg)).State != StateActive {
		t.Fatalf("rig: the package serves: %+v", f.Snapshot())
	}
	rt.busy.Store(-1)
	f.Observe(nil, Policy{Revision: 2})
	<-rt.held
	return f, cancel
}

type heldAskRuntime struct {
	*busyRuntime
	at, honor     int64
	held, release chan struct{}
	mu            sync.Mutex
	given         time.Time
}

func (h *heldAskRuntime) Stop(ctx context.Context, r Running) (Retirement, error) {
	n := h.asked.Load() + 1
	if n == h.at {
		close(h.held)
		<-h.release
	}
	if h.honor != 0 && n == h.honor {
		dl, _ := ctx.Deadline()
		h.mu.Lock()
		h.given = dl
		h.mu.Unlock()
		<-ctx.Done()
	}
	return h.busyRuntime.Stop(ctx, r)
}

func (h *heldAskRuntime) givenDeadline() time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.given
}
