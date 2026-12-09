//go:build !windows

package tools

import (
	"errors"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

type fakeSend struct {
	n    int
	sig  syscall.Signal
	held bool
}

type fakeJobsOS struct {
	mu       sync.Mutex
	next     int
	starts   int
	startErr error
	reaped   map[int]int
	sends    []fakeSend
	sendErr  map[int]error
	failAll  error
	holdAll  bool
	hidden   map[int]bool
	groups   map[int]groupRead
	reads    int
	onSend   func(n int, sig syscall.Signal)
	onRead   func(ns []int)
	reapedAt map[int]int
}

func inertJobs(t *testing.T, bound int) (*fakeJobsOS, *leftJobs) {
	t.Helper()
	f := &fakeJobsOS{next: 1 << 30, reaped: map[int]int{}, sendErr: map[int]error{}, groups: map[int]groupRead{}, reapedAt: map[int]int{}, hidden: map[int]bool{}}
	acts := &jobsActs{start: f.start, send: f.send, read: f.read, reap: f.reap, sleep: func(time.Duration) {
		time.Sleep(time.Millisecond)
		for f.sweepHeld() {
			time.Sleep(time.Millisecond)
		}
	}}
	l := &leftJobs{bound: bound, sweep: time.Millisecond, acts: acts}
	t.Cleanup(func() {
		f.calm()
		drain(t, l)
	})
	return f, l
}

func (f *fakeJobsOS) calm() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sendErr, f.failAll, f.onSend, f.onRead, f.hidden, f.holdAll = map[int]error{}, nil, nil, nil, map[int]bool{}, false
	for n := range f.groups {
		f.groups[n] = groupRead{known: true, live: map[int]uint64{}, keeperSeen: true}
	}
}

func drain(t *testing.T, l *leftJobs) {
	t.Helper()
	_, _ = l.end(0)
	said := false
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		l.mu.Lock()
		done := !l.sweeping
		l.mu.Unlock()
		if done {
			return
		}
		if !said && time.Now().After(deadline) {
			t.Errorf("the sweeper did not stop within five seconds; still waiting for it")
			said = true
		}
	}
}

func (f *fakeJobsOS) sweepHeld() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.holdAll
}

func (f *fakeJobsOS) start() (*keeper, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.startErr != nil {
		return nil, f.startErr
	}
	f.starts++
	f.next++
	n := f.next
	f.groups[n] = groupRead{known: true, live: map[int]uint64{}, keeperSeen: true, keeperLive: true}
	return &keeper{n: n}, nil
}

func (f *fakeJobsOS) send(n int, sig syscall.Signal) error {
	f.mu.Lock()
	hook := f.onSend
	f.mu.Unlock()
	if hook != nil {
		hook(n, sig)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sends = append(f.sends, fakeSend{n: n, sig: sig, held: f.reaped[n] == 0})
	if f.failAll != nil {
		return f.failAll
	}
	return f.sendErr[n]
}

func (f *fakeJobsOS) read(ns []int) map[int]groupRead {
	f.mu.Lock()
	hook := f.onRead
	f.reads++
	out := make(map[int]groupRead, len(ns))
	for _, n := range ns {
		r := f.groups[n]
		if f.hidden[n] {
			r.keeperSeen, r.keeperLive = false, false
		}
		live := make(map[int]uint64, len(r.live))
		for pid, s := range r.live {
			live[pid] = s
		}
		r.live = live
		out[n] = r
	}
	f.mu.Unlock()
	if hook != nil {
		hook(ns)
	}
	return out
}

func (f *fakeJobsOS) reap(k *keeper) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reaped[k.n]++
	f.reapedAt[k.n] = f.reads
}

func (f *fakeJobsOS) set(n int, known bool, live map[int]uint64, keeperLive bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if live == nil {
		live = map[int]uint64{}
	}
	f.groups[n] = groupRead{known: known, live: live, keeperSeen: true, keeperLive: keeperLive}
}

func (f *fakeJobsOS) fail(n int, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sendErr[n] = err
}

