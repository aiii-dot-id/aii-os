package app

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/audio"
	"github.com/aiii-dot-id/aii-os/internal/identity"
	"github.com/aiii-dot-id/aii-os/internal/ring"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

const instanceBound = 5 * time.Second

func wordsRig(t *testing.T, engineID string) (*faultRig, *pageLog, func() []wokenWith) {
	t.Helper()
	r := newFaultRig(t, engineID)
	st, err := store.NewForTest(filepath.Join(t.TempDir(), "aii.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	r.a.store = st
	r.a.engine = identity.NewEngine(st, nil, ring.NewManager(), nil, identity.Ports{})
	fanned := &pageLog{}
	r.a.voiceEventSink = fanned.enqueue
	var mu sync.Mutex
	var woken []wokenWith
	saved := voiceWake
	voiceWake = func(_ *App, _ context.Context, role, words string) (string, error) {
		mu.Lock()
		woken = append(woken, wokenWith{role, words})
		mu.Unlock()
		return "a reply", nil
	}
	t.Cleanup(func() { voiceWake = saved })
	return r, fanned, func() []wokenWith {
		mu.Lock()
		defer mu.Unlock()
		return append([]wokenWith(nil), woken...)
	}
}

func (r *faultRig) faultIt(t *testing.T, id string, seq int64) {
	t.Helper()
	h := r.a.voiceHandle(id)
	r.event(fmt.Sprintf(`{"type":"synthesis_start","synthesis_id":"syn-unowned-%d","output_stream":7,"sequence":%d}`, seq, seq))
	select {
	case <-h.Done():
	case <-time.After(instanceBound):
		t.Fatalf("rig: the fault never reached session %s's Done", id)
	}
}

func (r *faultRig) endIt(t *testing.T, id string, seq int64) {
	t.Helper()
	r.event(fmt.Sprintf(`{"type":"session_end","session_id":%q,"sequence":%d}`, id, seq))
	for deadline := time.Now().Add(instanceBound); r.a.voiceHandle(id) != nil; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("rig: the application still holds session %s after its end", id)
		}
	}

	if b, ok := r.bindings.Load(id); ok {
		select {
		case <-b.(*audio.Binding).Released():
		case <-time.After(instanceBound):
			t.Fatalf("rig: session %s's audio binding was never given back after its end", id)
		}
	}
}

func TestAFaultedSessionsQueuedFinalStaysWithheldAfterItsDriverOpensTheNext(t *testing.T) {
	const words, query = "the first session's untrusted amber words", "untrusted amber"
	r, fanned, wakes := wordsRig(t, "id.engine.instance-a")
	first := r.openHearing(t)
	r.faultIt(t, first, 1)
	r.endIt(t, first, 2)
	second := r.openHearing(t)
	if second == first || r.v.Faulted() {
		t.Fatalf("rig: a second, healthy instance is open on the driver (%s after %s, faulted %v)", second, first, r.v.Faulted())
	}

	r.a.voiceEngineEvent(r.ap, finalRaw(first, 3, words), r.a.fanVoiceEvent)
	if n := fanned.find("transcript_withheld", 3); n == nil || n.SessionID != first || n.Reason == "" {
		t.Fatalf("the faulted session's final was not announced as withheld, with a reason, after the next open: %v", fanned.types())
	}
	time.Sleep(200 * time.Millisecond)
	if w := wakes(); len(w) != 0 {
		t.Fatalf("WORDS OF A FAULTED SESSION WERE ANSWERED once its driver opened a healthy successor: %+v", w)
	}
	rows := historyRows(t, r.a, query)
	if len(rows) != 1 || rows[0].Delivery != "withheld" || rows[0].Session != first || rows[0].Final != 3 {
		t.Fatalf("the faulted session's final was not retained once as withheld: %+v", rows)
	}
	if fanned.find("transcript_final", 3) != nil {
		t.Fatalf("the faulted session's final reached the pages as a transcript_final: %v", fanned.types())
	}
}

