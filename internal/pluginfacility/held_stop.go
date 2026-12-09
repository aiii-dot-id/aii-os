package pluginfacility

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

type HeldStopState string

const (
	HeldStopStopping HeldStopState = "stopping"

	HeldStopStopped HeldStopState = "stopped"

	HeldStopNotStopped HeldStopState = "not_stopped"
)

type HeldStopper interface {
	MarkHeld(r Running)
	StopHeld(ctx context.Context, r Running) error
}

type stopRecord struct {
	id      string
	state   HeldStopState
	err     error
	retired bool
}

type retiringRun struct {
	running Running
	ev      Evidence
}

type heldTarget struct {
	gen   Generation
	lease *Lease

	running Running

	serving bool

	attempt *attempt
}

type execTarget struct {
	e *executor
	t heldTarget
}

func (e *executor) servingRunLocked() retiringRun {
	run := retiringRun{running: e.active}
	if e.active != nil && e.keptGen == e.activeGen {
		run.ev = e.kept
	}
	return run
}

func (e *executor) heldTargets(stops func(Evidence, Running) bool) []heldTarget {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []heldTarget
	if e.active != nil {
		if run := e.servingRunLocked(); stops(run.ev, run.running) {
			out = append(out, heldTarget{gen: e.activeGen, lease: e.activeLease, running: e.active, serving: true})
		}
	}
	for lease, run := range e.retiringRuns {
		if !lease.Discharged() && lease != e.activeLease && stops(run.ev, run.running) {
			out = append(out, heldTarget{gen: lease.Gen, lease: lease, running: run.running})
		}
	}
	if att := e.running; att != nil && !att.committed && att.lease != nil && att.verified != nil && (e.active == nil || att.gen != e.activeGen) {
		if stops(*att.verified, att.child) {
			out = append(out, heldTarget{gen: att.gen, lease: att.lease, running: att.child, attempt: att})
		}
	}
	return out
}

func (e *executor) stopHeld(t heldTarget) error {
	if t.attempt != nil {
		return e.awaitHeldAttempt(t)
	}
	detached := false
	if t.serving {
		e.mu.Lock()
		if e.active != nil && e.activeGen == t.gen {
			e.active, e.activeGen, e.activeLease = nil, 0, nil
			detached = true
		}
		e.mu.Unlock()
	}
	hs, _ := e.deps.Runtime.(HeldStopper)
	if hs != nil {
		hs.MarkHeld(t.running)
	}
	t.lease.Withdraw()
	var stopErr error
	if hs != nil {
		ctx, cancel := context.WithTimeout(context.Background(), e.retireTimeout())
		stopErr = stopHeldGuarded(ctx, hs, t.running)
		cancel()
	}
	if detached {
		e.mu.Lock()
		e.retiring = append(e.retiring, t.lease)
		e.mu.Unlock()
		ran, ret := retireOnce(e.retireTimeout(), t.lease)
		if ran {
			e.emit(Event{PluginID: e.id, Gen: t.gen, Kind: EventRetired, Retirement: &ret, At: e.now()})
		}
		if hs == nil && (!ran || !ret.Established) {
			return heldResidue(t.lease)
		}
		return stopErr
	}
	if hs == nil && !t.lease.Discharged() {
		return heldResidue(t.lease)
	}
	return stopErr
}

func stopHeldGuarded(ctx context.Context, hs HeldStopper, r Running) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("the stop panicked: %v", p)
		}
	}()
	return hs.StopHeld(ctx, r)
}

func (e *executor) awaitHeldAttempt(t heldTarget) error {
	bound := 2 * e.retireTimeout()
	timer := time.NewTimer(bound)
	defer timer.Stop()
	select {
	case <-t.attempt.done:
	case <-timer.C:
		return fmt.Errorf("its start had not ended %s after it was withdrawn", bound)
	}
	e.mu.Lock()
	ended := t.attempt.ended
	e.mu.Unlock()
	if ended != nil {
		return ended
	}
	if !t.lease.Discharged() {
		return heldResidue(t.lease)
	}
	return nil
}

func heldResidue(l *Lease) error {
	if residue := l.Residue(); len(residue) > 0 {
		return fmt.Errorf("retirement pending: %s", strings.Join(residue, "; "))
	}
	return fmt.Errorf("retirement pending")
}

func (f *Facility) HoldStopping(why string, stops func(Evidence, Running) bool) (work func()) {
	f.mu.Lock()
	if f.closed || f.held {
		f.mu.Unlock()
		return nil
	}

	f.held, f.heldWhy = true, why
	f.policy.Hold, f.policy.HoldWhy = true, why
	f.ringDoorbellsLocked()
	stale := f.overtakenLocked()
	var execs []*executor
	if stops != nil {
		execs = f.executorsLocked()
	}
	f.mu.Unlock()
	var named []execTarget
	if stops != nil {
		named = f.markHeldStops(collectHeldTargets(execs, stops, nil))
	}
	for _, w := range stale {
		w.withdraw()
	}
	f.publish()
	f.Poke("hold")
	if len(named) == 0 {
		return nil
	}
	return func() { f.runHeldStops(named, stops) }
}