func (f *fakeJobsOS) checkHeld(t *testing.T) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.sends {
		if !s.held {
			t.Errorf("CONTROL held: signal %d went to group %d after its keeper was reaped", s.sig, s.n)
		}
	}
}

func (f *fakeJobsOS) reapCount(n int) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reaped[n]
}

func (f *fakeJobsOS) sendsTo(n int) []syscall.Signal {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []syscall.Signal
	for _, s := range f.sends {
		if s.n == n {
			out = append(out, s.sig)
		}
	}
	return out
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("CONTROL %s: not within five seconds", what)
		}
	}
}

func placesAndJobs(l *leftJobs) (places, jobs, unended int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.places, len(l.jobs), l.unendedLocked()
}

func TestACallsEndDecidesOnOneStrictReading(t *testing.T) {
	f, l := inertJobs(t, 32)
	k, _ := l.start()
	if out := l.keep(k, false); out.retained || out.unsent != nil || out.atBound != 0 {
		t.Fatalf("an empty group retained or refused: %+v", out)
	}
	if got := f.sendsTo(k.n); len(got) != 1 || got[0] != syscall.SIGKILL || f.reapCount(k.n) != 1 {
		t.Fatalf("CONTROL empty-at-end: sends %v, reaps %d; want one KILL and one reap", got, f.reapCount(k.n))
	}
	k2, _ := l.start()
	f.set(k2.n, true, map[int]uint64{7: 1}, true)
	if out := l.keep(k2, false); !out.retained || !out.known {
		t.Fatalf("CONTROL member-at-end: %+v, want retained and known", out)
	}
	k3, _ := l.start()
	f.set(k3.n, false, nil, true)
	if out := l.keep(k3, false); !out.retained || out.known {
		t.Fatalf("CONTROL uncertain-at-end: %+v, want retained and not known", out)
	}
	if p, j, _ := placesAndJobs(l); p != 2 || j != 2 {
		t.Fatalf("places %d, jobs %d; want 2 and 2", p, j)
	}
	if len(f.sendsTo(k2.n))+len(f.sendsTo(k3.n)) != 0 {
		t.Fatal("a retained job's group was signalled at its call's end")
	}
	f.checkHeld(t)
}

func TestAKilledTreeAndACallAfterTheEndingAreSentKillAtTheirEnd(t *testing.T) {
	f, l := inertJobs(t, 32)
	k, _ := l.start()
	f.set(k.n, true, map[int]uint64{7: 1}, true)
	if out := l.keep(k, true); out.retained || f.reapCount(k.n) != 1 {
		t.Fatalf("a killed tree: %+v, reaps %d", out, f.reapCount(k.n))
	}
	if _, err := l.end(0); err != nil {
		t.Fatal(err)
	}
	k2, _ := l.start()
	f.set(k2.n, true, map[int]uint64{8: 1}, true)
	if out := l.keep(k2, false); out.retained || out.atBound != 0 || f.reapCount(k2.n) != 1 {
		t.Fatalf("CONTROL after-ending: %+v, reaps %d; want KILL and the reap, no words", out, f.reapCount(k2.n))
	}
	f.checkHeld(t)
}

func TestRetirementTakesTwoStrictEmptyReadingsAndEndsWithAKill(t *testing.T) {
	f, l := inertJobs(t, 32)
	k, _ := l.start()
	f.set(k.n, true, map[int]uint64{7: 1}, true)
	l.keep(k, false)
	f.set(k.n, true, map[int]uint64{9: 2, 10: 3}, true)
	time.Sleep(20 * time.Millisecond)
	if p, j, _ := placesAndJobs(l); p != 1 || j != 1 || f.reapCount(k.n) != 0 {
		t.Fatalf("CONTROL turnover: places %d, jobs %d, reaps %d; want the job kept", p, j, f.reapCount(k.n))
	}
	var reads int
	f.mu.Lock()
	f.onRead = func([]int) {
		f.mu.Lock()
		reads++
		if reads%2 == 1 {
			f.groups[k.n] = groupRead{known: false, live: map[int]uint64{}, keeperLive: true}
		} else {
			f.groups[k.n] = groupRead{known: true, live: map[int]uint64{}, keeperLive: true}
		}
		f.mu.Unlock()
	}
	f.mu.Unlock()
	time.Sleep(50 * time.Millisecond)
	if f.reapCount(k.n) != 0 {
		t.Fatal("CONTROL uncertain-resets: retired across readings that were not whole")
	}
	f.mu.Lock()
	f.onRead = nil
	f.groups[k.n] = groupRead{known: true, live: map[int]uint64{}, keeperLive: true}
	f.mu.Unlock()
	eventually(t, "retired", func() bool { return f.reapCount(k.n) == 1 })
	if got := f.sendsTo(k.n); len(got) != 1 || got[0] != syscall.SIGKILL {
		t.Fatalf("CONTROL retirement-kill: sends %v, want one KILL", got)
	}
	eventually(t, "place returned", func() bool { p, j, _ := placesAndJobs(l); return p == 0 && j == 0 })
	f.checkHeld(t)
}

