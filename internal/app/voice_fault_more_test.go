package app

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func TestAFinalHeardWhileItsOpenIsPendingIsJudgedByItsOwnInstance(t *testing.T) {
	for _, faulted := range []bool{true, false} {
		name := "a healthy open"
		if faulted {
			name = "a host fault while the open is pending"
		}
		t.Run(name, func(t *testing.T) {
			const words = "the words heard while the open was pending"
			r, fanned, wakes := wordsRig(t, fmt.Sprintf("id.engine.pending-%v", faulted))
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
			if faulted {
				r.event(`{"type":"synthesis_start","synthesis_id":"syn-unowned-pending","output_stream":7,"sequence":1}`)
			}
			r.event(fmt.Sprintf(`{"type":"transcript_final","session_id":%q,"sequence":2,"text":%q}`, id, words))
			for deadline := time.Now().Add(instanceBound); len(wakes()) == 0 && fanned.find("transcript_withheld", 2) == nil; time.Sleep(5 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatalf("the final heard while the open was pending was neither answered nor withheld (sink: %v)", fanned.types())
				}
			}
			time.Sleep(200 * time.Millisecond)
			close(r.openHold)
			select {
			case <-opened:
			case <-time.After(instanceBound):
				t.Fatal("rig: the open never returned once its answer was let go")
			}
			if faulted {
				if w := wakes(); len(w) != 0 {
					t.Fatalf("WORDS HEARD WHILE A FAULTED SESSION'S OPEN WAS PENDING WERE ANSWERED: %+v", w)
				}
				if fanned.find("transcript_final", 2) != nil {
					t.Fatalf("the faulted session's final reached the pages: %v", fanned.types())
				}
				if n := fanned.find("transcript_withheld", 2); n == nil || n.SessionID != id {
					t.Fatalf("the faulted session's final was not announced as withheld: %v", fanned.types())
				}
				return
			}

			if w := wakes(); len(w) != 1 || w[0].role != "participant" || w[0].words != store.HeardFromSomeone("", words) {
				t.Fatalf("the healthy session's final heard while its open was pending woke the model %+v, want one participant wake reading exactly %q", w, store.HeardFromSomeone("", words))
			}
		})
	}
}

func TestAnEngineFailuresNoticeReachesThePagesOnceUnderBackpressure(t *testing.T) {
	r, fanned, _ := wordsRig(t, "id.engine.failure-backpressure")
	id := r.openHearing(t)
	gate := make(chan struct{})
	var gateOnce sync.Once
	openGate := func() { gateOnce.Do(func() { close(gate) }) }
	t.Cleanup(openGate)
	r.a.voiceEventSink = func(ev dashboard.VoiceEvent) {
		<-gate
		fanned.enqueue(ev)
	}
	reached, release := make(chan struct{}), make(chan struct{})
	var reachOnce, releaseOnce sync.Once
	letGo := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(letGo)
	saved := voiceEndHeld
	voiceEndHeld = func(h *voiceHandle) {
		if h.id == id {
			reachOnce.Do(func() { close(reached) })
			<-release
		}
	}
	t.Cleanup(func() { voiceEndHeld = saved })
	for i := 0; i < 200; i++ {
		r.event(fmt.Sprintf(`{"type":"transcript_partial","session_id":%q,"sequence":%d,"text":"partial %d"}`, id, 10+i, i))
	}
	dropped := r.a.voiceFanDropped.Load()
	if dropped == 0 {
		t.Fatalf("rig: the fan-out dropped nothing, so it was never past its bound")
	}
	r.event(fmt.Sprintf(`{"type":"failure","session_id":%q,"sequence":300,"reason":"a test's engine failure"}`, id))
	select {
	case <-reached:
	case <-time.After(instanceBound):
		t.Fatal("rig: the session's end never reached its handling")
	}
	time.Sleep(300 * time.Millisecond)
	letGo()
	openGate()
	count := func() int {
		n := 0
		for _, ev := range sinkEvents(fanned) {
			if ev.Type == "failure" && ev.SessionID == id {
				n++
			}
		}
		return n
	}
	for deadline := time.Now().Add(instanceBound); count() == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("THE FAILURE'S ONLY NOTICE WAS LOST under backpressure (fan dropped %d)", r.a.voiceFanDropped.Load())
		}
	}
	time.Sleep(300 * time.Millisecond)
	if n := count(); n != 1 {
		t.Fatalf("the failure reached the pages %d times, want once", n)
	}
}
