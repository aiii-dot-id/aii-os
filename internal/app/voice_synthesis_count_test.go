package app

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/audio"
	"github.com/aiii-dot-id/aii-os/internal/broker"
)

func TestOneProviderReplyHasOneVoiceSubmissionPerTurn(t *testing.T) {
	const reply = "Fixture reply for the voice receipt."
	var requests atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodPost {
			_, _ = io.WriteString(w, `{"data":[]}`)
			return
		}
		requests.Add(1)
		_, _ = io.WriteString(w, textReply(reply))
	}))
	defer provider.Close()
	a, _ := liveIdentity(t, t.TempDir(), provider.URL)
	defer stopApp(t, a)
	a.publishVoiceMode(VoiceModeConfig{Listen: listenInteractive, Speak: speakOn, Revision: 1})
	add := func(id string, b *audio.Binding) (*voiceHandle, *fakeEngineSession) {
		driver := &fakeEngineSession{current: id}
		h := &voiceHandle{id: id, v: driver, b: b, done: make(chan struct{}), drained: make(chan struct{})}
		h.hush = func(why string) { a.hushFallback(h, why) }
		a.voiceSessions.Store(id, h)
		a.voiceModes.Store(id, b.HasInput())
		return h, driver
	}
	hear, in := add("fixture-heard", &audio.Binding{InputHandle: "fixture-input", Source: &liveSource{f: mono16k}, Contained: true})
	out, speaker := add("fixture-speaker", &audio.Binding{Contained: true})
	defer func() {
		for _, h := range []*voiceHandle{hear, out} {
			a.voiceSessions.Delete(h.id)
			a.voiceModes.Delete(h.id)
		}
	}()
	identifyTheOperator(t, a, hear.id, 1, 2)
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	assertParticipant := func(text string) {
		t.Helper()
		turns, err := a.store.RecentTurns(20)
		if err != nil {
			t.Fatal(err)
		}
		var found int
		for _, turn := range turns {
			if strings.Contains(turn.Content, text) {
				if turn.Role != roleParticipant {
					t.Fatalf("words recorded as %s: %s", turn.Role, text)
				}
				found++
			}
		}
		if found != 1 {
			t.Fatalf("found %d participant entries for %q", found, text)
		}
	}
	for _, step := range []string{"typed", "spoken-1", "spoken-2", "push-to-talk", "participant"} {
		beforeIn, beforeOut, beforeReq := len(in.synthed()), len(speaker.synthed()), requests.Load()
		if b := a.typedReplyVoice(); b == nil || b.session != out.id {
			t.Fatal("fixture output lane not eligible")
		}
		switch step {
		case "typed":
			result, err := a.handleMessage(ctx, "typed receipt")
			if err != nil || result != reply {
				t.Fatalf("typed reply %q %v", result, err)
			}
		case "participant":

			a.voiceEngineEvent(nil, finalRaw(hear.id, 3, "unidentified fixture speaker"), dropEvent)
			if left := a.engines.join(5 * time.Second); len(left) != 0 {
				t.Fatalf("unsettled heard work: %v", left)
			}
			assertParticipant("unidentified fixture speaker")
		case "push-to-talk":
			if err := a.observeVoice(ctx, heardUtterance{Source: "fixture-ptt", Operator: true, Answer: true, Text: "ptt receipt"}); err != nil {
				t.Fatal(err)
			}
		default:
			seq := int64(1)
			if step == "spoken-2" {
				seq = 2
			}
			u := heardUtterance{Source: "fixture-mic", Text: "spoken receipt", Operator: true, Answer: true, SessionID: hear.id, Sequence: seq, Gen: hear.gen.Load()}
			if !a.identifiedAsTheOperator(u) {
				t.Fatal("fixture operator identification absent")
			}
			if err := a.observeVoice(ctx, u); err != nil {
				t.Fatal(err)
			}
		}
		actualIn, actualOut := in.synthed()[beforeIn:], speaker.synthed()[beforeOut:]
		count := len(actualIn) + len(actualOut)
		t.Logf("%s: provider_requests=%d engine_submissions=%d heard[%s]=%q output[%s]=%q", step, requests.Load()-beforeReq, count, hear.id, actualIn, out.id, actualOut)
		if requests.Load()-beforeReq != 1 {
			t.Errorf("%s did not produce exactly one provider answer", step)
		}
		for _, row := range append(append([]string(nil), actualIn...), actualOut...) {
			id, text, ok := strings.Cut(row, "|")
			if !ok || id == "" || text != reply {
				t.Errorf("%s returned wrong submitted id/text: %q", step, row)
			}
		}
		wantHeard := step == "spoken-1" || step == "spoken-2" || step == "participant"
		if count == 1 && wantHeard != (len(actualIn) == 1) {
			t.Errorf("%s: reply submitted to the wrong session", step)
		}
		if count != 1 {
			t.Errorf("%s: one provider reply reached the engine %d times", step, count)
		}
	}
	beforeIn, beforeOut, beforeReq := len(in.synthed()), len(speaker.synthed()), requests.Load()
	const passive = "passive fixture microphone observation"
	if err := (voiceObserver{a: a}).Observe(broker.VoiceObservation{PluginID: "test.microphone", Text: passive}); err != nil {
		t.Fatal(err)
	}
	assertParticipant(passive)
	if requests.Load() != beforeReq || len(in.synthed()) != beforeIn || len(speaker.synthed()) != beforeOut {
		t.Fatal("passive observation requested or spoke an answer")
	}

}