func TestTheBoundOfPlacesHoldsWithMembershipUnreadable(t *testing.T) {
	f, l := inertJobs(t, 32)
	var ks []*keeper
	for i := 0; i < 31; i++ {
		k, _ := l.start()
		f.set(k.n, false, nil, true)
		l.keep(k, false)
		ks = append(ks, k)
	}
	a, _ := l.start()
	b, _ := l.start()
	f.set(a.n, false, nil, true)
	f.set(b.n, false, nil, true)
	var wg sync.WaitGroup
	outs := make([]keepOutcome, 2)
	for i, k := range []*keeper{a, b} {
		wg.Add(1)
		go func() { defer wg.Done(); outs[i] = l.keep(k, false) }()
	}
	wg.Wait()
	retained, bounded := 0, 0
	for i, o := range outs {
		switch {
		case o.retained:
			retained++
		case o.atBound == 32:
			bounded++
			if o.known || !strings.Contains(shellLeftJobAtBound(o.atBound, o.known), "could not be read") {
				t.Errorf("CONTROL words-at-bound: an unreadable group at the bound is said as %q", shellLeftJobAtBound(o.atBound, o.known))
			}
			k := []*keeper{a, b}[i]
			if f.reapCount(k.n) != 1 || len(f.sendsTo(k.n)) != 1 {
				t.Errorf("the job at the bound: reaps %d, sends %v", f.reapCount(k.n), f.sendsTo(k.n))
			}
		}
	}
	if retained != 1 || bounded != 1 {
		t.Fatalf("CONTROL capacity: %d retained and %d at the bound, want 1 and 1 (%+v)", retained, bounded, outs)
	}
	time.Sleep(20 * time.Millisecond)
	if p, j, _ := placesAndJobs(l); p != 32 || j != 32 {
		t.Fatalf("places %d, jobs %d across unreadable sweeps; want 32 and 32", p, j)
	}
	f.set(ks[0].n, true, nil, true)
	eventually(t, "one retirement", func() bool { p, _, _ := placesAndJobs(l); return p == 31 })
	time.Sleep(20 * time.Millisecond)
	if p, _, _ := placesAndJobs(l); p != 31 || f.reapCount(ks[0].n) != 1 {
		t.Fatalf("CONTROL capacity-returns: places %d, reaps %d; want 31 and 1", p, f.reapCount(ks[0].n))
	}
	f.checkHeld(t)
}

func TestARejectedKillLeavesTheGroupUnendedAndHeld(t *testing.T) {
	f, l := inertJobs(t, 32)
	k, _ := l.start()
	f.set(k.n, true, map[int]uint64{7: 1}, true)
	f.fail(k.n, syscall.EPERM)
	if _, err := l.end(0); err != nil {
		t.Fatal(err)
	}
	out := l.keep(k, false)
	if out.unsent == nil || f.reapCount(k.n) != 0 {
		t.Fatalf("CONTROL rejected-kill: %+v, reaps %d; want unsent and no reap", out, f.reapCount(k.n))
	}
	if _, _, u := placesAndJobs(l); u != 1 {
		t.Fatalf("unended %d, want 1", u)
	}
	if words := shellLeftJobUnsent(out.unsent); strings.Contains(words, "ended") || !strings.Contains(words, "could not be sent KILL") {
		t.Fatalf("CONTROL words: %q", words)
	}
	time.Sleep(20 * time.Millisecond)
	if f.reapCount(k.n) != 0 || len(f.sendsTo(k.n)) < 2 {
		t.Fatalf("CONTROL retry-held: reaps %d, sends %v; want retries and no reap", f.reapCount(k.n), f.sendsTo(k.n))
	}
	f.fail(k.n, nil)
	eventually(t, "retry succeeds", func() bool { return f.reapCount(k.n) == 1 })
	n := len(f.sendsTo(k.n))
	time.Sleep(20 * time.Millisecond)
	if len(f.sendsTo(k.n)) != n {
		t.Fatal("CONTROL no-send-after-reap: a send followed the reap")
	}
	f.checkHeld(t)
}

