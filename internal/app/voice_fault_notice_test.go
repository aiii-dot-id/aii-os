package app

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func failureNotices(l *pageLog, id string) int {
	n := 0
	for _, ev := range sinkEvents(l) {
		if ev.Type == "failure" && ev.SessionID == id {
			n++
		}
	}
	return n
}

func settleOneNotice(t *testing.T, l *pageLog, id, when string) {
	t.Helper()
	for deadline := time.Now().Add(instanceBound); failureNotices(l, id) == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("THE FAILURE WAS NOT SAID %s (sink: %v)", when, l.types())
		}
	}
	time.Sleep(300 * time.Millisecond)
	if n := failureNotices(l, id); n != 1 {
		t.Fatalf("THE FAILURE WAS SAID %d TIMES %s, want once (sink: %v)", n, when, l.types())
	}
}

func TestAFailureDuringAPendingOpenIsToldOnce(t *testing.T) {
	t.Run("the failure event, then the open is answered", func(t *testing.T) {
		r, fanned, _ := wordsRig(t, "id.engine.notice-answered")
		r.openAsked, r.openHold = make(chan string, 1), make(chan struct{})
		chooseSpeech(r.a, r.ap.ID, r.ap.ID)
		opened := make(chan error, 1)
		go func() {
			ctx, cancel := context.WithTimeout(r.ctx, instanceBound)
			defer cancel()
			_, err := r.a.OpenVoiceSession(ctx, "mic", "spk", "conversation", nil)
			opened <- err
		}()
		var id string
		select {
		case id = <-r.openAsked:
		case <-time.After(instanceBound):
			t.Fatal("rig: the engine was never asked to open")
		}
		r.event(fmt.Sprintf(`{"type":"failure","session_id":%q,"sequence":1,"reason":"a test's failure while its open was pending"}`, id))
		time.Sleep(200 * time.Millisecond)
		close(r.openHold)
		select {
		case <-opened:
		case <-time.After(instanceBound):
			t.Fatal("rig: the open never returned once its answer was let go")
		}
		settleOneNotice(t, fanned, id, "for a failure while the open was pending, the open then answered")
	})
	t.Run("the open's admission stays unknown, then a failed snapshot", func(t *testing.T) {
		r, fanned, _ := wordsRig(t, "id.engine.notice-unknown")
		r.openAsked, r.openHold = make(chan string, 1), make(chan struct{})
		t.Cleanup(func() {
			select {
			case <-r.openHold:
			default:
				close(r.openHold)
			}
		})
		chooseSpeech(r.a, r.ap.ID, r.ap.ID)
		opened := make(chan error, 1)
		go func() {
			ctx, cancel := context.WithTimeout(r.ctx, 300*time.Millisecond)
			defer cancel()
			_, err := r.a.OpenVoiceSession(ctx, "mic", "spk", "conversation", nil)
			opened <- err
		}()
		var id string
		select {
		case id = <-r.openAsked:
		case <-time.After(instanceBound):
			t.Fatal("rig: the engine was never asked to open")
		}
		select {
		case err := <-opened:
			if err == nil {
				t.Fatal("rig: the open was answered; its admission was to stay unknown")
			}
		case <-time.After(instanceBound):
			t.Fatal("rig: the open never gave up")
		}
		close(r.openHold)
		r.heldUntilItsEnd(t, id)
		r.lifecycle.Store("failed")
		ctx, cancel := context.WithTimeout(r.ctx, instanceBound)
		defer cancel()
		if _, err := r.v.Status(ctx); err != nil {
			t.Fatalf("rig: the status that reports failed: %v", err)
		}
		settleOneNotice(t, fanned, id, "for a failed snapshot of an open whose admission stayed unknown")
		r.givenBackAtItsEnd(t, id)
	})
}

func TestAnEngineFailureAfterAHostFaultIsToldOnce(t *testing.T) {
	r, fanned, _ := wordsRig(t, "id.engine.notice-after-fault")
	id := r.openHearing(t)
	r.faultIt(t, id, 1)
	time.Sleep(200 * time.Millisecond)
	r.event(fmt.Sprintf(`{"type":"failure","session_id":%q,"sequence":2,"reason":"a test's failure after a host fault"}`, id))
	settleOneNotice(t, fanned, id, "for an engine failure after a host fault")
}
