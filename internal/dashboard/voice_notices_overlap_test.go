package dashboard

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestAHostFaultInFlightWhenItsRefusalLandsIsNotToldAgain(t *testing.T) {
	const fault = "the engine offered an audio format the host cannot carry"
	for _, c := range []struct {
		name, refusal string
		lost          bool
		want          int
	}{
		{"refusal_in_the_same_words", fault, false, 0},
		{"refusal_in_other_words", "the audio connection to the engine broke", false, 1},
		{"refusal_lost", fault, true, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newNoticeRig(t)
			a := r.page()
			held := &writePlan{reached: make(chan struct{}), release: make(chan bool, 1)}
			faultSaid, opened := make(chan struct{}), make(chan string, 1)
			r.mu.Lock()
			r.openErr = errors.New("the speech engine admitted the session and the host refused it: " + c.refusal)
			r.inOpen = func(_ context.Context, sid string) {
				r.plan(a, "host_fault", held)
				go func() {
					r.s.BroadcastVoiceEvent(VoiceEvent{SessionID: sid, Type: "host_fault", Reason: fault})
					close(faultSaid)
				}()
				select {
				case <-held.reached:
				case <-time.After(noticeBound):
				}
				if c.lost {
					a.srv.CloseNow()
				}
				opened <- sid
			}
			r.mu.Unlock()
			sendMsg(t, a.conn, ClientMessage{Type: "voice_session", Voice: &VoiceRequest{Action: "open", Mode: voiceOutputMode, Rate: 48000, Channels: 1}})
			var id string
			select {
			case id = <-opened:
			case <-time.After(noticeBound):
				t.Fatal("rig: the open never said its id")
			}
			select {
			case <-held.reached:
			default:
				t.Fatal("rig: the host fault's write to the asking page was never held")
			}
			if c.lost {
				for deadline := time.Now().Add(noticeBound); r.s.client(a.srv) != nil; time.Sleep(2 * time.Millisecond) {
					if time.Now().After(deadline) {
						t.Fatal("rig: the server never let the asking page go")
					}
				}
			} else {
				a.until(func(m ServerMessage) bool { return m.Type == "voice_session" })

				for deadline := time.Now().Add(noticeBound); ; time.Sleep(2 * time.Millisecond) {
					r.s.voiceNotices.mu.Lock()
					h := r.s.voiceNotices.held[id]
					told := h != nil && h.refusedWith != ""
					r.s.voiceNotices.mu.Unlock()
					if told {
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("rig: the refusal that reached the asking page was never recorded")
					}
				}
				a.srv.CloseNow()
			}
			held.release <- false
			select {
			case <-faultSaid:
			case <-time.After(noticeBound):
				t.Fatal("rig: the host fault's broadcast never ended")
			}
			b := r.page()
			n, reason := b.told(id, "host_fault")
			if n != c.want {
				t.Fatalf("the page that connected after was told the host fault %d times, want %d (read %v)", n, c.want, b.kinds())
			}
			if n == 1 && reason != fault {
				t.Fatalf("the page was told the host fault as %q, want %q", reason, fault)
			}
		})
	}
}
