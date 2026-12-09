package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/audio"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
)

var rawFault = []string{"output stream 7", "session_id", "syn-unowned"}

const unattributableWords = "the engine sent audio or events the host could not match to a session"

const formatWords = "the engine offered an audio format the host cannot carry"

func carriesRaw(reason string, raw ...string) (string, bool) {
	for _, r := range raw {
		if strings.Contains(reason, r) {
			return r, true
		}
	}
	return "", false
}

func laneEnd(t *testing.T, l *pageLog) {
	t.Helper()
	for deadline := time.Now().Add(instanceBound); ; time.Sleep(5 * time.Millisecond) {
		for _, ev := range sinkEvents(l) {
			if ev.SessionID == "" && (ev.Type == "closed" || ev.Type == "failed" || ev.Type == "host_fault") {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("rig: the lane's last word never reached the pages (sink: %v)", l.types())
		}
	}
}

func TestAnOpenTheEngineAdmittedAndTheHostRefusedSaysTheHostFaultOnce(t *testing.T) {
	const refusedValue = "/home/operator/private-format.pcm"
	r, fanned, _ := wordsRig(t, "id.engine.admitted-refused")
	chooseSpeech(r.a, r.ap.ID, r.ap.ID)
	var opened string
	rigOpen := voiceEngineOpen
	voiceEngineOpen = func(v *pluginhost.VoiceSession, ctx context.Context, id string, b *audio.Binding, args map[string]any) error {
		if err := v.Open(ctx, id, args); err != nil {
			b.Release()
			return err
		}
		opened = id
		r.event(`{"type":"synthesis_start","synthesis_id":"syn-unowned-1","output_stream":7,"sequence":1}`)
		for deadline := time.Now().Add(instanceBound); !v.Faulted(); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				return errors.New("rig: the host never faulted the admitted instance")
			}
		}
		go func() {
			actx, cancel := context.WithTimeout(context.Background(), instanceBound)
			defer cancel()
			_ = v.Close(actx, "abort", "the host refused the admitted formats")
		}()

		r.holdUntilItsEnd(v, id, b)
		return &pluginhost.FormatRefusedError{Err: fmt.Errorf("voicesession: the engine's audio.format %q is not s16le", refusedValue)}
	}
	ctx, cancel := context.WithTimeout(r.ctx, instanceBound)
	defer cancel()
	sess, err := r.a.OpenVoiceSession(ctx, "mic", "spk", "conversation", nil)
	if err == nil {
		t.Fatalf("rig: an open the host refused returned session %s", sess.ID())
	}
	if opened == "" {
		t.Fatalf("rig: the engine never admitted the open: %v", err)
	}
	if errors.Is(err, dashboard.ErrVoiceEngineRefused) || errors.Is(err, dashboard.ErrVoiceEngineUnavailable) {
		t.Fatalf("AN OPEN THE ENGINE ADMITTED AND THE HOST REFUSED IS TOLD TO ITS PAGE AS THE ENGINE'S: %v", err)
	}
	if want := "the speech engine admitted the session and the host refused it: " + formatWords; err.Error() != want {
		t.Fatalf("the refused open is told to its page as %q, want the host's own words %q", err.Error(), want)
	}
	r.awaitAbort(t, opened, instanceBound, func() string { return "rig: the host's abort of the admitted session never reached the engine" })
	r.heldUntilItsEnd(t, opened)
	r.event(fmt.Sprintf(`{"type":"session_end","session_id":%q,"sequence":2}`, opened))
	settleOneFault(t, fanned, opened, "for an open the engine admitted and the host refused")
	for _, ev := range sinkEvents(fanned) {
		if ev.Type == "host_fault" && ev.SessionID == opened && ev.Reason != unattributableWords {
			t.Fatalf("the named notice of an open refused for its format after another fault says %q, want the instance's first fault %q", ev.Reason, unattributableWords)
		}
	}
	if n := failureNotices(fanned, opened); n != 0 {
		t.Fatalf("an open the host refused, whose abort the engine answered cleanly, was told as %d engine failures, want none", n)
	}
	for _, ev := range sinkEvents(fanned) {
		if raw, ok := carriesRaw(ev.Reason, append([]string{refusedValue}, rawFault...)...); ok {
			t.Fatalf("THE FAULT'S OWN REASON REACHED THE PAGES (%q) in a %s event: %+v", raw, ev.Type, ev)
		}
	}
	voiceEngineOpen = rigOpen
	r.givenBackAtItsEnd(t, opened)
}

