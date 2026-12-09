package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/memory"
	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
	"github.com/aiii-dot-id/aii-os/internal/pluginhost/pluginhosttest"
	"github.com/aiii-dot-id/aii-os/internal/tools"
)

func TestMeaningSourceProbeTimeoutNamesActualCauseWithoutWorkerDefault(t *testing.T) {
	t.Run("earlier parent deadline than per-kind cue bound", func(t *testing.T) {
		a := liveApp(t)
		s := runSource(t, a, "org.example.vectors", func(ctx context.Context, _, _ string) (tools.Result, error) {
			<-ctx.Done()
			return tools.Result{}, pluginhosttest.CallTimedOut("org.example.vectors", ctx.Err())
		})
		source := pluginSource{a: a, ap: s.ap, cue: 5 * time.Second, memory: 15 * time.Second}
		parentCtx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()

		_, err := source.whose(parentCtx, pluginhost.EmbedKindCue, "harbor",
			&pluginhost.EmbedCallError{PluginID: "org.example.vectors", Kind: pluginhost.EmbedPluginError})
		if err == nil {
			t.Fatal("expected probe timeout error")
		}
		msg := err.Error()
		if !strings.Contains(msg, "caller's deadline expired") || !strings.Contains(msg, "lane fixed bound is 5 s") {
			t.Fatalf("probe timeout error %q must report caller deadline expiry and 5 s lane bound", msg)
		}
		if strings.Contains(msg, "90 s") || strings.Contains(msg, "broker HTTP") {
			t.Fatalf("probe timeout error %q must not invent the 90 s worker/broker default", msg)
		}
	})

	t.Run("per-kind cue bound expires before later parent expiry during reap", func(t *testing.T) {
		a := liveApp(t)
		parentCtx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		s := runSource(t, a, "org.example.vectors", func(ctx context.Context, _, _ string) (tools.Result, error) {
			<-ctx.Done()

			<-parentCtx.Done()
			return tools.Result{}, pluginhosttest.CallTimedOut("org.example.vectors", ctx.Err())
		})
		source := pluginSource{a: a, ap: s.ap, cue: 35 * time.Millisecond, memory: 15 * time.Second}

		_, err := source.whose(parentCtx, pluginhost.EmbedKindCue, "harbor",
			&pluginhost.EmbedCallError{PluginID: "org.example.vectors", Kind: pluginhost.EmbedPluginError})
		if err == nil {
			t.Fatal("expected probe timeout error")
		}
		if parentCtx.Err() == nil {
			t.Fatal("test invariant broken: parent context must have expired before return")
		}
		msg := err.Error()
		if !strings.Contains(msg, "within the fixed 35 ms call bound") {
			t.Fatalf("probe timeout error %q must preserve the 35 ms cue call bound cause", msg)
		}
		if strings.Contains(msg, "caller's deadline") || strings.Contains(msg, "90 s") || strings.Contains(msg, "broker HTTP") {
			t.Fatalf("probe timeout error %q must not blame caller's deadline or invent 90 s worker default", msg)
		}
	})
}

