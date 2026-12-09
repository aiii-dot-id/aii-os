package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/ledger"
)

const teardownBound = 2 * time.Minute

func stopApp(t testing.TB, a *App) {
	t.Helper()
	stopAppWithin(t, a, teardownBound)
}

func stopAppWithin(t testing.TB, a *App, bound time.Duration) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), bound)
	defer cancel()
	began := time.Now()
	if err := a.Shutdown(ctx); err != nil {

		var pending *ShutdownPending
		if errors.As(err, &pending) {
			t.Errorf("teardown: %v\n%s", err, teardownStacks(maxTeardownCaptureBytes, teardownCaptureBudget, allStacks, time.Now))
		} else {
			t.Errorf("teardown: %v", err)
		}
	}

	if took := time.Since(began); took > 10*time.Second {
		t.Logf("the teardown took %v", took)
	}
}

const (
	maxTeardownCaptureBytes = 1 << 20
	teardownCaptureBudget   = 5 * time.Second
)

func allStacks(buf []byte) int { return runtime.Stack(buf, true) }

func teardownStacks(limit int, budget time.Duration, collect func([]byte) int, now func() time.Time) string {
	type capture struct {
		got []byte
		at  time.Time
	}
	late := fmt.Sprintf("NO CAPTURE: the goroutine stacks were not back within %v", budget)
	deadline := now().Add(budget)
	timer := time.NewTimer(budget)
	defer timer.Stop()
	done := make(chan capture, 1)
	go func() {
		buf := make([]byte, limit+1)
		n := collect(buf)
		done <- capture{buf[:n], now()}
	}()
	select {
	case c := <-done:
		got := c.got
		switch {
		case c.at.After(deadline):
			return fmt.Sprintf("NO CAPTURE: the goroutine stacks came back after the deadline of %v", budget)
		case len(got) == 0:
			return "NO CAPTURE: the goroutine stacks came back empty"
		case len(got) > limit:
			return fmt.Sprintf("NO CAPTURE: the goroutine stacks did not fit in %d bytes; the first of them:\n%s", limit, got[:limit])
		}
		return "the goroutine stacks when the bound was met:\n" + string(got)
	case <-timer.C:
		return late
	}
}

type asideStop struct {
	done chan struct{}
	err  error
}

func stopAppAside(a *App) *asideStop {
	s := &asideStop{done: make(chan struct{})}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), teardownBound)
		defer cancel()
		s.err = a.Shutdown(ctx)
		close(s.done)
	}()
	return s
}

func (s *asideStop) check(t testing.TB) {
	t.Helper()
	<-s.done
	if s.err != nil {
		t.Errorf("teardown: %v", s.err)
	}
}

func stopAppBackground(t testing.TB, a *App) {
	t.Helper()
	stopAppBackgroundWithin(t, a, teardownBound, maxTeardownStackBytes)
}

func stopAppBackgroundWithin(t testing.TB, a *App, bound time.Duration, stackLimit int) {
	t.Helper()
	if a == nil {
		return
	}
	a.bgMu.Lock()
	a.stopping = true
	bgCancel := a.bgCancel
	bgStop := a.bgStop
	a.bgMu.Unlock()
	if bgCancel != nil {
		bgCancel()
	}
	if bgStop != nil {
		bgStop(nil)
	}
	a.stopSafeBeacon()
	a.stopRunningTurn()
	began := time.Now()
	done := make(chan struct{})

	go func() {
		a.bgWG.Wait()
		close(done)
	}()
	timer := time.NewTimer(bound)
	defer timer.Stop()
	select {
	case <-done:
		if took := time.Since(began); took > 10*time.Second {
			t.Logf("the background teardown took %v", took)
		}
	case <-timer.C:
		t.Errorf("teardown: background work did not end within %v\n%s", bound, captureTestGoroutineStacks(stackLimit))
	}
}

const maxTeardownStackBytes = 64 * 1024

func captureTestGoroutineStacks(limit int) string {
	if limit <= 0 {
		limit = maxTeardownStackBytes
	}
	buf := make([]byte, limit+1)
	n := runtime.Stack(buf, true)
	if n > limit {
		return string(buf[:limit]) + fmt.Sprintf("\n... (goroutine stacks truncated at %d bytes)", limit)
	}
	return string(buf[:n])
}

