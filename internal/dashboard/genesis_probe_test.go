package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func readMsgTimeout(t *testing.T, conn *websocket.Conn, timeout time.Duration) (ServerMessage, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	_, data, err := conn.Read(ctx)
	if err != nil {
		return ServerMessage{}, err
	}
	var m ServerMessage
	if err := json.Unmarshal(data, &m); err != nil {
		return ServerMessage{}, err
	}
	return m, nil
}

func drainUntilTimeout(t *testing.T, conn *websocket.Conn, wantType string, timeout time.Duration) (ServerMessage, error) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		rem := time.Until(deadline)
		if rem <= 0 {
			return ServerMessage{}, context.DeadlineExceeded
		}
		m, err := readMsgTimeout(t, conn, rem)
		if err != nil {
			return ServerMessage{}, err
		}
		if m.Type == wantType {
			return m, nil
		}
	}
}

// H11-dashboard-09 (D502.9): wsGenesis must run off the handleWS read loop so
// a foreground probe arriving during a slow birth is answered immediately
// rather than starving until FOREGROUND_PROBE_MS (8s) retires a healthy socket,
// and completion must still deliver status strictly before the greeting on that
// same connection.
func TestGenesisDoesNotBlockForegroundProbe(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var s *Server

	live := &WSHandler{
		GetStats: func() (*StatsResponse, error) {
			return &StatsResponse{Born: true, Name: "BornFixture"}, nil
		},
	}
	first := &WSHandler{
		GetStats: func() (*StatsResponse, error) {
			return &StatsResponse{Born: false}, nil
		},
		HandleGenesis: func(ctx context.Context, req *GenesisRequest) (string, error) {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return "", ctx.Err()
			}
			s.SwapHandler(live)
			return "Hello from birth.", nil
		},
	}

	s = New("127.0.0.1", 0, first)
	addr, err := s.Start(t.TempDir())
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
		_ = s.Shutdown(context.Background())
	}()

	conn := dialWS(t, addr)
	// Drain initial firstboot status.
	initStatus := drainUntil(t, conn, "status")
	if initStatus.Stats == nil || initStatus.Stats.Born {
		t.Fatalf("expected initial firstboot status (born=false), got %+v", initStatus.Stats)
	}

	sendMsg(t, conn, ClientMessage{Type: "genesis", RequestID: "gen-1", Genesis: &GenesisRequest{Provider: "OpenAI", Model: "o-small"}})
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("HandleGenesis did not start")
	}

	// While HandleGenesis is blocked, a foreground probe on the SAME connection
	// must be answered promptly rather than blocking behind HandleGenesis.
	sendMsg(t, conn, ClientMessage{Type: "probe", RequestID: "probe-1"})
	probeMsg, err := readMsgTimeout(t, conn, 1*time.Second)
	if err != nil {
		t.Fatalf("foreground probe blocked while HandleGenesis was running: %v", err)
	}
	if probeMsg.Type != "probe" || probeMsg.RequestID != "probe-1" {
		t.Fatalf("expected probe reply for probe-1 while birth blocked, got %+v", probeMsg)
	}

	// Now release HandleGenesis and verify status (born=true) arrives strictly
	// before the greeting response on the same connection.
	close(release)
	var seen []ServerMessage
	for len(seen) < 2 {
		m, err := readMsgTimeout(t, conn, 3*time.Second)
		if err != nil {
			t.Fatalf("waiting for birth completion frames (got %d): %v", len(seen), err)
		}
		if m.Type == "status" || m.Type == "response" {
			seen = append(seen, m)
		}
	}
	if seen[0].Type != "status" || seen[0].Stats == nil || !seen[0].Stats.Born || seen[0].Stats.Name != "BornFixture" {
		t.Fatalf("expected born status frame FIRST on originating connection, got %+v", seen[0])
	}
	if seen[1].Type != "response" || !seen[1].Done || seen[1].Role != "identity" || seen[1].Message != "Hello from birth." {
		t.Fatalf("expected greeting response SECOND on originating connection, got %+v", seen[1])
	}
}

