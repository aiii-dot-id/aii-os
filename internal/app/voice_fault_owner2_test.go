package app

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
)

func TestAnUnnamedEngineFailureIsToldOnceNamedForItsSession(t *testing.T) {
	r, fanned, _ := wordsRig(t, "id.engine.owner-unnamed")
	id := r.openHearing(t)
	r.event(`{"type":"failure","sequence":1,"reason":"a test's failure that names no session"}`)
	count := func() (named, unnamed, other int) {
		for _, ev := range sinkEvents(fanned) {
			if ev.Type != "failure" {
				continue
			}
			switch ev.SessionID {
			case id:
				named++
			case "":
				unnamed++
			default:
				other++
			}
		}
		return
	}
	for deadline := time.Now().Add(instanceBound); ; time.Sleep(5 * time.Millisecond) {
		if n, u, o := count(); n+u+o > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("THE UNNAMED FAILURE WAS NOT SAID (sink: %v)", fanned.types())
		}
	}
	time.Sleep(300 * time.Millisecond)
	if n, u, o := count(); n != 1 || u != 0 || o != 0 {
		t.Fatalf("THE UNNAMED FAILURE WAS SAID AS %d NAMED, %d UNNAMED AND %d FOR OTHERS, want 1, 0 and 0 (sink: %v)", n, u, o, fanned.types())
	}
}

func TestTheNoticeOutlivesTheObserversCleanupDuringTheOpen(t *testing.T) {
	r, fanned, _ := wordsRig(t, "id.engine.owner-lifetime")
	chooseSpeech(r.a, r.ap.ID, r.ap.ID)
	reached, release := make(chan string, 1), make(chan struct{})
	var once, letOnce sync.Once
	letGo := func() { letOnce.Do(func() { close(release) }) }
	t.Cleanup(letGo)
	saved := voiceOpenHeld
	voiceOpenHeld = func(id string) {
		once.Do(func() {
			reached <- id
			<-release
		})
	}
	t.Cleanup(func() { voiceOpenHeld = saved })
	opened := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*instanceBound)
		defer cancel()
		_, err := r.a.OpenVoiceSession(ctx, "mic", "spk", "conversation", nil)
		opened <- err
	}()
	var id string
	select {
	case id = <-reached:
	case <-time.After(instanceBound):
		t.Fatal("rig: the open never reached the point after its outcome is kept")
	}
	r.lifecycle.Store("failed")
	ctx, cancel := context.WithTimeout(r.ctx, instanceBound)
	defer cancel()
	if _, err := r.v.Status(ctx); err != nil {
		t.Fatalf("rig: the status that reports failed: %v", err)
	}
	r.stopLane()
	for deadline := time.Now().Add(instanceBound); r.a.noticeFor(id) != nil; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("rig: the observer never cleaned up after its lane ended")
		}
	}
	letGo()
	select {
	case <-opened:
	case <-time.After(instanceBound):
		t.Fatal("rig: the open never returned once let go")
	}
	settleOneNotice(t, fanned, id, "for a snapshot failure whose observer cleaned up during the open")
}

func TestAnAdmittedFailureSendIsSettledBeforeShutdownCompletes(t *testing.T) {
	r, fanned, _ := wordsRig(t, "id.engine.owner-shutdown-admitted")
	id := r.openHearing(t)
	gate := make(chan struct{})
	var gateOnce sync.Once
	free := func() { gateOnce.Do(func() { close(gate) }) }
	t.Cleanup(free)
	r.a.voiceEventSink = func(ev dashboard.VoiceEvent) {
		if ev.Type == "failure" {
			<-gate
		}
		fanned.enqueue(ev)
	}
	r.event(fmt.Sprintf(`{"type":"failure","session_id":%q,"sequence":1,"reason":"a test's failure before shutdown"}`, id))
	for deadline := time.Now().Add(instanceBound); r.a.voiceHandle(id) != nil; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the failed session was not let go while its notice's send was held")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	var pending *ShutdownPending
	if err := r.a.Shutdown(ctx); !errors.As(err, &pending) {
		t.Fatalf("Shutdown with the notice's send held answered %v, want ShutdownPending", err)
	}
	select {
	case <-r.a.stopDone:
		t.Fatal("THE TEARDOWN COMPLETED WITH AN ADMITTED NOTICE STILL UNSETTLED")
	default:
	}

	r.stopLane()
	free()
	select {
	case <-r.a.stopDone:
	case <-time.After(4 * instanceBound):
		t.Fatal("the teardown never completed once the notice's send settled")
	}
	if r.a.stopErr != nil {
		t.Fatalf("the teardown completed with an error: %v", r.a.stopErr)
	}
	if n := failureNotices(fanned, id); n != 1 {
		t.Fatalf("the failure before shutdown was delivered %d times, want once", n)
	}
}

