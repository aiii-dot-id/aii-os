//go:build !windows

package tools

import (
	"errors"
	"fmt"
	"sync"
	"syscall"
	"time"
)

type leftJobs struct {
	mu   sync.Mutex
	done *sync.Cond
	jobs []*leftJob

	places int

	ended    bool
	sweeping bool

	lastErr error

	bound int
	sweep time.Duration

	acts *jobsActs
}

const (
	leftJobsBound = 32
	leftJobsSweep = 5 * time.Second
)

type jobState int

const (
	jobRetained jobState = iota

	jobRetiring

	jobUnended
)

type leftJob struct {
	k     *keeper
	state jobState

	placed bool

	known bool

	empties int

	busy bool
	err  error
}

type groupRead struct {
	known      bool
	live       map[int]uint64
	keeperSeen bool
	keeperLive bool
}

type jobsActs struct {
	start func() (*keeper, error)
	send  func(n int, sig syscall.Signal) error
	read  func(ns []int) map[int]groupRead
	reap  func(k *keeper)
	sleep func(time.Duration)
}

var osActs = jobsActs{startKeeperOS, sendGroupOS, readGroupsStrict, reapKeeperOS, time.Sleep}

func (l *leftJobs) os() *jobsActs {
	if l.acts != nil {
		return l.acts
	}
	return &osActs
}

var errNotAJob = errors.New("not a process group the shell made")

const leftJobPoll = 50 * time.Millisecond

func (l *leftJobs) limit() int {
	if l.bound > 0 {
		return l.bound
	}
	return leftJobsBound
}

func (l *leftJobs) interval() time.Duration {
	if l.sweep > 0 {
		return l.sweep
	}
	return leftJobsSweep
}

func (l *leftJobs) cond() *sync.Cond {
	if l.done == nil {
		l.done = sync.NewCond(&l.mu)
	}
	return l.done
}

func (l *leftJobs) unendedLocked() int {
	n := 0
	for _, j := range l.jobs {
		if j.state == jobUnended {
			n++
		}
	}
	return n
}

func (l *leftJobs) unendedCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.unendedLocked()
}

func (l *leftJobs) admit() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if n := l.unendedLocked(); n >= l.limit() {
		return fmt.Errorf("%d job group(s) the host could not end are held, the threshold is %d; the last error: %v", n, l.limit(), l.lastErr)
	}
	return nil
}

func (l *leftJobs) start() (*keeper, error) { return l.os().start() }

func (l *leftJobs) send(k *keeper, sig syscall.Signal) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if k.authorized || k.reaped {
		return errKeeperReleased
	}
	return l.os().send(k.n, sig)
}

func (l *leftJobs) reap(k *keeper) {
	l.mu.Lock()
	k.authorized = true
	l.mu.Unlock()
	l.os().reap(k)
	l.mu.Lock()
	k.reaped = true
	l.mu.Unlock()
}

func (l *leftJobs) refusalClears(k *keeper) bool { return clears(l.os().read([]int{k.n})[k.n]) }

func clears(r groupRead) bool {
	return r.known && r.keeperSeen && !r.keeperLive && len(r.live) == 0
}

func (l *leftJobs) finalKill(k *keeper) error {
	if err := l.send(k, syscall.SIGKILL); err != nil && !l.refusalClears(k) {
		return err
	}
	l.reap(k)
	return nil
}

func (l *leftJobs) cancel(k *keeper) error { return l.send(k, syscall.SIGKILL) }

func (l *leftJobs) abandon(k *keeper) error {
	if k == nil {
		return nil
	}
	err := l.finalKill(k)
	if err != nil {
		l.unend(k, err)
	}
	return err
}

func (l *leftJobs) unend(k *keeper, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.jobs = append(l.jobs, &leftJob{k: k, state: jobUnended, err: err})
	l.lastErr = err
	l.startSweep()
}

func (l *leftJobs) keep(k *keeper, killed bool) keepOutcome {
	if k == nil {
		return keepOutcome{}
	}
	var r groupRead
	if !killed {
		r = l.os().read([]int{k.n})[k.n]
	}
	if killed || (r.known && len(r.live) == 0) {
		if err := l.finalKill(k); err != nil {
			l.unend(k, err)
			return keepOutcome{unsent: err}
		}
		return keepOutcome{}
	}
	l.mu.Lock()
	if !l.ended && l.places < l.limit() {
		l.places++
		l.jobs = append(l.jobs, &leftJob{k: k, state: jobRetained, placed: true, known: r.known})
		l.startSweep()
		l.mu.Unlock()
		return keepOutcome{retained: true, known: r.known}
	}
	ended := l.ended
	l.mu.Unlock()
	out := keepOutcome{known: r.known}
	if !ended {
		out.atBound = l.limit()
	}
	if err := l.finalKill(k); err != nil {
		l.unend(k, err)
		out.unsent = err
	}
	return out
}

func (l *leftJobs) startSweep() {
	if l.sweeping || len(l.jobs) == 0 {
		return
	}
	l.sweeping = true
	go l.sweepLoop()
}