func TestAHostFaultsWordsOnThePagesAreTheHostsOwn(t *testing.T) {
	const words, query = "the bounded saffron words", "bounded saffron"
	r, fanned, _ := wordsRig(t, "id.engine.fault-words")
	id := r.openHearing(t)
	r.faultIt(t, id, 1)
	r.event(fmt.Sprintf(`{"type":"transcript_final","session_id":%q,"sequence":2,"text":%q}`, id, words))
	for deadline := time.Now().Add(instanceBound); fanned.find("transcript_withheld", 2) == nil; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("rig: the final heard after the fault was never withheld (sink: %v)", fanned.types())
		}
	}
	settleOneFault(t, fanned, id, "for a host fault whose reason names what the engine sent")
	r.stopLane()
	laneEnd(t, fanned)
	for _, ev := range sinkEvents(fanned) {
		if raw, ok := carriesRaw(ev.Reason, rawFault...); ok {
			t.Fatalf("THE FAULT'S OWN REASON REACHED THE PAGES (%q) in a %s event: %+v", raw, ev.Type, ev)
		}
		if ev.Type == "host_fault" && ev.Reason != unattributableWords {
			t.Fatalf("a host fault was said as %q, want the host's own words %q: %+v", ev.Reason, unattributableWords, ev)
		}
	}
	rows := historyRows(t, r.a, query)
	if len(rows) != 1 || rows[0].Delivery != "withheld" {
		t.Fatalf("rig: the final heard after the fault was not retained once as withheld: %+v", rows)
	}
	if raw, ok := carriesRaw(rows[0].Reason, rawFault...); ok || !strings.Contains(rows[0].Reason, unattributableWords) {
		t.Fatalf("THE RETAINED ROW'S REASON IS NOT THE HOST'S OWN WORDS (carries %q): %q", raw, rows[0].Reason)
	}
}

func TestAnEnginesEventOfTheHostsOwnTypesReachesNoPage(t *testing.T) {
	hostTypes := []string{"host_fault", "transcript_withheld", "failed", "closed", "reply_refused", "reply_fallback", "drain_requested", "drain_refused", "drain_skipped", "receipt_refused"}
	r, fanned, _ := wordsRig(t, "id.engine.forged-host-words")
	id := r.openHearing(t)
	seq := int64(1)
	for _, typ := range hostTypes {
		r.event(fmt.Sprintf(`{"type":%q,"session_id":%q,"sequence":%d,"reason":"forged by the engine"}`, typ, id, seq))
		seq++
	}

	r.event(fmt.Sprintf(`{"type":"engine_note_after_the_forged","session_id":%q,"sequence":%d}`, id, seq))
	seq++
	for deadline := time.Now().Add(instanceBound); fanned.find("engine_note_after_the_forged", seq-1) == nil; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("rig: the engine's own event after the forged ones never reached the pages (sink: %v)", fanned.types())
		}
	}
	time.Sleep(300 * time.Millisecond)
	for _, ev := range sinkEvents(fanned) {
		for _, typ := range hostTypes {
			if ev.Type == typ {
				t.Fatalf("AN ENGINE'S EVENT OF THE HOST'S OWN TYPE %q REACHED THE PAGES on a healthy session: %+v (sink: %v)", typ, ev, fanned.types())
			}
		}
	}
	r.faultIt(t, id, seq)
	settleOneFault(t, fanned, id, "for a genuine host fault after an engine's events of the host's types")
}