func TestAHealthySessionsQueuedFinalIsNotWithheldForItsSuccessorsFault(t *testing.T) {
	const words, query = "the first session's healthy violet words", "healthy violet"
	r, fanned, wakes := wordsRig(t, "id.engine.instance-b")
	first := r.openHearing(t)
	r.endIt(t, first, 1)
	second := r.openHearing(t)
	r.faultIt(t, second, 1)

	r.a.voiceEngineEvent(r.ap, finalRaw(first, 2, words), r.a.fanVoiceEvent)
	for deadline := time.Now().Add(instanceBound); len(wakes()) == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("THE HEALTHY SESSION'S FINAL WAS NOT DELIVERED after its successor faulted (sink: %v)", fanned.types())
		}
	}

	if w := wakes(); len(w) != 1 || w[0].role != "participant" || w[0].words != store.HeardFromSomeone("", words) {
		t.Fatalf("the healthy session's final woke the model %+v, want one participant wake reading exactly %q", w, store.HeardFromSomeone("", words))
	}
	if n := fanned.find("transcript_withheld", 2); n != nil && n.SessionID == first {
		t.Fatalf("the healthy session's final was withheld for its successor's fault: %+v", n)
	}
	rows := historyRows(t, r.a, query)
	if len(rows) != 1 || rows[0].Delivery != "delivered" || rows[0].Session != first {
		t.Fatalf("the healthy session's final was not retained once as delivered: %+v", rows)
	}
}

func TestUnderSAFEAFaultedSessionsFinalIsSAFEsAndNothingIsKept(t *testing.T) {
	const words, query = "the untrusted saffron words under safe", "untrusted saffron"
	r, fanned, wakes := wordsRig(t, "id.engine.instance-c")
	id := r.openHearing(t)
	r.faultIt(t, id, 1)
	r.a.mode.mu.Lock()
	r.a.mode.mode, r.a.mode.reason = ModeSafe, "a test's SAFE"
	r.a.mode.mu.Unlock()
	safeBefore, withheldBefore := r.a.voiceSafeDropped.Load(), r.a.speakerWithheldFinals.Load()
	r.event(fmt.Sprintf(`{"type":"transcript_final","session_id":%q,"sequence":2,"text":%q}`, id, words))
	for deadline := time.Now().Add(instanceBound); r.a.voiceSafeDropped.Load() == safeBefore; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("under SAFE the faulted session's final was not dropped as SAFE's (SAFE drops %d, withheld %d)", r.a.voiceSafeDropped.Load(), r.a.speakerWithheldFinals.Load())
		}
	}
	if got := r.a.speakerWithheldFinals.Load(); got != withheldBefore {
		t.Fatalf("under SAFE the final was also counted as withheld by the speaker rule (%d, was %d): it is SAFE's alone", got, withheldBefore)
	}
	if h := r.a.voiceHandle(id); h == nil || h.replyOutcome.Load() != "withheld under SAFE, no reply" {
		t.Fatalf("under SAFE the session's outcome is not SAFE's (held %v)", h != nil)
	}
	if n := fanned.find("transcript_withheld", 2); n != nil {
		t.Fatalf("under SAFE the fault rule still announced the final as kept and withheld: %+v", n)
	}
	if fanned.find("transcript_final", 2) != nil {
		t.Fatalf("under SAFE the final reached the pages: %v", fanned.types())
	}
	if w := wakes(); len(w) != 0 {
		t.Fatalf("under SAFE the final woke the model: %+v", w)
	}
	r.a.mode.mu.Lock()
	r.a.mode.mode = ModeNormal
	r.a.mode.mu.Unlock()
	if rows := historyRows(t, r.a, query); len(rows) != 0 {
		t.Fatalf("under SAFE the final was kept as heard context: %+v", rows)
	}
}