func TestAFailureNoticeAfterShutdownBeginsStartsNoSend(t *testing.T) {
	r, fanned, _ := wordsRig(t, "id.engine.owner-shutdown-refused")
	id := r.openHearing(t)
	reached, release := make(chan struct{}), make(chan struct{})
	var once, letOnce sync.Once
	letGo := func() { letOnce.Do(func() { close(release) }) }
	t.Cleanup(letGo)
	saved := voiceNoticeAdmitHeld
	voiceNoticeAdmitHeld = func(sid string) {
		if sid == id {
			once.Do(func() { close(reached) })
			<-release
		}
	}
	t.Cleanup(func() { voiceNoticeAdmitHeld = saved })
	r.event(fmt.Sprintf(`{"type":"failure","session_id":%q,"sequence":1,"reason":"a test's failure at shutdown"}`, id))
	select {
	case <-reached:
	case <-time.After(instanceBound):
		t.Fatal("rig: the failure's notice never reached its admission")
	}
	shut := make(chan error, 1)
	go func() { shut <- r.a.Shutdown(context.Background()) }()
	for deadline := time.Now().Add(instanceBound); ; time.Sleep(5 * time.Millisecond) {
		r.a.bgMu.Lock()
		stopping := r.a.stopping
		r.a.bgMu.Unlock()
		if stopping {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("rig: Shutdown never began")
		}
	}

	r.stopLane()
	letGo()
	select {
	case <-r.a.stopDone:
	case <-time.After(4 * instanceBound):
		t.Fatal("rig: the teardown never completed")
	}
	if err := <-shut; err != nil || r.a.stopErr != nil {
		t.Fatalf("the teardown completed with an error: %v (%v)", err, r.a.stopErr)
	}
	time.Sleep(200 * time.Millisecond)
	if n := failureNotices(fanned, id); n != 0 {
		t.Fatalf("A FAILURE NOTICE WAS SENT AFTER SHUTDOWN BEGAN: %d sink calls, want none (the page learns by its connection closing)", n)
	}

	r.a.tellFailure(&voiceNotice{}, id, "a late failure after shutdown")
	time.Sleep(200 * time.Millisecond)
	if n := failureNotices(fanned, id); n != 0 {
		t.Fatalf("A FAILURE NOTICE WAS SENT AFTER SHUTDOWN COMPLETED: %d sink calls", n)
	}
}

func hostFaultNotices(l *pageLog, id string) int {
	n := 0
	for _, ev := range sinkEvents(l) {
		if ev.Type == "host_fault" && ev.SessionID == id && ev.Reason != "" {
			n++
		}
	}
	return n
}

func settleOneFault(t *testing.T, l *pageLog, id, when string) {
	t.Helper()
	for deadline := time.Now().Add(instanceBound); hostFaultNotices(l, id) == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("THE HOST FAULT WAS NOT SAID %s: the session stopped without a word (sink: %v)", when, l.types())
		}
	}
	time.Sleep(300 * time.Millisecond)
	if n := hostFaultNotices(l, id); n != 1 {
		t.Fatalf("THE HOST FAULT WAS SAID %d TIMES %s, want once (sink: %v)", n, when, l.types())
	}
}

func TestAHostFaultAloneIsSaidOnceAndIsNoEngineFailure(t *testing.T) {
	r, fanned, _ := wordsRig(t, "id.engine.hostfault-alone")
	id := r.openHearing(t)
	r.faultIt(t, id, 1)
	r.endIt(t, id, 2)
	settleOneFault(t, fanned, id, "for a host fault alone")
	if n := failureNotices(fanned, id); n != 0 {
		t.Fatalf("a host fault alone was told as %d engine failures, want none", n)
	}
}

func TestAHostFaultThenAnEngineFailureSaysEachOnce(t *testing.T) {
	const why = "the engine's words for its failure after the host's fault"
	r, fanned, _ := wordsRig(t, "id.engine.hostfault-then-failure")
	id := r.openHearing(t)
	r.faultIt(t, id, 1)
	time.Sleep(200 * time.Millisecond)
	r.event(fmt.Sprintf(`{"type":"failure","session_id":%q,"sequence":2,"reason":%q}`, id, why))
	settleOneFault(t, fanned, id, "for a host fault before an engine failure")
	settleOneNotice(t, fanned, id, "for an engine failure after a host fault")
}

func TestAHostFaultWhileTheOpenIsPendingIsSaidOnce(t *testing.T) {
	r, fanned, _ := wordsRig(t, "id.engine.hostfault-pending")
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
	r.event(`{"type":"synthesis_start","synthesis_id":"syn-unowned-pending-fault","output_stream":7,"sequence":1}`)
	time.Sleep(200 * time.Millisecond)
	close(r.openHold)
	select {
	case <-opened:
	case <-time.After(instanceBound):
		t.Fatal("rig: the open never returned once its answer was let go")
	}
	settleOneFault(t, fanned, id, "for a host fault while the open was pending")
}

func TestALaneThatEndsAfterAHostFaultSaysTheHostsWordAndNoEngineFailure(t *testing.T) {
	r, fanned, _ := wordsRig(t, "id.engine.hostfault-lane-end")
	id := r.openHearing(t)
	r.faultIt(t, id, 1)
	r.stopLane()
	var last *dashboard.VoiceEvent
	for deadline := time.Now().Add(instanceBound); last == nil; time.Sleep(5 * time.Millisecond) {
		for _, ev := range sinkEvents(fanned) {
			if ev.SessionID == "" && (ev.Type == "closed" || ev.Type == "failed" || ev.Type == "host_fault") {
				ev := ev
				last = &ev
			}
		}
		if last == nil && time.Now().After(deadline) {
			t.Fatalf("rig: the lane's last word never reached the pages (sink: %v)", fanned.types())
		}
	}
	if last.Type != "host_fault" || last.Reason == "" {
		t.Fatalf("THE LANE'S END AFTER A HOST FAULT ALONE WAS SAID AS %q (%q), want the host's own type with its reason (sink: %v)", last.Type, last.Reason, fanned.types())
	}
	for _, ev := range sinkEvents(fanned) {
		if ev.Type == "failed" || ev.Type == "failure" {
			t.Fatalf("A HOST FAULT ALONE REACHED THE PAGES AS THE ENGINE FAILING: %+v (sink: %v)", ev, fanned.types())
		}
	}
}