func (f *Facility) executorsLocked() []*executor {
	out := make([]*executor, 0, len(f.execs))
	for _, e := range f.execs {
		out = append(out, e)
	}
	return out
}

func collectHeldTargets(execs []*executor, stops func(Evidence, Running) bool, skip map[Generation]bool) []execTarget {
	var out []execTarget
	seen := map[Generation]bool{}
	for _, e := range execs {
		for _, t := range e.heldTargets(stops) {
			if skip[t.gen] || seen[t.gen] {
				continue
			}
			seen[t.gen] = true
			out = append(out, execTarget{e: e, t: t})
		}
	}
	return out
}

func (f *Facility) markHeldStops(ts []execTarget) []execTarget {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.heldStops == nil {
		f.heldStops = map[Generation]*stopRecord{}
	}
	var out []execTarget
	for _, t := range ts {
		if _, ok := f.heldStops[t.t.gen]; ok {
			continue
		}
		f.heldStops[t.t.gen] = &stopRecord{id: t.e.id, state: HeldStopStopping}
		out = append(out, t)
	}
	return out
}

func (f *Facility) runHeldStops(first []execTarget, stops func(Evidence, Running) bool) {
	handled := map[Generation]bool{}
	run := func(ts []execTarget) {
		var wg sync.WaitGroup
		for _, t := range ts {
			if handled[t.t.gen] {
				continue
			}
			handled[t.t.gen] = true
			wg.Add(1)
			go func(t execTarget) {
				defer wg.Done()
				f.settleHeldStop(t.t.gen, t.e.stopHeld(t.t))
			}(t)
		}
		wg.Wait()
	}
	run(first)
	f.mu.Lock()
	still := f.held && !f.closed
	execs := f.executorsLocked()
	f.mu.Unlock()
	if still {
		if again := f.markHeldStops(collectHeldTargets(execs, stops, handled)); len(again) > 0 {
			run(again)
		}
	}
	f.sayHeldStops(handled)
}

func (f *Facility) settleHeldStop(gen Generation, err error) {
	f.mu.Lock()
	hs := f.heldStops[gen]
	if hs == nil || hs.state != HeldStopStopping {
		f.mu.Unlock()
		return
	}
	if err == nil || hs.retired {
		hs.state, hs.err = HeldStopStopped, nil
	} else {
		hs.state, hs.err = HeldStopNotStopped, err
	}
	line := hs.line(gen)
	f.mu.Unlock()
	f.cfg.Log("%s", line)
	f.publish()
}

func (f *Facility) heldStopRetiredLocked(gen Generation) string {
	hs := f.heldStops[gen]
	if hs == nil {
		return ""
	}
	hs.retired = true
	if hs.state != HeldStopNotStopped {
		return ""
	}
	hs.state, hs.err = HeldStopStopped, nil
	return hs.line(gen)
}

func (hs *stopRecord) line(gen Generation) string {
	if hs.state == HeldStopStopped {
		return fmt.Sprintf("plugin %s: stopped because the host holds still; its child is reaped (generation %d)", hs.id, gen)
	}
	return fmt.Sprintf("plugin %s: the host holds still, and its stop did not complete (generation %d): %v", hs.id, gen, hs.err)
}

func (f *Facility) sayHeldStops(gens map[Generation]bool) {
	f.mu.Lock()
	var stopped int
	var not []string
	for gen := range gens {
		hs := f.heldStops[gen]
		switch {
		case hs == nil:
		case hs.state == HeldStopStopped:
			stopped++
		default:
			not = append(not, fmt.Sprintf("%s (generation %d): %v", hs.id, gen, hs.err))
		}
	}
	f.mu.Unlock()
	if len(not) == 0 {
		f.cfg.Log("plugins: the hold's stop has ended: %d native activation(s) stopped", stopped)
		return
	}
	sort.Strings(not)
	f.cfg.Log("plugins: the hold's stop has ended: %d native activation(s) stopped; %d did not: %s", stopped, len(not), strings.Join(not, "; "))
}

func (f *Facility) heldStopOfLocked(id string) (HeldStopState, string) {
	var state HeldStopState
	var why string
	for _, hs := range f.heldStops {
		if hs.id != id {
			continue
		}
		switch {
		case hs.state == HeldStopNotStopped:
			if state != HeldStopNotStopped {
				state, why = HeldStopNotStopped, hs.err.Error()
			}
		case hs.state == HeldStopStopping && state != HeldStopNotStopped:
			state = HeldStopStopping
		case state == "":
			state = HeldStopStopped
		}
	}
	return state, why
}

func (f *Facility) forgetHeldStopsLocked(id string) {
	for gen, hs := range f.heldStops {
		if hs.id == id {
			delete(f.heldStops, gen)
		}
	}
}
