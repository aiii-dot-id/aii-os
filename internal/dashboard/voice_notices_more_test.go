package dashboard

import (
	"context"
	"errors"
	"testing"
	"time"
)

func (p *noticePage) awaitTold(id, typ string) {
	p.r.t.Helper()
	p.until(func(m ServerMessage) bool {
		return m.Type == "voice_event" && m.VoiceEvent != nil && m.VoiceEvent.SessionID == id && m.VoiceEvent.Type == typ
	})
}

func TestAnOwedNoticeWhoseDeliveryFailsReachesThePageThatConnectedMeanwhile(t *testing.T) {
	r := newNoticeRig(t)
	a := r.page()
	id := a.open()
	toA := &writePlan{reached: make(chan struct{}), release: make(chan bool, 1)}
	r.plan(a, "failure", toA)
	said := make(chan struct{})
	go func() { r.s.BroadcastVoiceEvent(failureOf(id, "failure")); close(said) }()
	select {
	case <-toA.reached:
	case <-time.After(noticeBound):
		t.Fatal("the failure was never written to its holder")
	}
	b := r.page()
	toB := &writePlan{reached: make(chan struct{}), release: make(chan bool, 1)}
	r.plan(b, "failure", toB)
	toA.release <- false
	select {
	case <-toB.reached:
	case <-time.After(noticeBound):
		t.Fatal("the owed failure was never delivered to the page connected while the holder's write was pending")
	}
	c := r.page()
	toB.release <- false
	<-said
	c.barrier("after the delivery to it")
	wantTold(t, c, "the page connected while the delivery to another was pending", id, "failure", 1)
	d := r.page()
	wantTold(t, d, "a page connecting after", id, "failure", 0)
}

func TestAHostFaultTheAskingPagesRefusalAlreadyCarriedIsNotToldAgain(t *testing.T) {
	const said = "the engine offered an audio format the host cannot carry"
	for _, c := range []struct {
		name      string
		lost      bool
		later     string
		wantAfter int
	}{
		{"refusal_landed_same_fault", false, said, 0},
		{"refusal_lost", true, said, 1},
		{"refusal_landed_other_fault", false, "the audio connection to the engine broke", 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newNoticeRig(t)
			a := r.page()
			opened := make(chan string, 1)
			r.mu.Lock()
			r.openErr = errors.New("the speech engine admitted the session and the host refused it: " + said)
			r.inOpen = func(_ context.Context, sid string) {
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
			if c.lost {
				for deadline := time.Now().Add(noticeBound); r.s.client(a.srv) != nil; time.Sleep(2 * time.Millisecond) {
					if time.Now().After(deadline) {
						t.Fatal("rig: the server never let the asking page go")
					}
				}
			} else {
				a.until(func(m ServerMessage) bool { return m.Type == "voice_session" })
				if st := a.seen[len(a.seen)-1].VoiceSession; st == nil || st.State != "refused" {
					t.Fatalf("rig: the asking page's open was not refused: %+v", st)
				}
				a.leave()
			}

			r.s.BroadcastVoiceEvent(VoiceEvent{SessionID: id, Type: "host_fault", Reason: c.later})
			b := r.page()
			n, reason := b.told(id, "host_fault")
			if n != c.wantAfter {
				t.Fatalf("the page that connected after was told the host fault %d times, want %d (read %v)", n, c.wantAfter, b.kinds())
			}
			if n == 1 && reason != c.later {
				t.Fatalf("the page was told the host fault as %q, want %q", reason, c.later)
			}
		})
	}
}