// H11-dashboard-09 (codex 074950Z): a duplicate Begin arriving while a birth is
// in flight must be refused immediately on the read loop without queuing a
// second HandleGenesis call that could sneak in after a pre-mint failure leaves
// the ledger absent. Once the failed birth ends, a subsequent deliberate Begin
// must be admitted cleanly.
func TestGenesisRefusesDuplicateBeginWhileInFlight(t *testing.T) {
	var calls atomic.Int32
	entered1 := make(chan struct{})
	release1 := make(chan struct{})
	var s *Server

	live := &WSHandler{
		GetStats: func() (*StatsResponse, error) {
			return &StatsResponse{Born: true, Name: "BornAfterRetry"}, nil
		},
	}
	first := &WSHandler{
		GetStats: func() (*StatsResponse, error) {
			return &StatsResponse{Born: false}, nil
		},
		HandleGenesis: func(ctx context.Context, req *GenesisRequest) (string, error) {
			n := calls.Add(1)
			if n == 1 {
				close(entered1)
				select {
				case <-release1:
				case <-ctx.Done():
					return "", ctx.Err()
				}
				return "", errors.New("pre-mint provider timeout")
			}
			s.SwapHandler(live)
			return "Born on deliberate retry.", nil
		},
	}

	s = New("127.0.0.1", 0, first)
	addr, err := s.Start(t.TempDir())
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() {
		select {
		case <-release1:
		default:
			close(release1)
		}
		_ = s.Shutdown(context.Background())
	}()

	conn1 := dialWS(t, addr)
	drainUntil(t, conn1, "status")
	conn2 := dialWS(t, addr)
	drainUntil(t, conn2, "status")

	// First Begin enters and blocks.
	sendMsg(t, conn1, ClientMessage{Type: "genesis", RequestID: "gen-1", Genesis: &GenesisRequest{Provider: "OpenAI", Model: "o-small"}})
	select {
	case <-entered1:
	case <-time.After(3 * time.Second):
		t.Fatal("first HandleGenesis did not start")
	}

	// Duplicate Begin on the same tab AND on a second tab while the first is blocked
	// must be refused immediately without entering HandleGenesis.
	sendMsg(t, conn1, ClientMessage{Type: "genesis", RequestID: "gen-dup-1", Genesis: &GenesisRequest{Provider: "OpenAI", Model: "o-small"}})
	dup1, err := readMsgTimeout(t, conn1, 1*time.Second)
	if err != nil {
		t.Fatalf("duplicate Begin on same tab blocked or failed: %v", err)
	}
	if dup1.Type != "error" || dup1.RequestID != "gen-dup-1" || !strings.Contains(dup1.Message, "already in progress") {
		t.Fatalf("expected immediate duplicate refusal on same tab, got %+v", dup1)
	}

	sendMsg(t, conn2, ClientMessage{Type: "genesis", RequestID: "gen-dup-2", Genesis: &GenesisRequest{Provider: "OpenAI", Model: "o-small"}})
	dup2, err := readMsgTimeout(t, conn2, 1*time.Second)
	if err != nil {
		t.Fatalf("duplicate Begin on second tab blocked or failed: %v", err)
	}
	if dup2.Type != "error" || dup2.RequestID != "gen-dup-2" || !strings.Contains(dup2.Message, "already in progress") {
		t.Fatalf("expected immediate duplicate refusal on second tab, got %+v", dup2)
	}

	// Release the first attempt to fail pre-mint.
	close(release1)
	err1, err := readMsgTimeout(t, conn1, 3*time.Second)
	if err != nil {
		t.Fatalf("reading first attempt failure: %v", err)
	}
	if err1.Type != "error" || err1.RequestID != "gen-1" || !strings.Contains(err1.Message, "pre-mint provider timeout") {
		t.Fatalf("expected first attempt pre-mint error, got %+v", err1)
	}

	// Wait briefly and verify NO queued second HandleGenesis call ran behind the failure.
	time.Sleep(50 * time.Millisecond)
	if got := calls.Load(); got != 1 {
		t.Fatalf("HandleGenesis entered %d time(s) after duplicate Begin + pre-mint failure; want 1", got)
	}

	// Now a deliberate fresh Begin must be admitted and succeed.
	sendMsg(t, conn1, ClientMessage{Type: "genesis", RequestID: "gen-2", Genesis: &GenesisRequest{Provider: "OpenAI", Model: "o-small"}})
	resp := drainUntil(t, conn1, "response")
	if resp.Message != "Born on deliberate retry." {
		t.Fatalf("deliberate retry response = %q", resp.Message)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("HandleGenesis calls after deliberate retry = %d; want 2", got)
	}
}

