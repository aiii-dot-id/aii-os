package app

import (
	"context"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestATeardownThatDoesNotEndLeavesTheStacksOfWhereItStood(t *testing.T) {
	a := New(&Config{})
	a.bgWG.Add(1)
	rec := &teardownRecorder{TB: t}
	stopAppWithin(rec, a, 2*time.Second)
	a.bgWG.Done()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := a.Shutdown(ctx); err != nil {
		t.Fatalf("the teardown did not complete within 30s once the wait was let go: %v", err)
	}
	if len(rec.errs) != 1 || !strings.HasPrefix(rec.errs[0], "teardown: shutdown still in progress") {
		t.Fatalf("the teardown under its bound must fail once, as still in progress; it said %q", rec.errs)
	}
	msg := rec.errs[0]
	if strings.Contains(msg, "NO CAPTURE") || strings.Contains(msg, "truncated") {
		t.Fatalf("the capture is empty or cut short:\n%s", msg)
	}
	found := false
	for _, block := range regexp.MustCompile(`\n(?:goroutine \d+ \[)`).Split(msg, -1) {
		if strings.Contains(block, "internal/app.(*App).stop(") && strings.Contains(block, "sync.(*WaitGroup).Wait(") {
			found = true
		}
	}
	if !found {
		t.Fatalf("no captured goroutine stands in (*App).stop at its WaitGroup wait, the planted wait:\n%.4000s", msg)
	}
}

func TestALateOrCutShortCaptureSaysNoCapture(t *testing.T) {
	stack := func(buf []byte) int { return copy(buf, "goroutine 1 [running]:") }
	release := make(chan struct{})
	defer close(release)
	began := time.Now()
	got := teardownStacks(64, 200*time.Millisecond, func(buf []byte) int { <-release; return stack(buf) }, time.Now)
	if took := time.Since(began); got != "NO CAPTURE: the goroutine stacks were not back within 200ms" || took > 2*time.Second {
		t.Fatalf("a collector still running gave %q after %v, want NO CAPTURE within its budget", got, took)
	}

	t0 := time.Now()
	var calls atomic.Int32
	pastDeadline := func() time.Time {
		if calls.Add(1) == 1 {
			return t0
		}
		return t0.Add(time.Hour + time.Nanosecond)
	}
	got = teardownStacks(64, time.Hour, stack, pastDeadline)
	if got != "NO CAPTURE: the goroutine stacks came back after the deadline of 1h0m0s" || calls.Load() != 2 {
		t.Fatalf("a collector back after the deadline gave %q (clock read %d times), want NO CAPTURE", got, calls.Load())
	}
	got = teardownStacks(64, 10*time.Second, stack, time.Now)
	if got != "the goroutine stacks when the bound was met:\ngoroutine 1 [running]:" {
		t.Fatalf("a collector back in time gave %q, want the capture", got)
	}
	got = teardownStacks(8, 10*time.Second, func(buf []byte) int { return copy(buf, "goroutine 1 [running]: more than eight bytes") }, time.Now)
	if !strings.HasPrefix(got, "NO CAPTURE: the goroutine stacks did not fit in 8 bytes") {
		t.Fatalf("a collector past the limit gave %q, want NO CAPTURE", got)
	}
	got = teardownStacks(64, 10*time.Second, func([]byte) int { return 0 }, time.Now)
	if got != "NO CAPTURE: the goroutine stacks came back empty" {
		t.Fatalf("an empty collector gave %q, want NO CAPTURE", got)
	}
}