func TestTheUnendedThresholdRefusesNewStartsAndAdmittedCallsMayAdd(t *testing.T) {
	f, l := inertJobs(t, 32)
	f.mu.Lock()
	f.onSend = nil
	f.mu.Unlock()
	failAll := func(k *keeper) { f.fail(k.n, syscall.EPERM); f.set(k.n, true, nil, true) }
	var held []*keeper
	for i := 0; i < 31; i++ {
		k, _ := l.start()
		failAll(k)
		l.keep(k, false)
		held = append(held, k)
	}
	var two []*keeper
	for i := 0; i < 2; i++ {
		if err := l.admit(); err != nil {
			t.Fatalf("CONTROL threshold: start %d refused below the threshold: %v", i, err)
		}
		k, _ := l.start()
		failAll(k)
		two = append(two, k)
	}
	for _, k := range two {
		l.keep(k, false)
	}
	if _, _, u := placesAndJobs(l); u != 33 {
		t.Fatalf("unended %d, want 33", u)
	}
	starts := f.starts
	if err := l.admit(); err == nil {
		t.Fatal("CONTROL threshold: a new start was admitted at 33 unended")
	}
	if f.starts != starts {
		t.Fatal("a keeper was started by a refused call")
	}
	for _, k := range append(held, two...) {
		if f.reapCount(k.n) != 0 {
			t.Fatalf("a keeper whose group was never sent KILL was reaped: %d", k.n)
		}
	}
	f.fail(two[0].n, nil)
	f.fail(two[1].n, nil)
	eventually(t, "two retries", func() bool { _, _, u := placesAndJobs(l); return u == 31 })
	if err := l.admit(); err != nil {
		t.Fatalf("CONTROL threshold: below it again, a start is refused: %v", err)
	}
	f.checkHeld(t)
}

func TestRetainedJobsThatFailKeepTheirPlaces(t *testing.T) {
	f, l := inertJobs(t, 32)
	for i := 0; i < 31; i++ {
		k, _ := l.start()
		f.fail(k.n, syscall.EPERM)
		f.set(k.n, true, nil, true)
		l.keep(k, false)
	}
	var two []*keeper
	for i := 0; i < 2; i++ {
		k, _ := l.start()
		f.set(k.n, true, map[int]uint64{7: 1}, true)
		l.keep(k, false)
		f.fail(k.n, syscall.EPERM)
		f.set(k.n, true, nil, true)
		two = append(two, k)
	}
	eventually(t, "both retirements fail", func() bool { _, _, u := placesAndJobs(l); return u == 33 })
	if p, j, _ := placesAndJobs(l); p != 2 || j != 33 {
		t.Fatalf("CONTROL places-kept: places %d, jobs %d; want 2 and 33", p, j)
	}
	for _, k := range two {
		if f.reapCount(k.n) != 0 {
			t.Fatalf("a keeper whose group could not be sent KILL was reaped: %d", k.n)
		}
	}
	f.checkHeld(t)
}