// H11-dashboard-09 (codex 074950Z): an overlapping second tab that already saw
// born=false while the originating tab is still connected must receive the new
// born=true status when birth succeeds, while the originating tab receives
// status strictly before response without duplicate status.
func TestGenesisNotifiesOverlappingSecondTabOnSuccess(t *testing.T) {
	var s *Server
	live := &WSHandler{
		GetStats: func() (*StatsResponse, error) {
			return &StatsResponse{Born: true, Name: "TwoTabIdentity"}, nil
		},
	}
	first := &WSHandler{
		GetStats: func() (*StatsResponse, error) {
			return &StatsResponse{Born: false}, nil
		},
		HandleGenesis: func(ctx context.Context, req *GenesisRequest) (string, error) {
			s.SwapHandler(live)
			return "Welcome both tabs.", nil
		},
	}

	s = New("127.0.0.1", 0, first)
	addr, err := s.Start(t.TempDir())
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer s.Shutdown(context.Background())

	tab1 := dialWS(t, addr)
	st1 := drainUntil(t, tab1, "status")
	if st1.Stats == nil || st1.Stats.Born {
		t.Fatalf("tab1 initial status = %+v", st1.Stats)
	}
	tab2 := dialWS(t, addr)
	st2 := drainUntil(t, tab2, "status")
	if st2.Stats == nil || st2.Stats.Born {
		t.Fatalf("tab2 initial status = %+v", st2.Stats)
	}

	sendMsg(t, tab1, ClientMessage{Type: "genesis", RequestID: "gen-tabs", Genesis: &GenesisRequest{Provider: "OpenAI", Model: "o-small"}})

	// Tab 1 gets status (born=true) strictly before response (ignoring any
	// interaction_changed wake sent by SwapHandler).
	var tab1Seen []ServerMessage
	for len(tab1Seen) < 2 {
		m, err := readMsgTimeout(t, tab1, 3*time.Second)
		if err != nil {
			t.Fatalf("tab1 waiting for completion frames (got %d): %v", len(tab1Seen), err)
		}
		if m.Type == "status" || m.Type == "response" {
			tab1Seen = append(tab1Seen, m)
		}
	}
	if tab1Seen[0].Type != "status" || tab1Seen[0].Stats == nil || !tab1Seen[0].Stats.Born || tab1Seen[0].Stats.Name != "TwoTabIdentity" {
		t.Fatalf("tab1 first completion frame = %+v", tab1Seen[0])
	}
	if tab1Seen[1].Type != "response" || !tab1Seen[1].Done || tab1Seen[1].Message != "Welcome both tabs." {
		t.Fatalf("tab1 second completion frame = %+v", tab1Seen[1])
	}

	// Overlapping tab 2 (while tab 1 is still registered) must also receive born=true status.
	tab2Status, err := drainUntilTimeout(t, tab2, "status", 1*time.Second)
	if err != nil || tab2Status.Stats == nil || !tab2Status.Stats.Born || tab2Status.Stats.Name != "TwoTabIdentity" {
		t.Fatalf("overlapping tab2 did not receive born=true status: %+v, err=%v", tab2Status, err)
	}
}

