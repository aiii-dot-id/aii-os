package app

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestAnAskTheEngineTookKeepsTheOpenWaitingWhateverAnotherAskAnswered(t *testing.T) {

	const askBound, openWait, heldFor, endBound = 5 * time.Second, 30 * time.Second, 150 * time.Millisecond, 5 * time.Second
	refused := errors.New("the engine refused the close: the session is already ending")

	t.Run("the refused first ask is answered after the taken second", func(t *testing.T) {
		r := newParkedAsks(t)
		first, firstDone := r.ask(t, askBound, "drain")
		origin := r.mark(t, "the first ask is in flight")
		second, secondDone := r.ask(t, askBound, "abort")
		second.answer <- nil
		r.answered(t, askBound, secondDone, nil)
		r.markIs(t, origin, "the second ask was taken; the first is in flight")
		first.answer <- refused
		r.answered(t, askBound, firstDone, refused)
		r.markIs(t, origin, "THE REFUSED FIRST ASK CLEARED THE MARK THE TAKEN SECOND ASK SET UP: the engine took the abort, and the next open would go to it at once")
		r.waitHoldsUntilTheEnd(t, openWait, heldFor, endBound)
	})

	t.Run("the refused first ask is answered while the taken second is in flight", func(t *testing.T) {
		r := newParkedAsks(t)
		first, firstDone := r.ask(t, askBound, "drain")
		origin := r.mark(t, "the first ask is in flight")
		second, secondDone := r.ask(t, askBound, "abort")
		first.answer <- refused
		r.answered(t, askBound, firstDone, refused)
		r.markIs(t, origin, "THE REFUSED FIRST ASK CLEARED THE MARK WHILE THE SECOND ASK WAS STILL IN FLIGHT: the next open would go to the engine at once")
		second.answer <- nil
		r.answered(t, askBound, secondDone, nil)
		r.markIs(t, origin, "the second ask was taken after the first was refused")
		r.waitHoldsUntilTheEnd(t, openWait, heldFor, endBound)
	})

	t.Run("positive control: a lone refused ask lets the open go at once", func(t *testing.T) {
		r := newParkedAsks(t)
		only, onlyDone := r.ask(t, askBound, "abort")
		r.mark(t, "the only ask is in flight")
		only.answer <- refused
		r.answered(t, askBound, onlyDone, refused)
		if got := r.h.closeAsked.Load(); got != 0 {
			t.Fatalf("a lone ask the engine refused left the session marked as being ended (closeAsked %d): an open would wait for a session nobody is ending", got)
		}
		returned := make(chan error, 1)
		go func() { returned <- awaitVoiceEnd(context.Background(), r.h, openWait) }()
		select {
		case err := <-returned:
			if err != nil {
				t.Fatalf("the open's wait was given up: %v", err)
			}
		case <-time.After(endBound):
			t.Fatalf("an open waited %s for a session whose only ask the engine refused", endBound)
		}
	})
}

type parkedAsks struct {
	h     *voiceHandle
	e     *parkedCloseEngine
	ended chan struct{}
}

type parkedCloseEngine struct {
	*fakeEngineSession
	asks chan parkedAsk
}

type parkedAsk struct {
	mode   string
	answer chan error
}

func (e *parkedCloseEngine) CloseFor(ctx context.Context, _, mode, _ string) error {
	a := parkedAsk{mode: mode, answer: make(chan error, 1)}
	select {
	case e.asks <- a:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-a.answer:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func newParkedAsks(t *testing.T) *parkedAsks {
	t.Helper()
	e := &parkedCloseEngine{fakeEngineSession: &fakeEngineSession{}, asks: make(chan parkedAsk)}
	ended := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-ended:
		default:
			close(ended)
		}
	})
	return &parkedAsks{h: &voiceHandle{id: "vs-asks", v: e, done: ended, drained: make(chan struct{})}, e: e, ended: ended}
}

func (r *parkedAsks) ask(t *testing.T, bound time.Duration, mode string) (parkedAsk, <-chan error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 4*bound)
	t.Cleanup(cancel)
	result := make(chan error, 1)
	go func() { result <- r.h.askClose(ctx, mode, "the test") }()
	select {
	case a := <-r.e.asks:
		if a.mode != mode {
			t.Fatalf("rig: the engine holds a %q ask, want %q", a.mode, mode)
		}
		return a, result
	case <-time.After(bound):
		t.Fatalf("rig: the %s ask never reached the engine within %s", mode, bound)
		return parkedAsk{}, nil
	}
}

func (r *parkedAsks) answered(t *testing.T, bound time.Duration, result <-chan error, want error) {
	t.Helper()
	select {
	case err := <-result:
		if !errors.Is(err, want) {
			t.Fatalf("rig: the ask returned %v, want %v", err, want)
		}
	case <-time.After(bound):
		t.Fatalf("rig: an answered ask did not return within %s", bound)
	}
}

func (r *parkedAsks) mark(t *testing.T, when string) int64 {
	t.Helper()
	got := r.h.closeAsked.Load()
	if got == 0 {
		t.Fatalf("rig: %s, and the session is not marked as being ended", when)
	}
	return got
}

func (r *parkedAsks) markIs(t *testing.T, origin int64, when string) {
	t.Helper()
	if got := r.h.closeAsked.Load(); got != origin {
		t.Fatalf("%s (closeAsked %d, the first ask set %d)", when, got, origin)
	}
}

func (r *parkedAsks) waitHoldsUntilTheEnd(t *testing.T, openWait, heldFor, endBound time.Duration) {
	t.Helper()
	returned := make(chan error, 1)
	go func() { returned <- awaitVoiceEnd(context.Background(), r.h, openWait) }()
	select {
	case err := <-returned:
		t.Fatalf("an open went to the engine at once (%v) while the session it was asked to end was still ending", err)
	case <-time.After(heldFor):
	}
	close(r.ended)
	select {
	case err := <-returned:
		if err != nil {
			t.Fatalf("the open's wait was given up: %v", err)
		}
	case <-time.After(endBound):
		t.Fatalf("the open's wait did not end within %s of the session's end", endBound)
	}
}