const failureIsTheEnginesWord = true

type drainedOutcome struct {
	answered bool
	withheld bool
	delivery string
	failures int
}

func TestAnEngineFailuresQueuedFinalIsJudgedAsTheRulingSays(t *testing.T) {
	type ending struct {
		name string
		end  func(t *testing.T, r *faultRig, id string)
	}
	endings := []ending{
		{"session_end", func(t *testing.T, r *faultRig, id string) {
			r.event(fmt.Sprintf(`{"type":"session_end","session_id":%q,"sequence":1}`, id))
		}},
		{"failure event", func(t *testing.T, r *faultRig, id string) {
			r.event(fmt.Sprintf(`{"type":"failure","session_id":%q,"sequence":1,"reason":"a test's engine failure"}`, id))
		}},
		{"failed snapshot", func(t *testing.T, r *faultRig, id string) {
			r.lifecycle.Store("failed")
			ctx, cancel := context.WithTimeout(r.ctx, instanceBound)
			defer cancel()
			if _, err := r.v.Status(ctx); err != nil {
				t.Fatalf("rig: the status that reports failed: %v", err)
			}
		}},
	}
	outcome := func(t *testing.T, e ending, afterNextOpen bool, n int) drainedOutcome {
		words := fmt.Sprintf("the drained teal words number %d", n)
		query := fmt.Sprintf("teal words number %d", n)
		r, fanned, wakes := wordsRig(t, fmt.Sprintf("id.engine.failure-%d", n))
		first := r.openHearing(t)
		e.end(t, r, first)
		for deadline := time.Now().Add(instanceBound); r.a.voiceHandle(first) != nil; time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("rig: the application still holds session %s after its %s", first, e.name)
			}
		}
		if afterNextOpen {
			r.lifecycle.Store("open")
			if second := r.openHearing(t); second == first {
				t.Fatal("rig: the next open reused the session id")
			}
		}
		r.a.voiceEngineEvent(r.ap, finalRaw(first, 2, words), r.a.fanVoiceEvent)
		for deadline := time.Now().Add(instanceBound); len(wakes()) == 0 && fanned.find("transcript_withheld", 2) == nil; time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("the drained final after %s was neither answered nor withheld (sink: %v)", e.name, fanned.types())
			}
		}
		time.Sleep(200 * time.Millisecond)
		o := drainedOutcome{answered: len(wakes()) == 1, withheld: fanned.find("transcript_withheld", 2) != nil}
		if rows := historyRows(t, r.a, query); len(rows) == 1 {
			o.delivery = rows[0].Delivery
		}
		for _, ev := range sinkEvents(fanned) {
			if ev.Type == "failure" && ev.SessionID == first {
				o.failures++
				if ev.Reason == "" {
					t.Errorf("the failure notice after %s gives no reason: %+v", e.name, ev)
				}
			}
		}
		return o
	}
	n := 0
	for _, afterNextOpen := range []bool{false, true} {
		when := "drained before the next open"
		if afterNextOpen {
			when = "drained after the next open"
		}
		n++
		control := outcome(t, endings[0], afterNextOpen, n)
		if !control.answered || control.withheld || control.delivery != "delivered" || control.failures != 0 {
			t.Fatalf("rig: a session_end's final %s is not delivered and answered: %+v", when, control)
		}
		for _, e := range endings[1:] {
			t.Run(e.name+", "+when, func(t *testing.T) {
				n++
				got := outcome(t, e, afterNextOpen, n)
				want := drainedOutcome{withheld: true, delivery: "withheld"}
				if failureIsTheEnginesWord {
					want = control
				}
				want.failures = 1
				if got != want {
					t.Errorf("the final the engine queued before its %s, %s, came out %+v; the ruling wants %+v (session_end's: %+v)", e.name, when, got, want, control)
				}
			})
		}
	}
}