// H11-dashboard-09: real-disconnect lifetime stays cancelled with the socket
// (leaving real-drop continuation to a separate design ruling), standalone
// Server.Shutdown cancels and settles an in-flight birth cleanly, and a
// stopping server refuses new births without leaving genesisInFlight stuck.
func TestGenesisCancelsOnDisconnectAndServerShutdown(t *testing.T) {
	t.Run("disconnect_cancels_genesis_and_releases_slot", func(t *testing.T) {
		entered := make(chan struct{})
		cancelled := make(chan struct{})
		cleanupRelease := make(chan struct{})
		var calls atomic.Int32
		var firstOnce sync.Once

		h := &WSHandler{
			GetStats: func() (*StatsResponse, error) {
				return &StatsResponse{Born: false}, nil
			},
			HandleGenesis: func(ctx context.Context, req *GenesisRequest) (string, error) {
				if calls.Add(1) == 1 {
					firstOnce.Do(func() { close(entered) })
					select {
					case <-ctx.Done():
						close(cancelled)
						return "", ctx.Err()
					case <-cleanupRelease:
						return "", errors.New("test cleanup")
					}
				}
				return "Second attempt after disconnect.", nil
			},
		}
		s := New("127.0.0.1", 0, h)
		addr, err := s.Start(t.TempDir())
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		defer func() {
			close(cleanupRelease)
			_ = s.Shutdown(context.Background())
		}()

		conn1 := dialWS(t, addr)
		drainUntil(t, conn1, "status")
		sendMsg(t, conn1, ClientMessage{Type: "genesis", RequestID: "gen-drop", Genesis: &GenesisRequest{Provider: "OpenAI", Model: "o-small"}})
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			t.Fatal("HandleGenesis did not start")
		}

		// Close conn1: read loop exits and cancels connCtx -> HandleGenesis unblocks.
		_ = conn1.Close(websocket.StatusNormalClosure, "client dropped")
		select {
		case <-cancelled:
		case <-time.After(1 * time.Second):
			t.Fatal("HandleGenesis context was not cancelled when socket disconnected")
		}

		// A fresh connection must now be admitted (slot released).
		conn2 := dialWS(t, addr)
		drainUntil(t, conn2, "status")
		// Poll briefly in case defer genesisInFlight.Store(false) is still unwinding right after close(cancelled).
		deadline := time.Now().Add(2 * time.Second)
		for {
			sendMsg(t, conn2, ClientMessage{Type: "genesis", RequestID: "gen-after-drop", Genesis: &GenesisRequest{Provider: "OpenAI", Model: "o-small"}})
			m, err := readMsgTimeout(t, conn2, 2*time.Second)
			if err != nil {
				t.Fatalf("read after drop: %v", err)
			}
			if m.Type == "error" && strings.Contains(m.Message, "already in progress") && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
				continue
			}
			if m.Type == "status" {
				resp, err := readMsgTimeout(t, conn2, 2*time.Second)
				if err != nil || resp.Type != "response" || resp.Message != "Second attempt after disconnect." {
					t.Fatalf("expected second attempt response, got %+v err=%v", resp, err)
				}
				break
			}
			t.Fatalf("unexpected frame on second connection after disconnect: %+v", m)
		}
	})

	t.Run("server_shutdown_cancels_and_settles", func(t *testing.T) {
		entered := make(chan struct{})
		cancelled := make(chan struct{})
		cleanupRelease := make(chan struct{})
		h := &WSHandler{
			GetStats: func() (*StatsResponse, error) {
				return &StatsResponse{Born: false}, nil
			},
			HandleGenesis: func(ctx context.Context, req *GenesisRequest) (string, error) {
				close(entered)
				select {
				case <-ctx.Done():
					close(cancelled)
					return "", ctx.Err()
				case <-cleanupRelease:
					return "", errors.New("test cleanup")
				}
			},
		}
		s := New("127.0.0.1", 0, h)
		addr, err := s.Start(t.TempDir())
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		defer close(cleanupRelease)

		conn := dialWS(t, addr)
		drainUntil(t, conn, "status")
		sendMsg(t, conn, ClientMessage{Type: "genesis", RequestID: "gen-shut", Genesis: &GenesisRequest{Provider: "OpenAI", Model: "o-small"}})
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			t.Fatal("HandleGenesis did not start")
		}

		shutCtx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
		defer cancel()
		if err := s.Shutdown(shutCtx); err != nil {
			t.Fatalf("Server.Shutdown did not cancel/settle in-flight genesis: %v", err)
		}
		select {
		case <-cancelled:
		default:
			t.Fatal("Server.Shutdown returned before HandleGenesis observed cancellation")
		}
	})

	t.Run("stopping_background_refuses_and_releases_slot", func(t *testing.T) {
		var allowBG atomic.Bool
		var calls atomic.Int32
		h := &WSHandler{
			Background: func(work func()) bool {
				if !allowBG.Load() {
					return false
				}
				go work()
				return true
			},
			GetStats: func() (*StatsResponse, error) {
				return &StatsResponse{Born: false}, nil
			},
			HandleGenesis: func(ctx context.Context, req *GenesisRequest) (string, error) {
				calls.Add(1)
				return "Admitted once allowed.", nil
			},
		}
		s := New("127.0.0.1", 0, h)
		addr, err := s.Start(t.TempDir())
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		defer s.Shutdown(context.Background())

		conn := dialWS(t, addr)
		drainUntil(t, conn, "status")
		sendMsg(t, conn, ClientMessage{Type: "genesis", RequestID: "gen-stop", Genesis: &GenesisRequest{Provider: "OpenAI", Model: "o-small"}})
		m, err := readMsgTimeout(t, conn, 2*time.Second)
		if err != nil || m.Type != "error" || m.RequestID != "gen-stop" || m.Message != "identity is stopping" {
			t.Fatalf("expected stopping refusal, got %+v err=%v", m, err)
		}
		if calls.Load() != 0 {
			t.Fatalf("HandleGenesis ran when Background refused: calls=%d", calls.Load())
		}

		// Slot must not be leaked after Background refusal.
		allowBG.Store(true)
		sendMsg(t, conn, ClientMessage{Type: "genesis", RequestID: "gen-ok", Genesis: &GenesisRequest{Provider: "OpenAI", Model: "o-small"}})
		resp := drainUntil(t, conn, "response")
		if resp.Message != "Admitted once allowed." {
			t.Fatalf("expected response after slot released, got %+v", resp)
		}
	})
}
