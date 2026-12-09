package dashboard

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/audio"
	"github.com/coder/websocket"
)

func TestVoiceOpenKeepsTheOwningPageResponsive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	plane := audio.NewPlane()
	release := make(chan struct{})
	var once sync.Once
	resume := func() { once.Do(func() { close(release) }) }
	entered := make(chan bool, 1)
	seen := make(chan struct{}, 1)
	s := New("127.0.0.1", 0, &WSHandler{
		GetStats: func() (*StatsResponse, error) { return &StatsResponse{}, nil },
		Recall: func(q string) (string, error) {
			if q == "during-open" {
				seen <- struct{}{}
			}
			return "answer-" + q, nil
		},
		AudioPlane:  func() *audio.Plane { return plane },
		VoiceEngine: func() bool { return true },
		VoiceSessionOpen: func(open context.Context, _, _, _ string, _ *CaptureProcessing) (VoiceSession, error) {
			_, bounded := open.Deadline()
			entered <- bounded
			select {
			case <-release:
			case <-open.Done():
			case <-ctx.Done():
			}
			return nil, errors.New("fixture released")
		},
	})
	s.SetAccessToken(true, "fixture-only-voice")
	addr, err := s.Start(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(context.Background())
	defer resume()
	dial := func() *websocket.Conn {
		_, port, err := net.SplitHostPort(addr)
		if err != nil {
			t.Fatal(err)
		}
		h := http.Header{"Origin": []string{"https://" + addr}, "Cookie": []string{tlsCookieName(port) + "=" + s.accessHash()}}
		conn, _, err := websocket.Dial(ctx, "wss://"+addr+"/ws?interaction_version=1", &websocket.DialOptions{HTTPClient: testClient, HTTPHeader: h})
		if err != nil {
			t.Fatal(err)
		}
		if err = sendHello(ctx, conn, pageKeyFor(s)); err != nil {
			t.Fatal(err)
		}
		drainUntil(t, conn, "status")
		return conn
	}
	owner := dial()
	defer owner.CloseNow()
	sibling := dial()
	defer sibling.CloseNow()
	send := func(c *websocket.Conn, q string) {
		sendMsg(t, c, ClientMessage{Type: "query", Query: "recall", Q: q, RequestID: q})
	}
	answer := func(c *websocket.Conn, q string) {
		m := drainUntil(t, c, "recall")
		if m.RequestID != q || m.Query != q || m.Message != "answer-"+q {
			t.Fatalf("wrong receipt for %s: %+v", q, m)
		}
	}
	send(owner, "before-open")
	answer(owner, "before-open")
	sendMsg(t, owner, ClientMessage{Type: "voice_session", Voice: &VoiceRequest{Action: "open", Mode: "meeting", Rate: 16000, Channels: 1}})
	var bounded bool
	select {
	case bounded = <-entered:
	case <-ctx.Done():
		t.Fatal("fixture engine was never entered")
	}
	send(owner, "during-open")
	send(sibling, "sibling")
	answer(sibling, "sibling")
	responsive := false
	select {
	case <-seen:
		responsive = true
	case <-time.After(750 * time.Millisecond):
	}
	if responsive {
		answer(owner, "during-open")
	}
	resume()
	if !responsive {
		answer(owner, "during-open")
	} else if st := drainUntil(t, owner, "voice_session").VoiceSession; st == nil || st.State != "refused" {
		t.Fatalf("missing open refusal: %+v", st)
	}
	if n := len(plane.Endpoints()); n != 0 {
		t.Errorf("leaked %d endpoints", n)
	}
	t.Logf("owner before=answered, sibling while open=answered, owner handled before release=%t, owner after release=answered, open context has deadline=%t, endpoints after refusal=%d", responsive, bounded, len(plane.Endpoints()))
	if !responsive {
		t.Error("a pending voice open held the owning page's independent query")
	}
}
