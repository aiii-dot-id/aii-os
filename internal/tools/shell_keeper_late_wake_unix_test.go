//go:build !windows

package tools

import (
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestAnEndingsWakePastItsDeadlineMakesNoReadingBeforeItsKill(t *testing.T) {
	for _, c := range []struct {
		name          string
		wait, late    time.Duration
		settle        bool
		before, after int
	}{
		{"late, nothing settled", 10 * time.Millisecond, 50 * time.Millisecond, false, 0, 1},
		{"on time, settled", time.Second, 0, true, 1, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, _ := inertJobs(t, 32)
			stop := make(chan struct{})
			acts := &jobsActs{start: f.start, send: f.send, read: f.read, reap: f.reap, sleep: func(d time.Duration) {
				if d >= time.Hour {
					<-stop
					return
				}
				time.Sleep(d + c.late)
			}}
			l := &leftJobs{bound: 32, sweep: time.Hour, acts: acts}
			t.Cleanup(func() {
				close(stop)
				f.calm()
				drain(t, l)
			})
			var ks []int
			for i := 0; i < 2; i++ {
				k, err := l.start()
				if err != nil {
					t.Fatal(err)
				}
				f.set(k.n, true, map[int]uint64{100 + i: 1}, true)
				if out := l.keep(k, false); !out.retained {
					t.Fatalf("fixture: group %d not retained: %+v", k.n, out)
				}
				ks = append(ks, k.n)
			}

			var mu sync.Mutex
			type event struct {
				kill bool
				n    int
			}
			var events []event
			f.mu.Lock()
			f.onRead = func([]int) {
				mu.Lock()
				defer mu.Unlock()
				events = append(events, event{})
			}
			f.onSend = func(n int, sig syscall.Signal) {
				mu.Lock()
				if sig == syscall.SIGKILL {
					events = append(events, event{kill: true, n: n})
				}
				mu.Unlock()
				if sig == syscall.SIGTERM && c.settle {
					f.set(n, true, nil, true)
				}
			}
			f.mu.Unlock()

			if _, err := l.end(c.wait); err != nil {
				t.Fatalf("the ending: %v", err)
			}
			mu.Lock()
			defer mu.Unlock()

			before, between, after := 0, 0, 0
			var killed []int
			for _, e := range events {
				switch {
				case e.kill:
					killed = append(killed, e.n)
				case len(killed) == 0:
					before++
				case len(killed) < len(ks):
					between++
				default:
					after++
				}
			}
			if len(killed) != len(ks) || !(killed[0] == ks[0] && killed[1] == ks[1] || killed[0] == ks[1] && killed[1] == ks[0]) {
				t.Fatalf("the groups sent KILL %v, want each of %v once; events %+v", killed, ks, events)
			}
			if before != c.before || between != 0 || after != c.after {
				t.Fatalf("readings before the first KILL %d, want %d; between the KILLs %d, want 0; after the last %d, want %d; events %+v",
					before, c.before, between, after, c.after, events)
			}
			f.checkHeld(t)
		})
	}
}