func (l *leftJobs) sweepLoop() {
	for {
		l.os().sleep(l.interval())
		l.mu.Lock()
		if len(l.jobs) == 0 {
			l.sweeping = false
			l.mu.Unlock()
			return
		}
		var mine []*leftJob
		var ns []int
		for _, j := range l.jobs {
			if !j.busy && (j.state == jobRetained || j.state == jobUnended) {
				j.busy = true
				mine = append(mine, j)
				ns = append(ns, j.k.n)
			}
		}
		l.mu.Unlock()
		read := map[int]groupRead{}
		if len(ns) > 0 {
			read = l.os().read(ns)
		}
		for _, j := range mine {
			l.sweepOne(j, read[j.k.n])
		}
	}
}

func (l *leftJobs) sweepOne(j *leftJob, r groupRead) {
	if j.state == jobRetained {
		l.mu.Lock()
		switch {
		case !r.known:
			j.empties, j.known = 0, false
		case len(r.live) > 0:
			j.empties, j.known = 0, true
		default:
			j.empties, j.known = j.empties+1, true
		}
		if j.empties < 2 {
			l.settled(j)
			l.mu.Unlock()
			return
		}
		j.state = jobRetiring
		l.mu.Unlock()
	}
	l.settleOwned(j)
}

func (l *leftJobs) settleOwned(j *leftJob) {
	err := l.finalKill(j.k)
	l.mu.Lock()
	defer l.mu.Unlock()
	if err == nil {
		l.remove(j)
	} else {
		j.state, j.err, l.lastErr = jobUnended, err, err
	}
	l.settled(j)
}

func (l *leftJobs) settled(j *leftJob) {
	j.busy = false
	l.cond().Broadcast()
}

func (l *leftJobs) remove(j *leftJob) {
	for i, x := range l.jobs {
		if x == j {
			l.jobs = append(l.jobs[:i], l.jobs[i+1:]...)
			break
		}
	}
	if j.placed {
		l.places--
	}
}

func (l *leftJobs) end(wait time.Duration) (LeftJobsReport, error) {
	return l.endJobs(wait, true)
}

func (l *leftJobs) endAtRefusal(wait time.Duration) (LeftJobsReport, error) {
	return l.endJobs(wait, false)
}

func (l *leftJobs) endJobs(wait time.Duration, final bool) (LeftJobsReport, error) {
	l.mu.Lock()
	if final {
		l.ended = true
	}
	for l.anyBusy() {
		l.cond().Wait()
	}
	taken := append([]*leftJob(nil), l.jobs...)
	for _, j := range taken {
		j.busy = true
	}
	l.mu.Unlock()
	if len(taken) == 0 {
		return LeftJobsReport{}, nil
	}
	ns := make([]int, len(taken))
	for i, j := range taken {
		ns[i] = j.k.n
		_ = l.send(j.k, syscall.SIGTERM)
	}
	for deadline := time.Now().Add(wait); time.Now().Before(deadline); {
		l.os().sleep(min(leftJobPoll, time.Until(deadline)))

		if !time.Now().Before(deadline) {
			break
		}
		if noneLive(l.os().read(ns), ns) {
			break
		}
	}
	sent := make([]error, len(taken))
	for i, j := range taken {
		sent[i] = l.send(j.k, syscall.SIGKILL)
	}

	var rep LeftJobsReport
	read := l.os().read(ns)
	var errs []error
	for i, j := range taken {
		r := read[j.k.n]
		switch {
		case sent[i] != nil && clears(r):
			rep.RefusedEmpty++
		case sent[i] != nil:
		case !r.known:
			rep.NotKnown++
		case len(r.live) > 0:
			rep.ShowMember++
		default:
			rep.ReadEmpty++
		}
	}
	for i, j := range taken {
		if sent[i] != nil && !clears(read[j.k.n]) {
			l.mu.Lock()
			j.state, j.err, l.lastErr = jobUnended, sent[i], sent[i]
			l.settled(j)
			l.mu.Unlock()
			errs = append(errs, fmt.Errorf("process group %d: %w", j.k.n, sent[i]))
			continue
		}
		l.reap(j.k)
		l.mu.Lock()
		l.remove(j)
		l.settled(j)
		l.mu.Unlock()
	}
	l.mu.Lock()
	rep.Unended = l.unendedLocked()
	l.startSweep()
	l.mu.Unlock()
	if rep.Unended > 0 {
		errs = append(errs, fmt.Errorf("%d job group(s) could not be sent KILL and are held", rep.Unended))
	}
	return rep, errors.Join(errs...)
}

func (l *leftJobs) anyBusy() bool {
	for _, j := range l.jobs {
		if j.busy {
			return true
		}
	}
	return false
}

func noneLive(read map[int]groupRead, ns []int) bool {
	for _, n := range ns {
		if r := read[n]; !r.known || len(r.live) > 0 {
			return false
		}
	}
	return true
}
