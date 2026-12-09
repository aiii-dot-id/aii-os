package pluginfacility

import (
	"context"
	"errors"
	"io/fs"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type pinUnreadyErr struct{ remedy string }

func (e pinUnreadyErr) Error() string   { return "child did not become ready" }
func (e pinUnreadyErr) Unready() string { return e.remedy }

type pinPackageFinalNetworkErr struct {
	remedy string
}

func (e pinPackageFinalNetworkErr) Error() string        { return "package+final+network" }
func (e pinPackageFinalNetworkErr) WaitsOnPackage() bool { return true }
func (e pinPackageFinalNetworkErr) Final() string        { return e.remedy }
func (e pinPackageFinalNetworkErr) WaitsOnNetwork() bool { return true }

type pinRetirementPendingErr struct{}

func (pinRetirementPendingErr) Error() string           { return "child retirement still pending" }
func (pinRetirementPendingErr) RetirementPending() bool { return true }

type pinTerminalRunning struct {
	*fakeRunning
	terminated chan struct{}
	failErr    error
}

func (r *pinTerminalRunning) Terminated() <-chan struct{} { return r.terminated }
func (r *pinTerminalRunning) Failure() ([]time.Time, error) {
	return []time.Time{time.Unix(1700000000, 0).UTC()}, r.failErr
}

type pinValidatingRuntime struct {
	*fakeRuntime
	onVerify  func()
	validate  func(ctx context.Context, r Running) (Checks, error)
	makeChild func(id, tag string, lease *Lease) Running
}

func (r *pinValidatingRuntime) Verify(ctx context.Context, pkg string) (Evidence, error) {
	if r.onVerify != nil {
		r.onVerify()
	}
	return r.fakeRuntime.Verify(ctx, pkg)
}

func (r *pinValidatingRuntime) Start(ctx context.Context, p Prepared, lease *Lease) (Running, error) {
	run, err := r.fakeRuntime.Start(ctx, p, lease)
	if err != nil || r.makeChild == nil {
		return run, err
	}
	return r.makeChild(p.Evidence.ID, p.Evidence.Package, lease), nil
}

func (r *pinValidatingRuntime) Stop(ctx context.Context, run Running) (Retirement, error) {
	if tr, ok := run.(*pinTerminalRunning); ok {
		run = tr.fakeRunning
	}
	return r.fakeRuntime.Stop(ctx, run)
}

func (r *pinValidatingRuntime) Validate(ctx context.Context, run Running) (Checks, error) {
	r.note("validate")
	if r.validate != nil {
		return r.validate(ctx, run)
	}
	return Checks{}, nil
}

func TestActivateSplitPinsTimingExcludesPreVerifyWaitAndPendingRetirementRefusesEarly(t *testing.T) {
	t.Run("retirementPending refuses immediately at StageAdmit without calling Verify or sampling stageStart", func(t *testing.T) {
		rt := newFakeRuntime()
		col := &collector{}
		var nowCalls atomic.Int32
		var startedCalls, refusedCalls atomic.Int32
		baseTime := time.Unix(1700000000, 0).UTC()
		ctx, cancel := context.WithCancel(context.Background())
		var gen Generation
		e := newExecutor("id.example.p", executorDeps{
			Runtime: rt,
			NextGen: func() Generation { gen++; return gen },
			Now: func() time.Time {
				n := nowCalls.Add(1)
				return baseTime.Add(time.Duration(n) * time.Millisecond)
			},
			Emit: func(ev Event) {
				switch ev.Kind {
				case EventStarted:
					startedCalls.Store(nowCalls.Load())
				case EventRefused:
					refusedCalls.Store(nowCalls.Load())
				}
				col.emit(ev)
			},
		}, ctx)
		t.Cleanup(func() { cancel(); e.Close(); e.Wait() })

		stuck := NewLease(99)
		stuck.Hold("stuck-child", func() error { return errors.New("still running") })
		e.mu.Lock()
		e.retiring = append(e.retiring, stuck)
		e.mu.Unlock()

		c := newCommand(cmdActivate, "p1", "h1")
		e.Send(c)
		waitDone(t, c, "pending retirement refusal")

		ref := col.last(EventRefused)
		if ref == nil || ref.Refusal == nil {
			t.Fatalf("expected EventRefused, got %v", col.kinds())
		}
		if ref.Refusal.Stage != StageAdmit || ref.Refusal.Class != ClassTransient || !errors.Is(ref.Refusal.Cause, errRetirementPending) {
			t.Fatalf("unexpected refusal: %+v", ref.Refusal)
		}
		if len(rt.seen()) != 0 {
			t.Fatalf("Verify must not be called while retirement is pending; saw runtime calls %v", rt.seen())
		}

		if got := refusedCalls.Load() - startedCalls.Load(); got != 1 {
			t.Fatalf("e.now() calls between EventStarted and EventRefused = %d (started=%d refused=%d), want 1 (stageStart must be sampled strictly after retirementPending())",
				got, startedCalls.Load(), refusedCalls.Load())
		}
	})

	t.Run("StageVerify duration starts after EventStarted and retirementPending check", func(t *testing.T) {
		var clockMu sync.Mutex
		now := time.Unix(1700000000, 0).UTC()
		advance := func(d time.Duration) {
			clockMu.Lock()
			now = now.Add(d)
			clockMu.Unlock()
		}
		readClock := func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return now
		}

		rt := &pinValidatingRuntime{
			fakeRuntime: newFakeRuntime(),
			onVerify:    func() { advance(120 * time.Millisecond) },
		}
		col := &collector{}
		ctx, cancel := context.WithCancel(context.Background())
		var gen Generation
		e := newExecutor("id.example.p", executorDeps{
			Runtime: rt,
			NextGen: func() Generation { gen++; return gen },
			Now:     readClock,
			Emit: func(ev Event) {
				if ev.Kind == EventStarted {

					advance(5 * time.Second)
				}
				col.emit(ev)
			},
		}, ctx)
		t.Cleanup(func() { cancel(); e.Close(); e.Wait() })

		c := newCommand(cmdActivate, "p1", "h1")
		e.Send(c)
		waitDone(t, c, "timed activation")

		actEv := col.last(EventActive)
		if actEv == nil {
			t.Fatalf("expected EventActive, got %v", col.kinds())
		}
		got := actEv.Timings[StageVerify]
		if got != 120*time.Millisecond {
			t.Fatalf("StageVerify timing = %v, want 120ms (pre-Verify wait must not be charged to Verify)", got)
		}
	})
}

