package dashboard

import (
	"context"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/audio"
	"github.com/coder/websocket"
)

type disconnectFixtureSession struct {
	*heldSession
	name string
	once sync.Once
}

func newDisconnectFixtureSession(name string) *disconnectFixtureSession {
	return &disconnectFixtureSession{heldSession: &heldSession{done: make(chan struct{}), released: make(chan struct{}), inputClosed: make(chan struct{})}, name: name}
}
func (s *disconnectFixtureSession) ID() string { return s.name }
func (s *disconnectFixtureSession) Close(ctx context.Context, mode string) error {
	s.heldSession.Close(ctx, mode)
	s.once.Do(func() { close(s.done); close(s.released) })
	return nil
}

func TestDisconnectCancelsPendingVoiceOpenAndPreservesReplacementPage(t *testing.T) {
	checkPendingOwner(t, "disconnect")
}

func TestCloseAndAbortCancelPendingOpenOnTheSamePage(t *testing.T) {
	for _, action := range []string{"close", "abort"} {
		t.Run(action, func(t *testing.T) { checkPendingOwner(t, action) })
	}
}

func checkPendingOwner(t *testing.T, action string) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	plane := audio.NewPlane()
	old := newDisconnectFixtureSession("old-page")
	replacement := newDisconnectFixtureSession("new-page")
	type endpoints struct{ mic, speaker string }
	type pendingOpen struct {
		context context.Context
		ids     endpoints
	}
	entered := make(chan pendingOpen, 1)
	newIDs := make(chan endpoints, 1)
	release := make(chan struct{})
	var released sync.Once
	unpark := func() { released.Do(func() { close(release) }) }
	var calls atomic.Int32
	s := New("127.0.0.1", 0, &WSHandler{
		GetStats:    func() (*StatsResponse, error) { return &StatsResponse{}, nil },
		AudioPlane:  func() *audio.Plane { return plane },
		VoiceEngine: func() bool { return true },
		VoiceSessionOpen: func(open context.Context, mic, speaker, _ string, _ *CaptureProcessing) (VoiceSession, error) {
			if calls.Add(1) == 1 {
				entered <- pendingOpen{open, endpoints{mic, speaker}}
				select {
				case <-release:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
				return old, nil
			}
			newIDs <- endpoints{mic, speaker}
			return replacement, nil
		},
	})
	s.SetAccessToken(true, "fixture-voice-only")
	addr, err := s.Start(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(context.Background())
	defer unpark()
	dial := func() *websocket.Conn {
		_, port, err := net.SplitHostPort(addr)
		if err != nil {
			t.Fatal(err)
		}
		headers := http.Header{"Origin": []string{"https://" + addr}, "Cookie": []string{tlsCookieName(port) + "=" + s.accessHash()}}
		c, _, err := websocket.Dial(ctx, "wss://"+addr+"/ws?interaction_version=1", &websocket.DialOptions{HTTPClient: testClient, HTTPHeader: headers})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.CloseNow() })
		if err := sendHello(ctx, c, pageKeyFor(s)); err != nil {
			t.Fatal(err)
		}
		drainUntil(t, c, "status")
		return c
	}
	open := func(c *websocket.Conn) {
		sendMsg(t, c, ClientMessage{Type: "voice_session", Voice: &VoiceRequest{Action: "open", Mode: "meeting", Rate: 16000, Channels: 1}})
	}
	owner := dial()
	open(owner)
	var p pendingOpen
	select {
	case p = <-entered:
	case <-ctx.Done():
		t.Fatal("first engine was never entered")
	}
	newPage := owner
	if action == "disconnect" {
		if err := owner.CloseNow(); err != nil {
			t.Fatal(err)
		}
		newPage = dial()
	} else {
		sendMsg(t, owner, ClientMessage{Type: "voice_session", Voice: &VoiceRequest{Action: action}})
		select {
		case <-p.context.Done():
		case <-time.After(time.Second):
			t.Fatalf("%s did not cancel the pending open", action)
		}
		if m := drainUntil(t, owner, "voice_session").VoiceSession; m == nil || m.State != "closed" {
			t.Fatalf("withdrawal receipt: %+v", m)
		}
	}
	defer newPage.CloseNow()
	open(newPage)
	message := drainUntil(t, newPage, "voice_session")
	if m := message.VoiceSession; m == nil || m.State != "open" || m.SessionID != replacement.ID() {
		t.Fatalf("replacement open: %+v", m)
	}
	ids := <-newIDs
	if p.ids.mic == ids.mic || p.ids.speaker == ids.speaker {
		t.Fatal("distinct pages shared endpoint ids")
	}
	var cancelled bool
	select {
	case <-p.context.Done():
		cancelled = true
	case <-time.After(time.Second):
	}
	unpark()
	survived := func() bool {
		found := map[string]bool{}
		for _, ep := range plane.Endpoints() {
			found[ep.ID] = true
		}
		return old.closedWith() == "abort" && replacement.closedWith() == "" && len(found) == 2 && found[ids.mic] && found[ids.speaker]
	}
	until := time.Now().Add(2 * time.Second)
	for !survived() && time.Now().Before(until) {
		time.Sleep(10 * time.Millisecond)
	}
	intact := survived()
	t.Logf("%s cancelled engine before fixture release=%t; old close=%q; replacement close=%q; remaining endpoints=%d; exact replacement endpoints intact=%t", action, cancelled, old.closedWith(), replacement.closedWith(), len(plane.Endpoints()), intact)
	if !cancelled {
		t.Error("disconnected page did not cancel its pending engine open while its replacement was usable")
	}
	if !intact {
		t.Error("late open was not retired independently of replacement")
	}
}
