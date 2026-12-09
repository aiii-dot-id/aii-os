package dashboard

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestAFaultOwedWhileItsRefusalIsUnrecordedIsJudgedByThatRefusal(t *testing.T) {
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
			paused, resume := make(chan struct{}), make(chan struct{})
			var early atomic.Bool
			hook := func(string) {
				close(paused)
				select {
				case <-resume:
				case <-time.After(noticeBound):
					early.Store(true)
				}
			}
			attempts := make(chan *voiceOpenAttempt, 1)
			refusalWritten.Store(&hook)
			t.Cleanup(func() { refusalWritten.Store(nil) })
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

				var att *voiceOpenAttempt
				if cl := r.s.client(a.srv); cl != nil {
					cl.vmu.Lock()
					att = cl.opening
					cl.vmu.Unlock()
				}
				attempts <- att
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

			if !c.lost {
				select {
				case <-paused:
				case <-time.After(noticeBound):
					t.Fatal("rig: the refusal's write never reached the point before its record")
				}
				a.until(func(m ServerMessage) bool { return m.Type == "voice_session" })
			}
			a.srv.CloseNow()
			held.release <- false
			select {
			case <-faultSaid:
			case <-time.After(noticeBound):
				t.Fatal("rig: the host fault's broadcast never ended")
			}
			att := <-attempts
			if att == nil {
				t.Fatal("rig: the open's attempt was not found while it was on its way")
			}
			b := r.page()
			close(resume)
			select {
			case <-att.settled:
			case <-time.After(noticeBound):
				t.Fatal("rig: the open's answer never ended")
			}
			if early.Load() {
				t.Fatal("rig: the refusal's pause ended by its own bound, before this control let it go")
			}
			b.barrier("after the refusal was recorded")
			n, reason := b.told(id, "host_fault")
			if n != c.want {
				t.Fatalf("the replacement page was told the host fault %d times, want %d (read %v)", n, c.want, b.kinds())
			}
			if n == 1 && reason != fault {
				t.Fatalf("the replacement page was told the host fault as %q, want %q", reason, fault)
			}
		})
	}
}
