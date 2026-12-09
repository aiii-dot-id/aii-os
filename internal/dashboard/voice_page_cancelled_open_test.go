package dashboard

import (
	"context"
	"net"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/audio"
	"github.com/coder/websocket"
)

func TestASessionWhosePageWentBeforeItsOpenWasInstalledIsLetGoOf(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	plane := audio.NewPlane()
	late := newDisconnectFixtureSession("vs-late")
	entered := make(chan context.Context, 1)
	release := make(chan struct{})
	var released sync.Once
	unpark := func() { released.Do(func() { close(release) }) }
	defer unpark()
	var calls atomic.Int32
	s := New("127.0.0.1", 0, &WSHandler{
		GetStats:    func() (*StatsResponse, error) { return &StatsResponse{}, nil },
		AudioPlane:  func() *audio.Plane { return plane },
		VoiceEngine: func() bool { return true },
		VoiceSessionOpen: func(open context.Context, _, _, _ string, _ *CaptureProcessing) (VoiceSession, error) {
			if calls.Add(1) != 1 {
				return nil, context.Canceled
			}
			entered <- open
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}

			return late, nil
		},
	})
	var mu sync.Mutex
	var told []string
	s.SetVoiceSessionsForgotten(func(ids []string) { mu.Lock(); told = append(told, ids...); mu.Unlock() })
	s.SetAccessToken(true, "fixture-voice-only")
	addr, err := s.Start(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(context.Background())
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	headers := http.Header{"Origin": []string{"https://" + addr}, "Cookie": []string{tlsCookieName(port) + "=" + s.accessHash()}}
	page, _, err := websocket.Dial(ctx, "wss://"+addr+"/ws?interaction_version=1", &websocket.DialOptions{HTTPClient: testClient, HTTPHeader: headers})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { page.CloseNow() })
	if err := sendHello(ctx, page, pageKeyFor(s)); err != nil {
		t.Fatal(err)
	}
	drainUntil(t, page, "status")
	sendMsg(t, page, ClientMessage{Type: "voice_session", Voice: &VoiceRequest{Action: "open", Mode: "meeting", Rate: 16000, Channels: 1}})
	var open context.Context
	select {
	case open = <-entered:
	case <-ctx.Done():
		t.Fatal("the engine's open was never entered")
	}
	if err := page.CloseNow(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-open.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("the page that went did not cancel its open")
	}
	unpark()
	until := time.Now().Add(2 * time.Second)
	for late.closedWith() != "abort" && time.Now().Before(until) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := late.closedWith(); got != "abort" {
		t.Fatalf("the session returned after its page went was closed with %q, want abort", got)
	}
	mu.Lock()
	got := slices.Clone(told)
	mu.Unlock()
	if !slices.Contains(got, late.ID()) {
		t.Fatalf("the session returned after its page went was not let go of: told %v, want %s among them", got, late.ID())
	}
}
