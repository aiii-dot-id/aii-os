package app

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
)

func TestAFailureEventWhileTheOpenIsHeldThenAnUnknownAdmissionIsToldOnce(t *testing.T) {
	r, fanned, _ := wordsRig(t, "id.engine.owner-held-unknown")
	r.openAsked, r.openHold = make(chan string, 1), make(chan struct{})
	held := true
	t.Cleanup(func() {
		if held {
			close(r.openHold)
		}
	})
	chooseSpeech(r.a, r.ap.ID, r.ap.ID)
	opened := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(r.ctx, 500*time.Millisecond)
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
	r.event(fmt.Sprintf(`{"type":"failure","session_id":%q,"sequence":1,"reason":"a test's failure while its open was held"}`, id))
	select {
	case err := <-opened:
		if err == nil {
			t.Fatal("rig: the open was answered; its admission was to stay unknown")
		}
	case <-time.After(instanceBound):
		t.Fatal("rig: the open never gave up")
	}
	close(r.openHold)
	held = false
	settleOneNotice(t, fanned, id, "for a failure event while the open was held, its admission then unknown")
}

func TestAHostFaultThenAnEngineFailureIsToldOnceWithTheEnginesReason(t *testing.T) {
	const why = "the engine's own words for its failure after a host fault"
	r, fanned, _ := wordsRig(t, "id.engine.owner-fault-then-failure")
	id := r.openHearing(t)
	r.faultIt(t, id, 1)
	time.Sleep(200 * time.Millisecond)
	r.event(fmt.Sprintf(`{"type":"failure","session_id":%q,"sequence":2,"reason":%q}`, id, why))
	settleOneNotice(t, fanned, id, "for an engine failure after a host fault")
	for _, ev := range sinkEvents(fanned) {
		if ev.Type == "failure" && ev.SessionID == id && ev.Reason != why {
			t.Fatalf("the failure notice after a host fault does not carry the engine's reason: %q", ev.Reason)
		}
	}
}

func TestAHostFaultThenACleanEndSaysNoEngineFailure(t *testing.T) {
	r, fanned, _ := wordsRig(t, "id.engine.owner-fault-then-end")
	id := r.openHearing(t)
	r.faultIt(t, id, 1)
	r.endIt(t, id, 2)
	time.Sleep(300 * time.Millisecond)
	if n := failureNotices(fanned, id); n != 0 {
		t.Fatalf("a host fault followed by a clean end was told as %d engine failures, want none (sink: %v)", n, fanned.types())
	}
}

func TestASlowPageDoesNotHoldAFailedSessionsEnd(t *testing.T) {
	r, fanned, _ := wordsRig(t, "id.engine.owner-slow-page")
	id := r.openHearing(t)
	gate := make(chan struct{})
	var once sync.Once
	free := func() { once.Do(func() { close(gate) }) }
	t.Cleanup(free)
	r.a.voiceEventSink = func(ev dashboard.VoiceEvent) {
		<-gate
		fanned.enqueue(ev)
	}
	r.event(fmt.Sprintf(`{"type":"failure","session_id":%q,"sequence":1,"reason":"a test's failure behind a slow page"}`, id))
	for deadline := time.Now().Add(instanceBound); r.a.voiceHandle(id) != nil; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("A SLOW PAGE HELD THE FAILED SESSION'S END: the application still holds the session while the pages' sink is blocked")
		}
	}
	free()
	settleOneNotice(t, fanned, id, "for a failure behind a slow page, once the page is free")
}
