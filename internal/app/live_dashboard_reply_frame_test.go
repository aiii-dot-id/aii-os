package app

import (
	"encoding/json"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
)

func TestTheWiringCheckReadsTheReplyNotTheThinkingMarker(t *testing.T) {
	const words, session = "The first reply is visible without a restart.", "wired-session"

	wire := func(t *testing.T, msgs ...dashboard.ServerMessage) []dashboard.ServerMessage {
		t.Helper()
		out := make([]dashboard.ServerMessage, len(msgs))
		for i, m := range msgs {
			data, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(data, &out[i]); err != nil {
				t.Fatal(err)
			}
		}
		return out
	}

	read := func(frames []dashboard.ServerMessage) *dashboard.ServerMessage {
		for i := range frames {
			if isTurnReply(&frames[i]) {
				return &frames[i]
			}
		}
		return nil
	}
	status := dashboard.ServerMessage{Type: "status"}
	thinking := dashboard.ServerMessage{Type: "response", Message: "", Stream: true}
	reply := func(ref *dashboard.VoiceReplyRef, words string, done bool) dashboard.ServerMessage {

		return dashboard.ServerMessage{Type: "response", Message: words, Role: "identity", Done: done, VoiceReply: ref}
	}
	textOnly := &dashboard.VoiceReplyRef{SessionID: session, Route: "plugin", TextOnly: true}

	t.Run("the reply after the marker is the one read", func(t *testing.T) {
		m := read(wire(t, status, thinking, reply(textOnly, words, true)))
		if m == nil || !shownTextOnly(m, words, session) {
			t.Fatalf("the reply after the thinking marker was not the frame read: %+v", m)
		}
	})

	t.Run("a marker with no reply after it is no reply", func(t *testing.T) {
		if m := read(wire(t, status, thinking)); m != nil {
			t.Fatalf("the thinking marker was read as the reply: %+v", m)
		}
	})

	t.Run("a reply that is not the one shown text-only is refused", func(t *testing.T) {
		for _, c := range []struct {
			name  string
			frame dashboard.ServerMessage
		}{
			{"no speech disposition", reply(nil, words, true)},
			{"spoken, not text-only", reply(&dashboard.VoiceReplyRef{SessionID: session, Route: "plugin"}, words, true)},
			{"another session", reply(&dashboard.VoiceReplyRef{SessionID: "another-session", Route: "plugin", TextOnly: true}, words, true)},
			{"other words", reply(textOnly, "Something else.", true)},
			{"not finished", reply(textOnly, words, false)},
		} {
			m := read(wire(t, status, thinking, c.frame))
			if m == nil {
				t.Fatalf("%s: a malformed reply was skipped instead of read and refused", c.name)
			}
			if shownTextOnly(m, words, session) {
				t.Errorf("%s: a malformed reply passed as the one shown text-only: %+v", c.name, m)
			}
		}
	})
}
