package app

import (
	"context"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
)

type wokenWith struct{ role, words string }

func TestAFinalQueuedBeforeItsSessionEndedKeepsTheSessionsAnswerMode(t *testing.T) {
	a := newVoiceApp(t)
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
	h, _ := newTrackedSession(a, "vs-answer-then-ended", true)
	a.noteVoiceOpened(h.id, nil)
	settle := func() {
		t.Helper()
		if left := a.engines.join(5 * time.Second); len(left) != 0 {
			t.Fatalf("heard words still running: %v", left)
		}
	}

	taggedRow := func(seq int64) (role, content string, found bool) {
		t.Helper()
		turnSeq, found, err := a.store.TurnSeqByAnnotation(annotationVoice, voiceRefKey(h.id, seq))
		if err != nil {
			t.Fatal(err)
		}
		if !found {
			return "", "", false
		}
		turn, err := a.store.GetTurnBySeq(turnSeq)
		if err != nil || turn == nil {
			t.Fatalf("the turn tagged with final %d: %+v %v", seq, turn, err)
		}
		return turn.Role, turn.Content, true
	}
	const firstWords, lastWords = "the first amber question", "the last amber question"

	a.voiceEngineEvent(nil, finalRaw(h.id, 1, firstWords), dropEvent)
	settle()
	before := wakes()
	if len(before) != 1 || !strings.Contains(before[0].words, firstWords) || before[0].role == "" {
		t.Fatalf("fixture: a final on the open answer-mode session was not answered with its words: %+v", before)
	}
	firstRole, firstContent, firstRecorded := taggedRow(1)
	if firstRecorded && strings.Contains(firstContent, voiceRoomNote) {
		t.Fatalf("fixture: a final on the open answer-mode session was recorded as room speech: %q", firstContent)
	}

	want := wokenWith{before[0].role, strings.Replace(before[0].words, firstWords, lastWords, 1)}

	a.voiceSessionEnded(h)

	a.voiceEngineEvent(nil, finalRaw(h.id, 2, lastWords), dropEvent)
	settle()
	role, content, recorded := taggedRow(2)
	if recorded && strings.Contains(content, voiceRoomNote) {
		t.Fatalf("the final queued before its answer-mode session ended was recorded as room speech, answered by no one: "+
			"the session's end deleted its answer mode while openedHere still admitted the final, so takeFinal took it as not to be answered: %q", content)
	}

	if recorded {
		wantRole, wantContent := want.role, want.words
		if firstRecorded {
			if !strings.Contains(firstContent, firstWords) {
				t.Fatalf("fixture: the row tagged with final 1 does not hold its words, so it cannot be the template for final 2's: %q", firstContent)
			}
			wantRole, wantContent = firstRole, strings.Replace(firstContent, firstWords, lastWords, 1)
		}
		if role != wantRole || (firstRecorded && content != wantContent) || (!firstRecorded && !strings.Contains(content, wantContent)) {
			t.Fatalf("the final queued before its session ended was recorded, but not as its session's words: role %q content %q, want role %q and %q", role, content, wantRole, wantContent)
		}
	}
	after := wakes()
	switch {
	case len(after) > 2:
		t.Fatalf("the final queued before its session ended woke the model more than once: %+v", after)
	case len(after) == 2:

		if after[1] != want {
			t.Fatalf("the model was woken after the session's end, but not with its queued final's words under the session's attribution: got %+v, want %+v", after[1], want)
		}
	case recorded:

	default:
		t.Fatalf("the final queued before its answer-mode session ended was neither answered nor recorded (wakes=%+v)", after)
	}
}

