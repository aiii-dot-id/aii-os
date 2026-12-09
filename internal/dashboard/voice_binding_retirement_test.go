package dashboard

import (
	"context"
	"errors"
	"github.com/aiii-dot-id/aii-os/internal/audio"
	"github.com/coder/websocket"
	"sync/atomic"
	"testing"
	"time"
)

type checkedAbortSession struct {
	*stubSession
	aborted chan error
}

func (s *checkedAbortSession) Close(ctx context.Context, mode string) error {
	err := ctx.Err()
	if _, ok := ctx.Deadline(); !ok && err == nil {
		err = errors.New("cleanup abort has no deadline")
	}
	if err == nil && mode != "abort" {
		err = errors.New("expected abort")
	}
	s.aborted <- err
	return err
}
func fixturePageOpen(t *testing.T, c *websocket.Conn) {
	t.Helper()
	sendMsg(t, c, ClientMessage{Type: "voice_session", Voice: &VoiceRequest{Action: "open", Mode: "meeting", Rate: 16000, Channels: 1}})
}
func requireVoiceEndpoints(t *testing.T, p *audio.Plane, want map[string]string) {
	t.Helper()
	match := func() bool {
		states := p.Endpoints()
		if len(states) != len(want) {
			return false
		}
		for _, ep := range states {
			v, ok := want[ep.ID]
			if !ok || v != ep.BoundTo {
				return false
			}
		}
		return true
	}
	limit := time.Now().Add(time.Second)
	for !match() && time.Now().Before(limit) {
		time.Sleep(time.Millisecond)
	}
	if !match() {
		t.Errorf("endpoints: got %+v, want %v", p.Endpoints(), want)
	}
}
func TestUncertainOpenRetiresItsEndpointsOnRelease(t *testing.T) {
	p := audio.NewPlane()
	type witness struct {
		b        *audio.Binding
		mic, spk string
	}
	oldCh := make(chan witness, 1)
	nextCh := make(chan *stubSession, 1)
	var attempts atomic.Int32
	h := &WSHandler{GetStats: func() (*StatsResponse, error) { return &StatsResponse{}, nil }, AudioPlane: func() *audio.Plane { return p }, VoiceEngine: func() bool { return true }}
	h.VoiceSessionOpen = func(_ context.Context, mic, spk, _ string, _ *CaptureProcessing) (VoiceSession, error) {
		if attempts.Add(1) == 1 {
			b, err := p.Bind("unknown", mic, spk, true)
			if err != nil {
				return nil, err
			}
			oldCh <- witness{b, mic, spk}

			return nil, errors.New("fixture: admission unknown")
		}
		b, err := p.Bind("replacement", mic, spk, true)
		if err != nil {
			return nil, err
		}
		s := &stubSession{id: "replacement", b: b, done: make(chan struct{})}
		nextCh <- s
		return s, nil
	}
	srv := New("127.0.0.1", 0, h)
	addr, err := srv.Start(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Shutdown(t.Context())
	page := dialWS(t, addr)
	defer page.CloseNow()
	drainUntil(t, page, "status")
	fixturePageOpen(t, page)
	if m := drainUntil(t, page, "voice_session").VoiceSession; m == nil || m.State != "refused" {
		t.Fatalf("unknown open: %+v", m)
	}
	old := <-oldCh
	defer old.b.Release()
	requireVoiceEndpoints(t, p, map[string]string{old.mic: "unknown", old.spk: "unknown"})
	fixturePageOpen(t, page)
	if m := drainUntil(t, page, "voice_session").VoiceSession; m == nil || m.State != "open" || m.SessionID != "replacement" {
		t.Fatalf("replacement: %+v", m)
	}
	next := <-nextCh
	defer close(next.done)
	defer next.b.Release()
	old.b.Release()
	requireVoiceEndpoints(t, p, map[string]string{next.b.InputID: "replacement", next.b.OutputID: "replacement"})
}
func TestLateOpenAtRealShutdownAbortsAndRetiresOnRelease(t *testing.T) {
	p := audio.NewPlane()
	opened := make(chan *checkedAbortSession, 1)
	h := &WSHandler{GetStats: func() (*StatsResponse, error) { return &StatsResponse{}, nil }, AudioPlane: func() *audio.Plane { return p }, VoiceEngine: func() bool { return true }}
	h.VoiceSessionOpen = func(ctx context.Context, mic, spk, _ string, _ *CaptureProcessing) (VoiceSession, error) {
		b, err := p.Bind("late", mic, spk, true)
		if err != nil {
			return nil, err
		}
		late := &checkedAbortSession{stubSession: &stubSession{id: "late", b: b, done: make(chan struct{})}, aborted: make(chan error, 2)}
		opened <- late
		<-ctx.Done()
		return late, nil
	}
	srv := New("127.0.0.1", 0, h)
	addr, err := srv.Start(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Shutdown(t.Context())
	page := dialWS(t, addr)
	defer page.CloseNow()
	drainUntil(t, page, "status")
	fixturePageOpen(t, page)
	var late *checkedAbortSession
	select {
	case late = <-opened:
	case <-time.After(2 * time.Second):
		t.Fatal("engine did not enter")
	}
	defer late.b.Release()
	defer close(late.done)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		t.Fatalf("real Shutdown: %v", err)
	}
	select {
	case err := <-late.aborted:
		if err != nil {
			t.Errorf("late handle refused abort: %v", err)
		}
	default:
		t.Error("late handle got no abort")
	}
	requireVoiceEndpoints(t, p, map[string]string{late.b.InputID: "late", late.b.OutputID: "late"})
	late.b.Release()
	requireVoiceEndpoints(t, p, map[string]string{})
}
