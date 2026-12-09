package app

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/audio"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
)

type retireLog struct {
	mu  sync.Mutex
	ids []string
}

func (l *retireLog) note(id string) {
	l.mu.Lock()
	l.ids = append(l.ids, id)
	l.mu.Unlock()
}

func (l *retireLog) count(id string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, x := range l.ids {
		if x == id {
			n++
		}
	}
	return n
}

func (l *retireLog) await(t *testing.T, id, what string) {
	t.Helper()
	for deadline := time.Now().Add(instanceBound); l.count(id) == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%s: session %s was never retired", what, id)
		}
	}
}

func TestEachSessionIsRetiredAtItsOwnEndWhileItsEngineServesTheNext(t *testing.T) {
	r, _, _ := wordsRig(t, "id.engine.retire-two")
	retired := &retireLog{}
	r.a.voiceRetiredSink = retired.note
	first := r.openHearing(t)
	r.endIt(t, first, 1)
	retired.await(t, first, "the first session's end")
	second := r.openHearing(t)
	if r.a.voiceHandle(second) == nil || !r.ap.Voice.Load().Alive() {
		t.Fatal("rig: the second session or its engine is not live")
	}
	if n := retired.count(second); n != 0 {
		t.Fatalf("the live second session was retired %d times while its engine served it", n)
	}
	r.endIt(t, second, 2)
	retired.await(t, second, "the second session's end")
	if n := retired.count(first); n != 1 {
		t.Fatalf("the first session was retired %d times, want once", n)
	}
}

func TestASessionIsRetiredOnlyAfterItsNoticeHasReachedThePages(t *testing.T) {
	r, fanned, _ := wordsRig(t, "id.engine.retire-after-send")
	retired := &retireLog{}
	r.a.voiceRetiredSink = retired.note

	reached, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	r.a.voiceEventSink = func(ev dashboard.VoiceEvent) {
		if ev.SessionID != "" && ev.Type == "host_fault" {
			once.Do(func() { close(reached) })
			select {
			case <-release:
			case <-time.After(instanceBound):
			}
		}
		fanned.enqueue(ev)
	}
	id := r.openHearing(t)
	r.faultIt(t, id, 1)
	select {
	case <-reached:
	case <-time.After(instanceBound):
		t.Fatal("rig: the host fault's send never started")
	}
	r.endIt(t, id, 2)

	time.Sleep(300 * time.Millisecond)
	if n := retired.count(id); n != 0 {
		t.Fatalf("the session was retired %d times while its host fault was still on its way to the pages", n)
	}
	close(release)
	retired.await(t, id, "the session after its host fault was handed over")
	if n := retired.count(id); n != 1 {
		t.Fatalf("the session was retired %d times, want once", n)
	}
}

func TestAnOpenSaysItsIdFirstAndAnOpenRefusedBeforeAWatcherIsRetiredAtOnce(t *testing.T) {
	r, _, _ := wordsRig(t, "id.engine.retire-refused")
	retired := &retireLog{}
	r.a.voiceRetiredSink = retired.note
	chooseSpeech(r.a, r.ap.ID, r.ap.ID)
	var said []string
	var sayMu sync.Mutex
	note := func(id string) { sayMu.Lock(); said = append(said, id); sayMu.Unlock() }
	saidNow := func() []string { sayMu.Lock(); defer sayMu.Unlock(); return append([]string(nil), said...) }

	var atEngine []string
	saved := voiceEngineOpen
	voiceEngineOpen = func(v *pluginhost.VoiceSession, ctx context.Context, id string, b *audio.Binding, args map[string]any) error {
		atEngine = saidNow()
		return saved(v, ctx, id, b, args)
	}
	t.Cleanup(func() { voiceEngineOpen = saved })
	ctx, cancel := context.WithTimeout(dashboard.WithVoiceOpening(r.ctx, note), instanceBound)
	defer cancel()
	sess, err := r.a.OpenVoiceSession(ctx, "mic", "spk", "conversation", nil)
	if err != nil {
		t.Fatalf("rig: the open: %v", err)
	}
	if len(atEngine) != 1 || atEngine[0] != sess.ID() {
		t.Fatalf("the engine was asked for session %s before its id was said to the page (said then: %v)", sess.ID(), atEngine)
	}
	r.endIt(t, sess.ID(), 1)

	before := len(saidNow())
	ctx2, cancel2 := context.WithTimeout(dashboard.WithVoiceOpening(r.ctx, note), instanceBound)
	defer cancel2()
	if _, err := r.a.OpenVoiceSession(ctx2, "mic", "no-such-speaker", "conversation", nil); err == nil {
		t.Fatal("rig: an open naming no speaker the plane holds was not refused")
	}
	now := saidNow()
	if len(now) != before+1 {
		t.Fatalf("the refused open said %d ids, want one", len(now)-before)
	}
	if n := retired.count(now[before]); n != 1 {
		t.Fatalf("an open refused before any watcher was retired %d times on its return, want once", n)
	}
}