func TestAHeldFinalQueuedBeforeItsSessionEndedIsRetainedAsWithheld(t *testing.T) {
	a := newVoiceApp(t)
	a.cfg.Speech.Speakers = SpeakerPolicyConfig{Mode: "only", UIDs: []string{"quinn"}, Revision: 4}
	var wakes atomic.Int32
	stubWake(t, func() (string, error) { wakes.Add(1); return "a reply", nil })
	page, fanned := &pageLog{}, &pageLog{}
	a.voiceEventSink = fanned.enqueue
	h, _ := newTrackedSession(a, "vs-held-then-ended", true)
	a.noteVoiceOpened(h.id, nil)

	a.voiceEngineEvent(nil, finalRaw(h.id, 1, "the first violet remark"), page.enqueue)
	a.voiceSessionEnded(h)
	before := historyRows(t, a, "first violet")
	if len(before) != 1 || before[0].Delivery != "withheld" || before[0].Final != 1 || before[0].Session != h.id || before[0].Text != "the first violet remark" {
		t.Fatalf("fixture: the session's end did not retain the final it was holding as withheld: %+v", before)
	}

	a.voiceEngineEvent(nil, finalRaw(h.id, 2, "the last violet remark"), page.enqueue)
	if left := a.engines.join(5 * time.Second); len(left) != 0 {
		t.Fatalf("heard words still running: %v", left)
	}
	after := historyRows(t, a, "last violet")
	if len(after) != 1 || after[0].Delivery != before[0].Delivery || after[0].Final != 2 || after[0].Session != h.id || after[0].Text != "the last violet remark" || after[0].Truncated {
		t.Fatalf("the held final queued before its session ended was only announced as withheld, not retained as withheld words are: "+
			"with the session's handle gone, holdForSpeaker emitted the notice without retainHeard: %+v", after)
	}
	if fanned.find("transcript_withheld", 2) == nil {
		t.Fatalf("the withheld final was not reported: %v", fanned.types())
	}

	for name, sink := range map[string]*pageLog{"page": page, "broadcast": fanned} {
		if sink.find("transcript_final", 2) != nil {
			t.Fatalf("a withheld final was sent as a transcript_final on the %s sink: %v", name, sink.types())
		}
		for _, ev := range sinkEvents(sink) {
			if field, ok := carriesText(reflect.ValueOf(ev), "last violet"); ok {
				t.Fatalf("withheld words reached the %s sink in %s of a %s event: %+v", name, field, ev.Type, ev)
			}
		}
	}
	if wakes.Load() != 0 {
		t.Fatalf("withheld words reached the model: wakes=%d", wakes.Load())
	}
	_, found, err := a.store.TurnSeqByAnnotation(annotationVoice, voiceRefKey(h.id, 2))
	if err != nil {
		t.Fatal(err)
	}
	if found {
		t.Fatal("the withheld final became a turn")
	}
	turns, err := a.store.RecentTurns(50)
	if err != nil {
		t.Fatal(err)
	}
	for _, turn := range turns {
		if strings.Contains(turn.Content, "last violet") {
			t.Fatalf("withheld words were recorded in a turn: %+v", turn)
		}
	}
}

type heldFinalFixture struct {
	a            *App
	h            *voiceHandle
	page, fanned *pageLog
	wakes        *atomic.Int32
}

func newHeldFinalFixture(t *testing.T, id string) heldFinalFixture {
	t.Helper()
	a := newVoiceApp(t)
	a.cfg.Speech.Speakers = SpeakerPolicyConfig{Mode: "only", UIDs: []string{"quinn"}, Revision: 5}
	wakes := &atomic.Int32{}
	stubWake(t, func() (string, error) { wakes.Add(1); return "a reply", nil })
	page, fanned := &pageLog{}, &pageLog{}
	a.voiceEventSink = fanned.enqueue
	tracked, _ := newTrackedSession(a, id, true)
	a.noteVoiceOpened(tracked.id, nil)

	h := a.voiceHandle(tracked.id)
	if h == nil || h.inputDone.Load() {
		t.Fatal("fixture: the session is not live with its input open")
	}
	return heldFinalFixture{a: a, h: h, page: page, fanned: fanned, wakes: wakes}
}

func (x heldFinalFixture) admit(t *testing.T, seq int64, words string) {
	t.Helper()
	a, h := x.a, x.h
	s := &voiceStep{ev: decodeVoiceFrame(finalRaw(h.id, seq, words)), enqueue: x.page.enqueue}
	s.pol = a.speakerPolicyNow()
	s.ve, s.shown = a.voicePageEvent(s.ev, false)
	s.hold = a.holdsForSpeaker(s)
	if !s.hold {
		t.Fatal("fixture: the restricted policy does not hold the final")
	}
	heard := heardUtterance{Source: s.source(), Text: words, Answer: true, SessionID: h.id, Sequence: seq, Operator: true}
	heard.trace = newVoiceTurnTrace(h.id, seq, stageFinal)
	a.holdOn(s, heard, h)
}

func (x heldFinalFixture) held() int {
	x.h.heldMu.Lock()
	defer x.h.heldMu.Unlock()
	return len(x.h.held)
}

func (x heldFinalFixture) settled(t *testing.T) {
	t.Helper()
	drained := make(chan struct{})
	go func() { x.h.work.Wait(); close(drained) }()
	select {
	case <-drained:
	case <-time.After(2 * time.Second):
		t.Fatal("the ended session still counts work for the final: Finish would wait on it")
	}
}