func TestAFailedSnapshotsNoticeStaysWithItsSessionWhenTheNextOpenComesFirst(t *testing.T) {
	const words, query = "the indigo words before the failed snapshot", "indigo words"
	r, fanned, wakes := wordsRig(t, "id.engine.failure-race")
	first := r.openHearing(t)
	reached, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	saved := voiceEndHeld
	voiceEndHeld = func(h *voiceHandle) {
		if h.id == first {
			once.Do(func() { close(reached) })
			<-release
		}
	}
	t.Cleanup(func() { voiceEndHeld = saved })
	var released bool
	t.Cleanup(func() {
		if !released {
			close(release)
		}
	})
	r.lifecycle.Store("failed")
	ctx, cancel := context.WithTimeout(r.ctx, instanceBound)
	defer cancel()
	if _, err := r.v.Status(ctx); err != nil {
		t.Fatalf("rig: the status that reports failed: %v", err)
	}
	select {
	case <-reached:
	case <-time.After(instanceBound):
		t.Fatal("rig: the first session's end never reached its handling")
	}
	r.lifecycle.Store("open")

	select {
	case <-r.binding(t, first).Released():
	case <-time.After(instanceBound):
		t.Fatalf("rig: session %s's endpoints were never given back after its end", first)
	}
	second := r.openHearing(t)
	if second == first {
		t.Fatal("rig: the next open reused the session id")
	}
	close(release)
	released = true
	for deadline := time.Now().Add(instanceBound); r.a.voiceHandle(first) != nil; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("rig: the application still holds session %s after its end was handled", first)
		}
	}
	r.a.voiceEngineEvent(r.ap, finalRaw(first, 2, words), r.a.fanVoiceEvent)
	for deadline := time.Now().Add(instanceBound); len(wakes()) == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the first session's final was not answered as at an ordinary end (sink: %v)", fanned.types())
		}
	}
	time.Sleep(200 * time.Millisecond)
	var mine, theirs int
	for _, ev := range sinkEvents(fanned) {
		if ev.Type != "failure" {
			continue
		}
		switch ev.SessionID {
		case first:
			mine++
		case second:
			theirs++
		}
	}
	if mine != 1 || theirs != 0 {
		t.Fatalf("THE FAILED SNAPSHOT'S NOTICE WAS LOST OR MISNAMED once the next open came first: %d failure notices for the first session, %d for the second, want 1 and 0 (sink: %v)", mine, theirs, fanned.types())
	}
	if rows := historyRows(t, r.a, query); len(rows) != 1 || rows[0].Delivery != "delivered" || rows[0].Session != first {
		t.Fatalf("the first session's final was not retained once as delivered: %+v", rows)
	}
	if n := fanned.find("transcript_withheld", 2); n != nil && n.SessionID == first {
		t.Fatalf("the first session's final was withheld: %+v", n)
	}
}

func (r *faultRig) binding(t *testing.T, id string) *audio.Binding {
	t.Helper()
	b, ok := r.bindings.Load(id)
	if !ok {
		t.Fatalf("rig: no audio binding was recorded for session %s", id)
	}
	return b.(*audio.Binding)
}

func (r *faultRig) heldUntilItsEnd(t *testing.T, id string) {
	t.Helper()
	select {
	case <-r.binding(t, id).Released():
		t.Fatalf("THE ENDPOINTS OF SESSION %s WERE GIVEN BACK BEFORE ITS INSTANCE ENDED", id)
	default:
	}
}

func (r *faultRig) givenBackAtItsEnd(t *testing.T, id string) {
	t.Helper()
	select {
	case <-r.binding(t, id).Released():
	case <-time.After(instanceBound):
		t.Fatalf("THE ENDPOINTS OF SESSION %s WERE NEVER GIVEN BACK AFTER ITS INSTANCE ENDED", id)
	}
	if again := r.openHearing(t); again == id {
		t.Fatalf("rig: the microphone reopened as the same session %s", id)
	}
}