func TestARefusedSendClearsOnlyWhereNothingOfOursLives(t *testing.T) {
	for _, c := range []struct {
		name    string
		known   bool
		live    map[int]uint64
		keeper  bool
		reaped  bool
		unended int
	}{
		{"the exited keeper alone", true, nil, false, true, 0},
		{"the exited keeper with other exited members", true, map[int]uint64{}, false, true, 0},
		{"a live member that could not be signalled", true, map[int]uint64{7: 1}, false, false, 1},
		{"a live keeper", true, nil, true, false, 1},
		{"a reading that is not whole", false, nil, false, false, 1},
		{"a whole answer without the keeper's record", true, nil, false, false, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, l := inertJobs(t, 32)
			k, _ := l.start()
			f.set(k.n, true, map[int]uint64{9: 1}, true)
			l.keep(k, false)
			f.fail(k.n, syscall.EPERM)
			f.set(k.n, c.known, c.live, c.keeper)
			if strings.HasPrefix(c.name, "a whole answer without") {
				f.mu.Lock()
				f.hidden[k.n] = true
				f.mu.Unlock()
			}
			_, _ = l.end(0)
			if got := f.reapCount(k.n) == 1; got != c.reaped {
				t.Fatalf("CONTROL refused-send: reaped %v, want %v", got, c.reaped)
			}
			if _, _, u := placesAndJobs(l); u != c.unended {
				t.Fatalf("CONTROL refused-send: unended %d, want %d", u, c.unended)
			}
			f.checkHeld(t)
		})
	}
}