func (x heldFinalFixture) withheldOnce(t *testing.T, seq int64, words, query, reason string) {
	t.Helper()
	a, h := x.a, x.h
	rows := historyRows(t, a, query)
	if len(rows) != 1 || rows[0].Delivery != "withheld" || rows[0].Final != seq || rows[0].Session != h.id || rows[0].Text != words || rows[0].Reason != reason {
		t.Fatalf("the final was not retained once as withheld, with the reason %q: %+v", reason, rows)
	}
	var notices int
	for _, ev := range sinkEvents(x.fanned) {
		if ev.Type == "transcript_withheld" && ev.Sequence == seq {
			notices++
		}
	}
	if notices != 1 {
		t.Fatalf("the withheld final was announced %d times, want once: %v", notices, x.fanned.types())
	}
	for name, sink := range map[string]*pageLog{"page": x.page, "broadcast": x.fanned} {
		if sink.find("transcript_final", seq) != nil {
			t.Fatalf("a withheld final was sent as a transcript_final on the %s sink: %v", name, sink.types())
		}
		for _, ev := range sinkEvents(sink) {
			if field, ok := carriesText(reflect.ValueOf(ev), query); ok {
				t.Fatalf("withheld words reached the %s sink in %s of a %s event: %+v", name, field, ev.Type, ev)
			}
		}
	}
	if x.wakes.Load() != 0 {
		t.Fatalf("withheld words reached the model: wakes=%d", x.wakes.Load())
	}
	_, found, err := a.store.TurnSeqByAnnotation(annotationVoice, voiceRefKey(h.id, seq))
	if err != nil {
		t.Fatal(err)
	}
	if found {
		t.Fatal("the withheld final became a turn")
	}
	turns, err := a.store.RecentTurns(50)
	if err != nil {
		t.Fatal(err)
	}
	for _, turn := range turns {
		if strings.Contains(turn.Content, query) {
			t.Fatalf("withheld words were recorded in a turn: %+v", turn)
		}
	}
}

func TestAHeldFinalAdmittedAsItsSessionEndsIsRetainedAsWithheldAndHoldsNothing(t *testing.T) {
	x := newHeldFinalFixture(t, "vs-held-as-it-ended")
	const words = "the crossing indigo remark"
	x.a.voiceSessionEnded(x.h)
	x.admit(t, 3, words)

	if n := x.held(); n != 0 {
		t.Fatalf("the final was held on a session that had ended: it holds %d finals, each with a decision timer and work nothing else settles", n)
	}
	x.settled(t)
	x.withheldOnce(t, 3, words, "crossing indigo", "no session to hold the words for a decision")
}

func TestAHeldFinalAdmittedBeforeItsSessionEndsIsCollectedByTheEnd(t *testing.T) {
	x := newHeldFinalFixture(t, "vs-held-then-it-ended")
	const words = "the waiting saffron remark"
	x.admit(t, 4, words)
	x.h.heldMu.Lock()
	f := x.h.held[4]
	x.h.heldMu.Unlock()
	if f == nil || f.timer == nil {
		t.Fatal("fixture: the final on the live session was not held with a decision timer")
	}
	x.a.voiceSessionEnded(x.h)
	if n := x.held(); n != 0 {
		t.Fatalf("the session's end left %d finals held", n)
	}

	if f.timer.Stop() {
		t.Fatal("the session's end left the held final's decision timer running")
	}
	x.settled(t)
	x.withheldOnce(t, 4, words, "waiting saffron", "the session ended before the speaker was decided")
}

func sinkEvents(l *pageLog) []dashboard.VoiceEvent {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]dashboard.VoiceEvent(nil), l.evs...)
}

func carriesText(v reflect.Value, text string) (string, bool) {
	switch v.Kind() {
	case reflect.String:
		return "", strings.Contains(v.String(), text)
	case reflect.Pointer, reflect.Interface:
		if v.IsNil() {
			return "", false
		}
		return carriesText(v.Elem(), text)
	case reflect.Slice, reflect.Array:
		if v.Type().Elem().Kind() == reflect.Uint8 {
			b := make([]byte, v.Len())
			for i := range b {
				b[i] = byte(v.Index(i).Uint())
			}
			return "", strings.Contains(string(b), text)
		}
		for i := 0; i < v.Len(); i++ {
			if where, ok := carriesText(v.Index(i), text); ok {
				return "[" + where + "]", true
			}
		}
	case reflect.Map:
		for it := v.MapRange(); it.Next(); {
			if _, ok := carriesText(it.Key(), text); ok {
				return "a map key", true
			}
			if where, ok := carriesText(it.Value(), text); ok {
				return "a map value" + where, true
			}
		}
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if where, ok := carriesText(v.Field(i), text); ok {
				return v.Type().Field(i).Name + where, true
			}
		}
	}
	return "", false
}