func TestStopAppReportsATeardownThatFailed(t *testing.T) {
	dir := t.TempDir()
	lg, err := ledger.New(filepath.Join(dir, "ledger.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if err := lg.Close(); err != nil {
		t.Fatal(err)
	}
	a := New(&Config{SourcePath: filepath.Join(dir, "config.json")})
	a.ledger = lg
	rec := &teardownRecorder{TB: t}
	stopApp(rec, a)
	if len(rec.errs) != 1 || !strings.Contains(rec.errs[0], "teardown:") {
		t.Fatalf("a failed teardown passed: %q", rec.errs)
	}
}

func TestStopAppBackgroundStopsCancelsAndJoins(t *testing.T) {
	a := New(&Config{})
	sawCancel := make(chan struct{})
	release := make(chan struct{})
	workerDone := make(chan struct{})
	var releaseOnce sync.Once
	releaseWorker := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(func() {
		releaseWorker()
		a.bgWG.Wait()
	})
	if !a.runBackground(func() {
		defer close(workerDone)
		<-a.bgCtx.Done()
		close(sawCancel)

		<-release
	}) {
		t.Fatal("fresh App refused runBackground")
	}

	rec := &teardownRecorder{TB: t}
	joined := make(chan struct{})
	t.Cleanup(func() {
		a.bgCancel()
		releaseWorker()
		<-joined
		a.bgWG.Wait()
	})
	go func() {
		stopAppBackgroundWithin(rec, a, teardownBound, maxTeardownStackBytes)
		close(joined)
	}()

	select {
	case <-sawCancel:
	case <-time.After(5 * time.Second):
		t.Fatal("stopAppBackground did not cancel a.bgCtx")
	}
	if a.runBackground(func() {}) {
		t.Fatal("stopAppBackground did not close runBackground admission")
	}
	select {
	case <-joined:
		t.Fatal("stopAppBackground returned before its background worker exited")
	case <-time.After(50 * time.Millisecond):
	}

	releaseWorker()
	select {
	case <-joined:
	case <-time.After(5 * time.Second):
		t.Fatal("stopAppBackground did not return after worker release")
	}
	select {
	case <-workerDone:
	default:
		t.Fatal("background worker had not finished when stopAppBackground returned")
	}
	if a.bgCtx.Err() != context.Canceled {
		t.Fatalf("a.bgCtx.Err() = %v, want context.Canceled", a.bgCtx.Err())
	}
	if len(rec.errs) != 0 {
		t.Fatalf("unexpected teardown errors: %q", rec.errs)
	}
}

func TestStopAppBackgroundCancelsReplacedAndOriginalLifetime(t *testing.T) {
	a := New(&Config{})
	origCtx := a.bgCtx
	replacedCtx, replacedCancel := context.WithCancel(context.Background())
	a.bgCtx, a.bgCancel = replacedCtx, replacedCancel

	stopAppBackground(t, a)

	if origCtx.Err() != context.Canceled {
		t.Fatalf("original App lifetime not cancelled: %v", origCtx.Err())
	}
	if replacedCtx.Err() != context.Canceled {
		t.Fatalf("replaced fixture lifetime not cancelled: %v", replacedCtx.Err())
	}
}

func TestStopAppBackgroundStopsSafeBeaconAndJoins(t *testing.T) {
	a := New(&Config{SourcePath: filepath.Join(t.TempDir(), "config.json")})
	t.Cleanup(func() {
		a.stopSafeBeacon()
		a.bgWG.Wait()
	})
	a.enterSafe("background stop beacon proof")
	a.mode.mu.RLock()
	beacon := a.mode.beaconStop
	a.mode.mu.RUnlock()
	if beacon == nil {
		t.Fatal("enterSafe did not start SAFE beacon")
	}

	rec := &teardownRecorder{TB: t}
	stopAppBackgroundWithin(rec, a, 5*time.Second, maxTeardownStackBytes)
	if len(rec.errs) != 0 {
		t.Fatalf("stopAppBackground failed on SAFE App: %q", rec.errs)
	}
	select {
	case <-beacon:
	default:
		t.Fatal("SAFE beacon channel stayed open after stopAppBackground returned")
	}
	if a.runBackground(func() {}) {
		t.Fatal("stopAppBackground did not close runBackground admission")
	}
}

//go:noinline
func stuckBackgroundProbe(unblock <-chan struct{}, started chan<- struct{}) {
	close(started)
	<-unblock
}

func TestStopAppBackgroundReportsStuckWorkWithinBound(t *testing.T) {
	runProbe := func(t *testing.T, stackLimit int) string {
		t.Helper()
		a := New(&Config{})
		started := make(chan struct{})
		unblock := make(chan struct{})
		var unblockOnce sync.Once
		releaseUnblock := func() { unblockOnce.Do(func() { close(unblock) }) }
		var safetyFired atomic.Bool
		t.Cleanup(func() {
			releaseUnblock()
			a.bgWG.Wait()
		})

		if !a.runBackground(func() {
			stuckBackgroundProbe(unblock, started)
		}) {
			t.Fatal("fresh App refused runBackground")
		}
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("stuck worker probe never started")
		}

		safety := time.AfterFunc(15*time.Second, func() {
			safetyFired.Store(true)
			releaseUnblock()
		})
		defer safety.Stop()

		rec := &teardownRecorder{TB: t}
		stopAppBackgroundWithin(rec, a, 50*time.Millisecond, stackLimit)
		safety.Stop()

		if safetyFired.Load() {
			t.Fatal("stopAppBackgroundWithin waited until the independent safety release instead of failing at its bound")
		}
		if len(rec.errs) != 1 {
			t.Fatalf("expected 1 bounded teardown diagnostic, got %d: %q", len(rec.errs), rec.errs)
		}
		const wantPrefix = "teardown: background work did not end within 50ms\n"
		if !strings.HasPrefix(rec.errs[0], wantPrefix) {
			t.Fatalf("expected prefix %q, got:\n%s", wantPrefix, rec.errs[0])
		}

		releaseUnblock()
		a.bgWG.Wait()
		return strings.TrimPrefix(rec.errs[0], wantPrefix)
	}

	t.Run("default_64kib_bound", func(t *testing.T) {
		dump := runProbe(t, maxTeardownStackBytes)
		truncMarker := fmt.Sprintf("\n... (goroutine stacks truncated at %d bytes)", maxTeardownStackBytes)
		if strings.HasSuffix(dump, truncMarker) {
			raw := strings.TrimSuffix(dump, truncMarker)
			if len(raw) != maxTeardownStackBytes || !strings.Contains(raw, "goroutine ") {
				t.Fatalf("truncated teardown diagnostic failed bound/content check (len=%d):\n%s", len(raw), dump)
			}
			return
		}
		if !strings.Contains(dump, "goroutine ") || !strings.Contains(dump, "stuckBackgroundProbe") {
			t.Fatalf("complete teardown diagnostic did not include stuck worker stack:\n%s", dump)
		}
	})

	t.Run("deterministic_truncated_dump", func(t *testing.T) {
		const tinyLimit = 64
		dump := runProbe(t, tinyLimit)
		truncMarker := fmt.Sprintf("\n... (goroutine stacks truncated at %d bytes)", tinyLimit)
		if !strings.HasSuffix(dump, truncMarker) {
			t.Fatalf("tiny-limit teardown diagnostic omitted truncation marker %q:\n%s", truncMarker, dump)
		}
		raw := strings.TrimSuffix(dump, truncMarker)
		if len(raw) != tinyLimit {
			t.Fatalf("truncated stack payload len = %d, want %d", len(raw), tinyLimit)
		}
		if !strings.Contains(raw, "goroutine ") {
			t.Fatalf("truncated stack payload omitted real goroutine stack data:\n%q", raw)
		}
	})
}

type teardownRecorder struct {
	testing.TB
	errs []string
}

func (r *teardownRecorder) Helper()                         {}
func (r *teardownRecorder) Logf(format string, args ...any) {}
func (r *teardownRecorder) Errorf(format string, args ...any) {
	r.errs = append(r.errs, fmt.Sprintf(format, args...))
}