func TestTheEndingChargesOneGraceAndReadsBeforeItReaps(t *testing.T) {
	f, l := inertJobs(t, 32)
	var stubborn []*keeper
	for i := 0; i < 2; i++ {
		k, _ := l.start()
		f.set(k.n, true, map[int]uint64{7 + i: 1}, true)
		l.keep(k, false)
		stubborn = append(stubborn, k)
	}
	r, _ := l.start()
	f.set(r.n, true, map[int]uint64{20: 1}, true)
	l.keep(r, false)

	paused, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	var empties int
	f.mu.Lock()
	f.onRead = func(ns []int) {
		for _, n := range ns {
			if n == r.n {
				f.mu.Lock()
				empties++
				second := empties == 2
				f.mu.Unlock()
				if second {
					once.Do(func() { close(paused); <-release })
				}
			}
		}
	}
	f.groups[r.n] = groupRead{known: true, live: map[int]uint64{}, keeperLive: true}
	f.mu.Unlock()
	<-paused
	const wait = 200 * time.Millisecond
	type ended struct {
		rep LeftJobsReport
		err error
		at  time.Duration
	}
	done := make(chan ended, 1)
	began := time.Now()
	go func() { rep, err := l.end(wait); done <- ended{rep, err, time.Since(began)} }()
	select {
	case e := <-done:
		t.Fatalf("CONTROL no-early-success: the ending returned %+v while a retirement was paused", e)
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	e := <-done
	if e.at > wait+time.Second {
		t.Fatalf("CONTROL one-grace: the ending took %s for a grace of %s", e.at, wait)
	}
	if e.err != nil || e.rep.ShowMember != 2 || e.rep.Unended != 0 {
		t.Fatalf("the report: %+v, %v; want two groups still showing a member and none held", e.rep, e.err)
	}
	for _, k := range stubborn {
		got := f.sendsTo(k.n)
		if len(got) != 2 || got[0] != syscall.SIGTERM || got[1] != syscall.SIGKILL || f.reapCount(k.n) != 1 {
			t.Fatalf("CONTROL term-then-kill: group %d sends %v, reaps %d", k.n, got, f.reapCount(k.n))
		}
		f.mu.Lock()
		at := f.reapedAt[k.n]
		total := f.reads
		f.mu.Unlock()
		if at != total {
			t.Fatalf("CONTROL read-before-reap: group %d was reaped before the last reading (%d of %d)", k.n, at, total)
		}
	}
	if got := f.sendsTo(r.n); f.reapCount(r.n) != 1 || len(got) != 1 || got[0] != syscall.SIGKILL {
		t.Fatalf("CONTROL paused-retirement: sends %v, reaps %d; want its one KILL and its reap, by the sweeper", got, f.reapCount(r.n))
	}
	if p, j, _ := placesAndJobs(l); p != 0 || j != 0 {
		t.Fatalf("places %d, jobs %d after the ending", p, j)
	}
	f.checkHeld(t)
}

func TestSafeSendsToTheBoundGroupsWhateverTheReading(t *testing.T) {
	f, l := inertJobs(t, 32)
	var ks []*keeper
	for i := 0; i < 3; i++ {
		k, _ := l.start()
		f.set(k.n, false, nil, true)
		l.keep(k, false)
		ks = append(ks, k)
	}
	rep, err := l.end(30 * time.Millisecond)
	if err != nil || rep.NotKnown != 3 || rep.Unended != 0 {
		t.Fatalf("CONTROL safe-uncertain: %+v, %v", rep, err)
	}
	for _, k := range ks {
		if got := f.sendsTo(k.n); len(got) != 2 || f.reapCount(k.n) != 1 {
			t.Fatalf("group %d: sends %v, reaps %d; want TERM, KILL and one reap", k.n, got, f.reapCount(k.n))
		}
	}
	f.checkHeld(t)
}

func TestNoResultSaysAJobEnded(t *testing.T) {
	f, l := inertJobs(t, 1)
	k0, _ := l.start()
	f.set(k0.n, true, map[int]uint64{5: 1}, true)
	l.keep(k0, false)
	k, _ := l.start()
	f.set(k.n, true, map[int]uint64{7: 1}, true)
	out := l.keep(k, false)
	if out.atBound != 1 {
		t.Fatalf("fixture: %+v, want sent KILL at the bound", out)
	}
	if words := shellLeftJobAtBound(out.atBound, out.known); strings.Contains(words, "ended") || !strings.Contains(words, "sent KILL") {
		t.Fatalf("CONTROL words: %q", words)
	}
	rep, err := l.end(0)
	if err != nil || rep.ShowMember != 1 {
		t.Fatalf("CONTROL report: %+v, %v; want one group still showing a member", rep, err)
	}
	for _, w := range []string{shellLeftJob, shellLeftJobNotKnown, shellUnendedHeld(2)} {
		if strings.Contains(w, "ended") {
			t.Fatalf("CONTROL words: %q", w)
		}
	}
	f.checkHeld(t)
}

func TestAKeeperOrShellThatCannotStart(t *testing.T) {
	f, l := inertJobs(t, 32)
	st := &ShellTool{timeout: 5 * time.Second, sandbox: t.TempDir()}
	st.left.bound, st.left.sweep, st.left.acts = l.bound, l.sweep, l.acts
	t.Cleanup(func() { f.calm(); drain(t, &st.left) })
	f.mu.Lock()
	f.startErr = errors.New("no keeper here")
	f.mu.Unlock()
	res, err := st.Execute(t.Context(), map[string]any{"command": "true"})
	if err != nil || !res.Refused || res.ReasonCode != ReasonShellKeeperUnavailable || f.starts != 0 {
		t.Fatalf("CONTROL keeper-start: %+v, %v", res, err)
	}
	f.mu.Lock()
	f.startErr = nil
	f.mu.Unlock()
	res, err = st.Execute(t.Context(), map[string]any{"command": "true"})
	if err != nil || res.Error == "" || f.starts != 1 {
		t.Fatalf("fixture: the shell started in a group that does not exist: %+v, %v", res, err)
	}
	if f.reapCount(f.next) != 1 || len(f.sendsTo(f.next)) != 1 {
		t.Fatalf("CONTROL shell-start: reaps %d, sends %v; want one KILL and one reap", f.reapCount(f.next), f.sendsTo(f.next))
	}
	f.checkHeld(t)
}

func TestAShutdownWhoseEveryKillIsRefusedCountsNoGroupAsSent(t *testing.T) {
	f, l := inertJobs(t, 32)
	for i := 0; i < 2; i++ {
		k, _ := l.start()
		f.set(k.n, true, map[int]uint64{7 + i: 1}, true)
		l.keep(k, false)
	}
	f.mu.Lock()
	f.failAll = syscall.EPERM
	f.mu.Unlock()
	rep, err := l.end(0)
	if err == nil || rep.ReadEmpty+rep.ShowMember+rep.NotKnown != 0 || rep.Unended != 2 {
		t.Fatalf("CONTROL all-refused: %+v, %v; want no group counted as sent and two held", rep, err)
	}
	f.checkHeld(t)
}

func TestAShellThatCannotStartAndAGroupThatCannotBeSentKill(t *testing.T) {
	f, l := inertJobs(t, 32)
	st := &ShellTool{timeout: 5 * time.Second, sandbox: t.TempDir()}
	st.left.bound, st.left.sweep, st.left.acts = l.bound, l.sweep, l.acts
	t.Cleanup(func() { f.calm(); drain(t, &st.left) })
	f.mu.Lock()
	f.failAll = syscall.EPERM
	f.mu.Unlock()
	res, err := st.Execute(t.Context(), map[string]any{"command": "true"})
	if err != nil || res.Error == "" || !strings.Contains(res.Error, "could not be sent KILL") {
		t.Fatalf("CONTROL start-and-cleanup: %+v, %v; want the start error and the refused KILL", res, err)
	}
	if u := st.left.unendedCount(); u != 1 || f.reapCount(f.next) != 0 {
		t.Fatalf("CONTROL start-and-cleanup: unended %d, reaps %d; want one held keeper", u, f.reapCount(f.next))
	}
	f.checkHeld(t)
}

func TestAShutdownCountsARefusedButEmptyGroupApart(t *testing.T) {
	f, l := inertJobs(t, 32)
	k, _ := l.start()
	f.set(k.n, true, map[int]uint64{7: 1}, true)
	l.keep(k, false)
	f.fail(k.n, syscall.EPERM)
	f.mu.Lock()
	f.onSend = func(n int, sig syscall.Signal) {
		if n == k.n && sig == syscall.SIGKILL {
			f.set(n, true, nil, false)
		}
	}
	f.mu.Unlock()
	rep, err := l.end(0)
	if err != nil || rep.RefusedEmpty != 1 || rep.ReadEmpty+rep.ShowMember+rep.NotKnown != 0 || f.reapCount(k.n) != 1 {
		t.Fatalf("CONTROL refused-empty: %+v, %v, reaps %d; want it counted apart and reaped once", rep, err, f.reapCount(k.n))
	}
	f.checkHeld(t)
}

func TestTheEndingDecidesOnOneReadingAfterItsKills(t *testing.T) {
	f, l := inertJobs(t, 32)
	k, _ := l.start()
	f.set(k.n, true, map[int]uint64{7: 1}, true)
	l.keep(k, false)
	f.fail(k.n, syscall.EPERM)
	killed := false
	f.mu.Lock()
	f.onSend = func(n int, sig syscall.Signal) {
		if n == k.n && sig == syscall.SIGKILL {
			f.mu.Lock()
			killed = true
			f.mu.Unlock()
		}
	}
	f.onRead = func([]int) {
		f.mu.Lock()
		after := killed
		f.mu.Unlock()
		if after {
			f.set(k.n, true, nil, false)
		}
	}
	f.holdAll = true
	f.mu.Unlock()
	rep, err := l.end(0)
	if err == nil || rep.Unended != 1 || rep.RefusedEmpty != 0 || rep.ShowMember+rep.ReadEmpty+rep.NotKnown != 0 {
		t.Fatalf("CONTROL one-reading: %+v, %v; want held on the reading after the KILLs", rep, err)
	}
	f.checkHeld(t)
}

func TestAGroupNotFoundIsNotCountedAsSent(t *testing.T) {
	f, l := inertJobs(t, 32)
	gone, _ := l.start()
	f.set(gone.n, true, map[int]uint64{7: 1}, true)
	l.keep(gone, false)
	taken, _ := l.start()
	f.set(taken.n, true, map[int]uint64{8: 1}, true)
	l.keep(taken, false)
	f.fail(gone.n, syscall.ESRCH)
	f.mu.Lock()
	f.holdAll = true
	f.mu.Unlock()
	rep, _ := l.end(0)
	if rep.ReadEmpty+rep.ShowMember+rep.NotKnown != 1 {
		t.Fatalf("CONTROL esrch: %+v; want exactly the one taken send counted as sent", rep)
	}
	f.checkHeld(t)
}
