package app

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/identity"
	"github.com/aiii-dot-id/aii-os/internal/ring"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func TestWordsHeardAfterAHostFaultAreWithheldNotAnswered(t *testing.T) {

	const settleBound, graceBound = 5 * time.Second, 200 * time.Millisecond
	const words = "the untrusted cobalt question"
	const query = "untrusted cobalt"

	r := newFaultRig(t, "id.engine.words")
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
	wakes := func() []wokenWith {
		mu.Lock()
		defer mu.Unlock()
		return append([]wokenWith(nil), woken...)
	}
	saved := voiceWake
	voiceWake = func(_ *App, _ context.Context, role, words string) (string, error) {
		mu.Lock()
		woken = append(woken, wokenWith{role, words})
		mu.Unlock()
		return "a reply", nil
	}
	t.Cleanup(func() { voiceWake = saved })

	id := r.openHearing(t)
	h := r.a.voiceHandle(id)
	if h == nil || h.b == nil || !h.b.HasInput() || !r.a.sessionAnswers(id) {
		t.Fatalf("rig: a conversation session with a microphone is open and answered (held %v, input %v, answers %v)",
			h != nil, h != nil && h.b != nil && h.b.HasInput(), r.a.sessionAnswers(id))
	}
	if r.a.speakerPolicyNow().restricted() {
		t.Fatal("rig: the speaker policy is unrestricted, so nothing holds the final for its speaker")
	}

	r.event(`{"type":"synthesis_start","synthesis_id":"syn-unowned","output_stream":7,"sequence":1}`)
	select {
	case <-h.Done():
	case <-time.After(settleBound):
		t.Fatalf("rig: the fault never reached the session's Done within %s (faulted %v: %q)", settleBound, r.v.Faulted(), r.v.FaultReason())
	}
	if !r.v.Faulted() || !r.v.IsOpen() {
		t.Fatalf("rig: the session is faulted by the host (%v) and still open at the engine (%v)", r.v.Faulted(), r.v.IsOpen())
	}

	r.event(fmt.Sprintf(`{"type":"transcript_final","session_id":%q,"sequence":2,"text":%q}`, id, words))
	deadline := time.Now().Add(settleBound)
	for len(wakes()) == 0 && fanned.find("transcript_withheld", 2) == nil {
		if time.Now().After(deadline) {
			t.Fatalf("the final heard after the host's fault was neither answered nor withheld within %s (sink: %v)", settleBound, fanned.types())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if w := wakes(); len(w) != 0 {
		t.Fatalf("WORDS OF AN UNTRUSTED SESSION WERE ANSWERED: the final heard on session %s after the host faulted it (%s) woke the model as the operator's words: %+v",
			id, r.v.FaultReason(), w)
	}
	rows := historyRows(t, r.a, query)
	if len(rows) != 1 || rows[0].Delivery != "withheld" || rows[0].Final != 2 || rows[0].Session != id || rows[0].Text != words || rows[0].Reason == "" {
		t.Fatalf("the final heard after the host's fault was not retained once as withheld, with a reason: %+v", rows)
	}
	var notices int
	for _, ev := range sinkEvents(fanned) {
		if ev.Type == "transcript_withheld" && ev.Sequence == 2 {
			notices++
			if ev.Reason == "" {
				t.Fatalf("the withheld notice gives no reason: %+v", ev)
			}
		}
	}
	if notices != 1 {
		t.Fatalf("the withheld final was announced %d times, want once: %v", notices, fanned.types())
	}
	if fanned.find("transcript_final", 2) != nil {
		t.Fatalf("the final heard after the host's fault was sent to the pages as a transcript_final: %v", fanned.types())
	}
	for _, ev := range sinkEvents(fanned) {
		if field, ok := carriesText(reflect.ValueOf(ev), query); ok {
			t.Fatalf("the withheld words reached the pages in %s of a %s event: %+v", field, ev.Type, ev)
		}
	}
	for graceEnd := time.Now().Add(graceBound); len(wakes()) == 0 && time.Now().Before(graceEnd); {
		time.Sleep(5 * time.Millisecond)
	}
	if w := wakes(); len(w) != 0 {
		t.Fatalf("the withheld final still woke the model after its notice: %+v", w)
	}
	if _, found, err := st.TurnSeqByAnnotation(annotationVoice, voiceRefKey(id, 2)); err != nil || found {
		t.Fatalf("the withheld final became a turn (found %v, %v)", found, err)
	}
	turns, err := st.RecentTurns(50)
	if err != nil {
		t.Fatal(err)
	}
	for _, turn := range turns {
		if strings.Contains(turn.Content, query) {
			t.Fatalf("the withheld words were recorded in a turn: %+v", turn)
		}
	}
}

func (r *faultRig) openHearing(t *testing.T) string {
	t.Helper()
	chooseSpeech(r.a, r.ap.ID, r.ap.ID)
	ctx, cancel := context.WithTimeout(r.ctx, 5*time.Second)
	defer cancel()
	sess, err := r.a.OpenVoiceSession(ctx, "mic", "spk", "conversation", nil)
	if err != nil {
		t.Fatalf("rig: the open with a microphone: %v", err)
	}
	return sess.ID()
}