func TestActivateSplitPinsErrServingEndedClearsOldActiveAndEmitsCrashBeforeCandidateRefusal(t *testing.T) {
	var serveTerm chan struct{}
	rt := &pinValidatingRuntime{
		fakeRuntime: newFakeRuntime(),
		makeChild: func(id, tag string, lease *Lease) Running {
			fr := &fakeRunning{id: id, tag: tag, lease: lease}
			if tag == "p1" {
				serveTerm = make(chan struct{})
				return &pinTerminalRunning{fakeRunning: fr, terminated: serveTerm, failErr: errors.New("serving child died")}
			}
			return fr
		},
	}
	col := &collector{}
	ctx, cancel := context.WithCancel(context.Background())
	var genMu sync.Mutex
	var gen Generation
	e := newExecutor("id.example.p", executorDeps{
		Runtime: rt,
		NextGen: func() Generation { genMu.Lock(); defer genMu.Unlock(); gen++; return gen },
		Emit:    col.emit,
	}, ctx)
	t.Cleanup(func() { cancel(); e.Close(); e.Wait() })

	c1 := newCommand(cmdActivate, "p1", "h1")
	e.Send(c1)
	waitDone(t, c1, "gen 1 activation")
	if serveTerm == nil {
		t.Fatal("expected terminal serving child for p1")
	}

	rt.startGate = make(chan struct{})
	c2 := newCommand(cmdUpdate, "p2", "h2")
	e.Send(c2)
	select {
	case tag := <-rt.entered:
		if tag != "p1" {
			t.Fatalf("expected first entered tag p1, got %q", tag)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timeout draining p1 entered")
	}
	select {
	case tag := <-rt.entered:
		if tag != "p2" {
			t.Fatalf("expected p2 entered Start, got %q", tag)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for p2 Start")
	}
	close(serveTerm)
	waitDone(t, c2, "gen 2 refusal after serving crash")

	col.mu.Lock()
	evs := append([]Event(nil), col.ev...)
	col.mu.Unlock()
	crashIdx, candIdx := -1, -1
	var retiredGen1 *Event
	for i, ev := range evs {
		if ev.Kind == EventRefused && ev.Refusal != nil {
			if ev.Gen == 1 && ev.Refusal.Stage == StageCrashed && crashIdx < 0 {
				crashIdx = i
			}
			if ev.Gen == 2 && ev.Refusal.Stage == StageCancelled && errors.Is(ev.Refusal.Cause, errServingEnded) && candIdx < 0 {
				candIdx = i
			}
		}
		if ev.Kind == EventRetired && ev.Gen == 1 && retiredGen1 == nil {
			evCopy := ev
			retiredGen1 = &evCopy
		}
	}
	if crashIdx < 0 || candIdx < 0 {
		t.Fatalf("expected both gen 1 StageCrashed and gen 2 StageCancelled refusals; got events %+v", evs)
	}
	if crashIdx >= candIdx {
		t.Fatalf("serving crash (idx %d) must be emitted BEFORE candidate refusal (idx %d)", crashIdx, candIdx)
	}
	if retiredGen1 == nil || retiredGen1.Retirement == nil || !retiredGen1.Retirement.Established {
		t.Fatalf("gen 1 must retire with Established=true; got EventRetired=%+v", retiredGen1)
	}
	if retiredGen1.Refusal == nil || retiredGen1.Refusal.Cleanup != nil {
		t.Fatalf("gen 1 retirement must report nil Cleanup; got Refusal=%+v", retiredGen1.Refusal)
	}
	if !slices.Contains(rt.seen(), "stop:p1") {
		t.Fatalf("expected runtime Stop to record stop:p1; got calls %v", rt.seen())
	}
	e.mu.Lock()
	activeAfter, activeGenAfter := e.active, e.activeGen
	e.mu.Unlock()
	if activeAfter != nil || activeGenAfter != 0 {
		t.Fatalf("crashed serving child must be cleared from e.active; got active=%v gen=%d", activeAfter, activeGenAfter)
	}
}

func TestActivateSplitPinsRefusalClassificationPrecedence(t *testing.T) {
	t.Run("Unready at StageStart becomes StageReadiness with Unready remedy", func(t *testing.T) {
		rt := newFakeRuntime()
		rt.startErr = pinUnreadyErr{remedy: "raise readiness bound"}
		col := &collector{}
		ctx, cancel := context.WithCancel(context.Background())
		var gen Generation
		e := newExecutor("id.example.p", executorDeps{
			Runtime: rt,
			NextGen: func() Generation { gen++; return gen },
			Emit:    col.emit,
		}, ctx)
		t.Cleanup(func() { cancel(); e.Close(); e.Wait() })

		c := newCommand(cmdActivate, "p1", "h1")
		e.Send(c)
		waitDone(t, c, "unready refusal")

		ref := col.last(EventRefused)
		if ref == nil || ref.Refusal == nil {
			t.Fatalf("expected EventRefused, got %v", col.kinds())
		}
		if ref.Refusal.Stage != StageReadiness || ref.Refusal.Remedy != "raise readiness bound" {
			t.Fatalf("got stage=%s remedy=%q, want StageReadiness + Unready remedy", ref.Refusal.Stage, ref.Refusal.Remedy)
		}
	})

	t.Run("StageVerify unreadable path error becomes ClassTransient with nil WakeOn", func(t *testing.T) {
		rt := newFakeRuntime()
		rt.verifyErr = &fs.PathError{Op: "open", Path: "/tmp/pkg.aiip", Err: fs.ErrPermission}
		col := &collector{}
		ctx, cancel := context.WithCancel(context.Background())
		var gen Generation
		e := newExecutor("id.example.p", executorDeps{
			Runtime: rt,
			NextGen: func() Generation { gen++; return gen },
			Emit:    col.emit,
		}, ctx)
		t.Cleanup(func() { cancel(); e.Close(); e.Wait() })

		c := newCommand(cmdActivate, "p1", "h1")
		e.Send(c)
		waitDone(t, c, "unreadable verify refusal")

		ref := col.last(EventRefused)
		if ref == nil || ref.Refusal == nil {
			t.Fatalf("expected EventRefused, got %v", col.kinds())
		}
		if ref.Refusal.Stage != StageVerify || ref.Refusal.Class != ClassTransient || len(ref.Refusal.WakeOn) != 0 {
			t.Fatalf("got stage=%s class=%s wakeOn=%v, want StageVerify ClassTransient nil", ref.Refusal.Stage, ref.Refusal.Class, ref.Refusal.WakeOn)
		}
	})

	t.Run("Final plus NetworkBound outranks PackageBound remedy and appends InputNetwork", func(t *testing.T) {
		rt := newFakeRuntime()
		rt.prepareErr = pinPackageFinalNetworkErr{remedy: "check network then retry"}
		col := &collector{}
		ctx, cancel := context.WithCancel(context.Background())
		var gen Generation
		e := newExecutor("id.example.p", executorDeps{
			Runtime: rt,
			NextGen: func() Generation { gen++; return gen },
			Emit:    col.emit,
		}, ctx)
		t.Cleanup(func() { cancel(); e.Close(); e.Wait() })

		c := newCommand(cmdActivate, "p1", "h1")
		e.Send(c)
		waitDone(t, c, "final+network refusal")

		ref := col.last(EventRefused)
		if ref == nil || ref.Refusal == nil {
			t.Fatalf("expected EventRefused, got %v", col.kinds())
		}
		wantWake := []Input{InputPackage, InputConfig, InputNetwork}
		if ref.Refusal.Class != ClassPermanent || ref.Refusal.Remedy != "check network then retry" || !slices.Equal(ref.Refusal.WakeOn, wantWake) {
			t.Fatalf("got class=%s remedy=%q wakeOn=%v, want permanent + Final remedy + %v", ref.Refusal.Class, ref.Refusal.Remedy, ref.Refusal.WakeOn, wantWake)
		}
	})

	t.Run("att.ended prefers ref.Cleanup over RetirementPending", func(t *testing.T) {
		rt := newFakeRuntime()
		rt.startErr = pinRetirementPendingErr{}
		col := &collector{}
		ctx, cancel := context.WithCancel(context.Background())
		var gen Generation
		e := newExecutor("id.example.p", executorDeps{
			Runtime: rt,
			NextGen: func() Generation { gen++; return gen },
			Emit:    col.emit,
		}, ctx)
		t.Cleanup(func() { cancel(); e.Close(); e.Wait() })

		cleanupErr := errors.New("cleanup release failed")
		lease := NewLease(1)
		lease.Hold("extra", func() error { return cleanupErr })
		att := &attempt{gen: 1, lease: lease, done: make(chan struct{})}
		c := newCommand(cmdActivate, "p1", "h1").withActivation(1, lease)
		e.activate(ctx, 1, c, func() {}, att)
		if !errors.Is(att.ended, cleanupErr) {
			t.Fatalf("att.ended = %v, want cleanupErr (%v) to outrank RetirementPending", att.ended, cleanupErr)
		}
	})
}

func TestActivateSplitPinsHoldReleaseOrderStopChildBeforeReservation(t *testing.T) {
	rt := newFakeRuntime()
	rt.healthErr = errors.New("health check failed")
	col := &collector{}
	ctx, cancel := context.WithCancel(context.Background())
	var gen Generation
	e := newExecutor("id.example.p", executorDeps{
		Runtime: rt,
		NextGen: func() Generation { gen++; return gen },
		Emit:    col.emit,
		Admit: func(ctx context.Context, gen Generation, p Prepared, waiting func(string)) (func(), string, error) {
			rt.note("admit-reserve")
			return func() { rt.note("release:reservation") }, "admitted", nil
		},
	}, ctx)
	t.Cleanup(func() { cancel(); e.Close(); e.Wait() })

	c := newCommand(cmdActivate, "p1", "h1")
	e.Send(c)
	waitDone(t, c, "failed health release order")

	seen := rt.seen()
	stopIdx := slices.Index(seen, "stop:p1")
	resIdx := slices.Index(seen, "release:reservation")
	if stopIdx < 0 || resIdx < 0 {
		t.Fatalf("expected both stop:p1 and release:reservation in %v", seen)
	}
	if stopIdx >= resIdx {
		t.Fatalf("child stop (idx %d) must happen BEFORE reservation release (idx %d); calls=%v", stopIdx, resIdx, seen)
	}
}

func TestActivateSplitPinsValidationR206Accounting(t *testing.T) {
	t.Run("verr with Ran==0 skips Checked", func(t *testing.T) {
		verr := errors.New("validator unreachable")
		checkedCalled := false
		rt := &pinValidatingRuntime{
			fakeRuntime: newFakeRuntime(),
			validate: func(ctx context.Context, r Running) (Checks, error) {
				return Checks{Variant: "v1", Ran: 0}, verr
			},
		}
		col := &collector{}
		ctx, cancel := context.WithCancel(context.Background())
		var gen Generation
		e := newExecutor("id.example.p", executorDeps{
			Runtime: rt,
			NextGen: func() Generation { gen++; return gen },
			Emit:    col.emit,
			Checked: func(packageHash string, c Checks) (ChecksVerdict, error) {
				checkedCalled = true
				return ChecksVerdict{State: "bad"}, errors.New("should not run")
			},
		}, ctx)
		t.Cleanup(func() { cancel(); e.Close(); e.Wait() })

		c := newCommand(cmdActivate, "p1", "h1")
		e.Send(c)
		waitDone(t, c, "validation ran=0 refusal")

		if checkedCalled {
			t.Fatal("deps.Checked must NOT be called when verr != nil and checks.Ran == 0")
		}
		ref := col.last(EventRefused)
		if ref == nil || ref.Refusal == nil || ref.Refusal.Stage != StageValidation || !errors.Is(ref.Refusal.Cause, verr) {
			t.Fatalf("unexpected refusal: %+v", ref)
		}
	})

	t.Run("verr with Ran>0 still records verdict and ferr outranks verr", func(t *testing.T) {
		verr := errors.New("session hung after checks")
		ferr := errors.New("fixed check failure outranks verr")
		checkedCalled := false
		rt := &pinValidatingRuntime{
			fakeRuntime: newFakeRuntime(),
			validate: func(ctx context.Context, r Running) (Checks, error) {
				return Checks{Variant: "v1", Ran: 2}, verr
			},
		}
		col := &collector{}
		ctx, cancel := context.WithCancel(context.Background())
		var gen Generation
		e := newExecutor("id.example.p", executorDeps{
			Runtime: rt,
			NextGen: func() Generation { gen++; return gen },
			Emit:    col.emit,
			Checked: func(packageHash string, c Checks) (ChecksVerdict, error) {
				checkedCalled = true
				return ChecksVerdict{State: "failed_for_good", Variant: c.Variant, Timeouts: 3}, ferr
			},
		}, ctx)
		t.Cleanup(func() { cancel(); e.Close(); e.Wait() })

		c := newCommand(cmdActivate, "p1", "h1")
		e.Send(c)
		waitDone(t, c, "validation ran>0 ferr outranks verr")

		if !checkedCalled {
			t.Fatal("deps.Checked must be called when checks.Ran > 0 even if verr != nil")
		}
		ref := col.last(EventRefused)
		if ref == nil || ref.Refusal == nil || ref.Checks == nil {
			t.Fatalf("expected EventRefused with Checks verdict, got %+v", ref)
		}
		if ref.Checks.State != "failed_for_good" || !errors.Is(ref.Refusal.Cause, ferr) {
			t.Fatalf("got checks=%+v cause=%v, want failed_for_good and ferr", ref.Checks, ref.Refusal.Cause)
		}
	})
}

func TestActivateSplitPinsTwoFenceRedirectCommitAndInFlightWithdrawal(t *testing.T) {
	t.Run("deps.Commit returning false withdraws lease and skips Redirect", func(t *testing.T) {
		rt := newFakeRuntime()
		col := &collector{}
		ctx, cancel := context.WithCancel(context.Background())
		var gen Generation
		e := newExecutor("id.example.p", executorDeps{
			Runtime: rt,
			NextGen: func() Generation { gen++; return gen },
			Emit:    col.emit,
			Commit:  func(g Generation) bool { return false },
		}, ctx)
		t.Cleanup(func() { cancel(); e.Close(); e.Wait() })

		lease := NewLease(1)
		c := newCommand(cmdActivate, "p1", "h1").withActivation(1, lease)
		e.Send(c)
		waitDone(t, c, "commit false refusal")

		if lease.Authorized() {
			t.Fatal("lease must be withdrawn when deps.Commit returns false")
		}
		if slices.Contains(rt.seen(), "admit") || slices.Contains(rt.seen(), "redirect") {
			t.Fatalf("Redirect must not be called when deps.Commit returns false; calls=%v", rt.seen())
		}
		ref := col.last(EventRefused)
		if ref == nil || ref.Refusal == nil || ref.Refusal.Stage != StageCancelled || !errors.Is(ref.Refusal.Cause, errSuperseded) {
			t.Fatalf("unexpected refusal: %+v", ref)
		}
	})

	t.Run("in-flight withdrawal during Redirect rolls back active, retires predecessor, and omits EventActive", func(t *testing.T) {
		rt := newFakeRuntime()
		col := &collector{}
		ctx, cancel := context.WithCancel(context.Background())
		var genMu sync.Mutex
		var gen Generation
		e := newExecutor("id.example.p", executorDeps{
			Runtime: rt,
			NextGen: func() Generation { genMu.Lock(); defer genMu.Unlock(); gen++; return gen },
			Emit:    col.emit,
		}, ctx)
		t.Cleanup(func() { cancel(); e.Close(); e.Wait() })

		c1 := newCommand(cmdActivate, "p1", "h1")
		e.Send(c1)
		waitDone(t, c1, "initial p1 activation")

		rt.redirectGate = make(chan struct{})
		c2 := newCommand(cmdUpdate, "p2", "h2")
		e.Send(c2)
		waitFor(t, "p2 to enter Redirect", func() bool {
			return slices.Contains(rt.seen(), "redirect")
		})
		e.Close()
		close(rt.redirectGate)
		waitDone(t, c2, "p2 withdrawn in flight")
		e.Wait()

		col.mu.Lock()
		evs := append([]Event(nil), col.ev...)
		col.mu.Unlock()
		for _, ev := range evs {
			if ev.Kind == EventActive && ev.Gen == 2 {
				t.Fatalf("withdrawn gen 2 must NOT emit EventActive; events=%+v", evs)
			}
		}
		seen := rt.seen()
		if !slices.Contains(seen, "stop:p1") || !slices.Contains(seen, "stop:p2") {
			t.Fatalf("both displaced predecessor p1 and withdrawn candidate p2 must be stopped; calls=%v", seen)
		}
		e.mu.Lock()
		activeEnd := e.active
		e.mu.Unlock()
		if activeEnd != nil {
			t.Fatalf("e.active must be nil after in-flight withdrawal, got %v", activeEnd)
		}
	})

	t.Run("successful redirect publishes EventActive BEFORE retiring predecessor", func(t *testing.T) {
		rt := newFakeRuntime()
		var orderMu sync.Mutex
		var order []string
		record := func(s string) {
			orderMu.Lock()
			order = append(order, s)
			orderMu.Unlock()
		}
		ctx, cancel := context.WithCancel(context.Background())
		var genMu sync.Mutex
		var gen Generation
		var spawnCount atomic.Int32
		e := newExecutor("id.example.p", executorDeps{
			Runtime: rt,
			NextGen: func() Generation { genMu.Lock(); defer genMu.Unlock(); gen++; return gen },
			Spawn: func(f func()) bool {
				if spawnCount.Add(1) == 1 {
					go f()
					return true
				}
				f()
				return true
			},
			Emit: func(ev Event) {
				if ev.Kind == EventActive && ev.Gen == 2 {
					record("event:active:2")
				}
				if ev.Kind == EventRetired && ev.Gen == 1 {
					record("event:retired:1")
				}
			},
		}, ctx)
		t.Cleanup(func() { cancel(); e.Close(); e.Wait() })

		c1 := newCommand(cmdActivate, "p1", "h1")
		e.Send(c1)
		waitDone(t, c1, "gen 1")
		c2 := newCommand(cmdUpdate, "p2", "h2")
		e.Send(c2)
		waitDone(t, c2, "gen 2")

		orderMu.Lock()
		got := append([]string(nil), order...)
		orderMu.Unlock()
		actIdx := slices.Index(got, "event:active:2")
		retIdx := slices.Index(got, "event:retired:1")
		if actIdx < 0 || retIdx < 0 || actIdx >= retIdx {
			t.Fatalf("EventActive(gen 2) must precede EventRetired(gen 1); got order %v", got)
		}
	})
}
