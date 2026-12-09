package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
)

func TestARefusedDrainIsToldInTheHostsOwnWords(t *testing.T) {
	const want = "the host did not send the drain to the engine"
	r, fanned, _ := wordsRig(t, "id.engine.drain-refused")
	id := r.openHearing(t)
	h := r.a.voiceHandle(id)
	if h == nil {
		t.Fatalf("rig: session %s has no handle", id)
	}
	ctx, cancel := context.WithTimeout(r.ctx, instanceBound)
	defer cancel()
	r.a.voiceDrainAfterInput(ctx, h)
	refused := func() []dashboard.VoiceEvent {
		var out []dashboard.VoiceEvent
		for _, ev := range sinkEvents(fanned) {
			if ev.Type == "drain_refused" && ev.SessionID == id {
				out = append(out, ev)
			}
		}
		return out
	}
	for deadline := time.Now().Add(instanceBound); len(refused()) == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("rig: a drain with no end of its input was not refused (sink: %v)", fanned.types())
		}
	}
	time.Sleep(200 * time.Millisecond)
	got := refused()
	if len(got) != 1 {
		t.Fatalf("rig: the drain was refused %d times, want once (sink: %v)", len(got), fanned.types())
	}
	if got[0].Reason != want {
		t.Fatalf("A REFUSED DRAIN WAS TOLD TO THE PAGES AS %q, want the host's own words %q", got[0].Reason, want)
	}
}

func TestADrainTheEngineRefusedIsToldInTheHostsOwnWords(t *testing.T) {
	const private = "/home/someone/the-engine-says-no"
	const want = "the engine refused the drain"
	r, fanned, _ := wordsRig(t, "id.engine.drain-engine-refused")
	id := r.openHearing(t)
	h := r.a.voiceHandle(id)
	if h == nil {
		t.Fatalf("rig: session %s has no handle", id)
	}
	ctx, cancel := context.WithTimeout(r.ctx, instanceBound)
	defer cancel()
	if err := r.v.FinishInputFor(ctx, id, "in-0", 1600); err != nil {
		t.Fatalf("rig: the input's end was not registered: %v", err)
	}
	r.closeRefusal.Store(`{"code":-32000,"message":"` + private + `"}`)
	r.a.voiceDrainAfterInput(ctx, h)
	select {
	case c := <-r.closes:
		if c.session != id || c.mode != "drain" {
			t.Fatalf("rig: the engine was asked %+v, want the drain of %s", c, id)
		}
	case <-time.After(instanceBound):
		t.Fatal("rig: the drain-close never reached the engine")
	}
	var refused []dashboard.VoiceEvent
	for deadline := time.Now().Add(instanceBound); ; time.Sleep(5 * time.Millisecond) {
		refused = refused[:0]
		for _, ev := range sinkEvents(fanned) {
			if ev.Type == "drain_refused" && ev.SessionID == id {
				refused = append(refused, ev)
			}
		}
		if len(refused) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("rig: the drain the engine refused was not told (sink: %v)", fanned.types())
		}
	}
	time.Sleep(200 * time.Millisecond)
	n := 0
	for _, ev := range sinkEvents(fanned) {
		if ev.Type == "drain_refused" && ev.SessionID == id {
			n++
		}
		if strings.Contains(ev.Reason, private) {
			t.Fatalf("THE ENGINE'S OWN ANSWER REACHED THE PAGES in a %s event: %+v", ev.Type, ev)
		}
	}
	if n != 1 || refused[0].Reason != want {
		t.Fatalf("A DRAIN THE ENGINE REFUSED WAS TOLD %d TIMES, FIRST AS %q, want once as the host's own words %q", n, refused[0].Reason, want)
	}
}