func TestMeaningSourceEmbedReadTimeoutDistinguishesCallerCancelAndDeadline(t *testing.T) {
	t.Run("caller cancelled after dispatch preserves context.Canceled and omits fixed bound", func(t *testing.T) {
		a := liveApp(t)
		s := runSource(t, a, "org.example.vectors", working)
		checked(t, a, s)
		dispatched := make(chan struct{})
		s.mu.Lock()
		s.answer = func(ctx context.Context, _, _ string) (tools.Result, error) {
			close(dispatched)
			<-ctx.Done()
			return tools.Result{}, pluginhosttest.CallTimedOut("org.example.vectors", ctx.Err())
		}
		s.mu.Unlock()
		source := pluginSource{a: a, ap: s.ap, cue: 5 * time.Second, memory: 15 * time.Second}
		parentCtx, cancel := context.WithCancel(context.Background())
		defer cancel()

		errCh := make(chan error, 1)
		go func() {
			_, _, _, err := source.EmbedRead(parentCtx, memory.KindCue, []string{"harbor"})
			errCh <- err
		}()
		select {
		case <-dispatched:
		case <-time.After(5 * time.Second):
			t.Fatal("embed call never reached dispatch barrier")
		}
		cancel()

		var err error
		select {
		case err = <-errCh:
		case <-time.After(5 * time.Second):
			t.Fatal("EmbedRead did not return after parent cancellation")
		}
		if err == nil {
			t.Fatal("expected EmbedRead cancellation error")
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("EmbedRead error %v must preserve context.Canceled", err)
		}
		var ce *pluginhost.EmbedCallError
		if !errors.As(err, &ce) || ce.Kind != pluginhost.EmbedTimedOut {
			t.Fatalf("EmbedRead error %v must wrap EmbedCallError(EmbedTimedOut)", err)
		}
		msg := err.Error()
		if !strings.Contains(msg, "caller cancelled") {
			t.Fatalf("EmbedRead error %q must state that the caller cancelled the call", msg)
		}
		if strings.Contains(msg, "fixed") || strings.Contains(msg, "5 s") || strings.Contains(msg, "caller's deadline") {
			t.Fatalf("EmbedRead error %q must not blame the fixed bound or caller deadline on cancellation", msg)
		}
	})

	t.Run("per-kind cue bound expires after dispatch names fixed bound", func(t *testing.T) {
		a := liveApp(t)
		s := runSource(t, a, "org.example.vectors", working)
		checked(t, a, s)
		s.mu.Lock()
		s.answer = func(ctx context.Context, _, _ string) (tools.Result, error) {
			<-ctx.Done()
			return tools.Result{}, pluginhosttest.CallTimedOut("org.example.vectors", ctx.Err())
		}
		s.mu.Unlock()
		source := pluginSource{a: a, ap: s.ap, cue: 35 * time.Millisecond, memory: 15 * time.Second}

		_, _, _, err := source.EmbedRead(context.Background(), memory.KindCue, []string{"harbor"})
		if err == nil {
			t.Fatal("expected EmbedRead fixed-bound timeout error")
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("EmbedRead error %v must preserve context.DeadlineExceeded", err)
		}
		msg := err.Error()
		if !strings.Contains(msg, "fixed 35 ms call bound") {
			t.Fatalf("EmbedRead error %q must name the fixed 35 ms call bound", msg)
		}
		if strings.Contains(msg, "caller cancelled") || strings.Contains(msg, "caller's deadline") {
			t.Fatalf("EmbedRead error %q must not blame caller cancellation or caller deadline", msg)
		}
	})

	t.Run("earlier caller deadline expires after dispatch names caller deadline", func(t *testing.T) {
		a := liveApp(t)
		s := runSource(t, a, "org.example.vectors", working)
		checked(t, a, s)
		s.mu.Lock()
		s.answer = func(ctx context.Context, _, _ string) (tools.Result, error) {
			<-ctx.Done()
			return tools.Result{}, pluginhosttest.CallTimedOut("org.example.vectors", ctx.Err())
		}
		s.mu.Unlock()
		source := pluginSource{a: a, ap: s.ap, cue: 5 * time.Second, memory: 15 * time.Second}
		parentCtx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
		defer cancel()

		_, _, _, err := source.EmbedRead(parentCtx, memory.KindCue, []string{"harbor"})
		if err == nil {
			t.Fatal("expected EmbedRead caller-deadline error")
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("EmbedRead error %v must preserve context.DeadlineExceeded", err)
		}
		msg := err.Error()
		if !strings.Contains(msg, "caller's deadline expired") {
			t.Fatalf("EmbedRead error %q must state that the caller's deadline expired", msg)
		}
		if strings.Contains(msg, "fixed") || strings.Contains(msg, "caller cancelled") {
			t.Fatalf("EmbedRead error %q must not claim the fixed bound was reached or caller cancelled", msg)
		}
	})
}
