package app

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/coder/websocket"
)

// H11-dashboard-09 (D502.9): wsGenesis hands handleGenesis off to App.runBackground
// (tracked by a.bgWG). App.stop() waits on a.bgWG.Wait() BEFORE calling
// a.dashboard.Shutdown(), so App.handleGenesis must bind ctx with a.untilStopped
// to cancel promptly on App.Shutdown() rather than deadlocking a.bgWG.Wait().
func TestAppShutdownUnblocksInFlightGenesisWithoutDeadlock(t *testing.T) {
	modelsEntered := make(chan struct{})
	modelsCancelled := make(chan struct{})
	unblockServer := make(chan struct{})

	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			select {
			case <-modelsEntered:
			default:
				close(modelsEntered)
			}
			select {
			case <-r.Context().Done():
				select {
				case <-modelsCancelled:
				default:
					close(modelsCancelled)
				}
			case <-unblockServer:
			}
			return
		}
		http.NotFound(w, r)
	}))
	defer func() {
		close(unblockServer)
		provider.Close()
	}()

	a := birthApp(t, providerEntry{
		Name:         "Local",
		APIType:      "openai",
		URL:          provider.URL + "/v1",
		APIKey:       "stored-birth-key",
		DefaultModel: "birth-model",
		Default:      true,
	})
	a.cfg.Genesis.AgentMemory = &AgentMemoryConfig{Off: true}
	a.cfg.Certificate.ServerURL = "none"
	if _, err := saveConfig(a.cfg); err != nil {
		t.Fatal(err)
	}

	srv := dashboard.New("127.0.0.1", 0, a.buildFirstbootHandler())
	a.dashboard = srv
	addr, err := srv.Start(t.TempDir())
	if err != nil {
		t.Fatalf("dashboard Start: %v", err)
	}

	dialCtx, dialCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer dialCancel()
	httpClient := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	conn, _, err := websocket.Dial(dialCtx, "wss://"+addr+"/ws?interaction_version=1", &websocket.DialOptions{
		HTTPClient: httpClient,
		HTTPHeader: http.Header{"Origin": []string{"https://" + addr}},
	})
	if err != nil {
		t.Fatalf("dial firstboot ws: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "")

	reqBytes, err := json.Marshal(dashboard.ClientMessage{
		Type:      "genesis",
		RequestID: "gen-app-shut",
		Genesis: &dashboard.GenesisRequest{
			Provider: "Local",
			Endpoint: provider.URL + "/v1",
			Model:    "birth-model",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.Write(dialCtx, websocket.MessageText, reqBytes); err != nil {
		t.Fatalf("write genesis: %v", err)
	}

	select {
	case <-modelsEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("handleGenesis did not reach provider /v1/models")
	}

	// Keep the WebSocket open while calling App.Shutdown: a.stop() waits on
	// a.bgWG.Wait() before a.dashboard.Shutdown(), so without a.untilStopped(ctx)
	// in handleGenesis this call hangs until shutCtx expires.
	shutCtx, shutCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer shutCancel()
	if err := a.Shutdown(shutCtx); err != nil {
		t.Fatalf("App.Shutdown deadlocked or timed out with in-flight genesis: %v", err)
	}
	select {
	case <-modelsCancelled:
	case <-time.After(1 * time.Second):
		t.Fatal("provider /v1/models request did not observe cancellation on App.Shutdown")
	}
}

// H11-dashboard-09 (D504.4): a genuine socket close during a blocked pre-mint
// HandleGenesis cancels the birth, leaves no ledger on disk and no stuck
// in-flight flag, and admits the next Begin cleanly (counted once by the
// handler).
func TestSocketDisconnectDuringBlockedGenesisLeavesNoLedgerAndAdmitsNextBegin(t *testing.T) {
	chatEntered := make(chan struct{})
	chatCancelled := make(chan struct{})
	unblockServer := make(chan struct{})
	var chatCalls atomic.Int32

	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			fmt.Fprint(w, `{"data":[{"id":"birth-model"}]}`)
		case "/v1/chat/completions":
			// Drain the POST body so net/http enters background-read mode and
			// cancels r.Context() promptly when the client aborts the request.
			_, _ = io.Copy(io.Discard, r.Body)
			if chatCalls.Add(1) == 1 {
				close(chatEntered)
				select {
				case <-r.Context().Done():
					close(chatCancelled)
				case <-unblockServer:
				}
				return
			}
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"Born cleanly after disconnect."},"finish_reason":"stop"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer func() {
		close(unblockServer)
		provider.Close()
	}()

	a := birthApp(t, providerEntry{
		Name:         "Local",
		APIType:      "openai",
		URL:          provider.URL + "/v1",
		APIKey:       "stored-birth-key",
		DefaultModel: "birth-model",
		Default:      true,
	})
	a.cfg.Genesis.AgentMemory = &AgentMemoryConfig{Off: true}
	a.cfg.Certificate.ServerURL = "none"
	t.Cleanup(func() { stopApp(t, a) })
	if _, err := saveConfig(a.cfg); err != nil {
		t.Fatal(err)
	}

	firstReturned := make(chan error, 1)
	var handlerCalls atomic.Int32
	h := a.buildFirstbootHandler()
	origGenesis := h.HandleGenesis
	h.HandleGenesis = func(ctx context.Context, req *dashboard.GenesisRequest) (string, error) {
		n := handlerCalls.Add(1)
		resp, err := origGenesis(ctx, req)
		if n == 1 {
			firstReturned <- err
		}
		return resp, err
	}

	srv := dashboard.New("127.0.0.1", 0, h)
	a.dashboard = srv
	addr, err := srv.Start(t.TempDir())
	if err != nil {
		t.Fatalf("dashboard Start: %v", err)
	}

	httpClient := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	dial := func() *websocket.Conn {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		c, _, err := websocket.Dial(ctx, "wss://"+addr+"/ws?interaction_version=1", &websocket.DialOptions{
			HTTPClient: httpClient,
			HTTPHeader: http.Header{"Origin": []string{"https://" + addr}},
		})
		if err != nil {
			t.Fatalf("dial ws: %v", err)
		}
		return c
	}
	sendGenesis := func(c *websocket.Conn, reqID string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		b, err := json.Marshal(dashboard.ClientMessage{
			Type:      "genesis",
			RequestID: reqID,
			Genesis: &dashboard.GenesisRequest{
				Provider: "Local",
				Endpoint: provider.URL + "/v1",
				Model:    "birth-model",
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Write(ctx, websocket.MessageText, b); err != nil {
			t.Fatalf("write genesis %s: %v", reqID, err)
		}
	}

	// 1. Start birth on conn1 and wait until the pre-mint founding LLM call is blocked.
	conn1 := dial()
	sendGenesis(conn1, "gen-drop-1")
	select {
	case <-chatEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("first HandleGenesis did not reach pre-mint /v1/chat/completions")
	}

	// 2. Real socket close during the blocked pre-mint call must cancel HandleGenesis.
	_ = conn1.Close(websocket.StatusNormalClosure, "client dropped")
	select {
	case <-chatCancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("pre-mint /v1/chat/completions did not observe cancellation on socket close")
	}
	select {
	case firstErr := <-firstReturned:
		if firstErr == nil {
			t.Fatal("expected cancelled pre-mint birth to return an error, got nil")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("first HandleGenesis did not return after socket close")
	}
	// Wait for the background wsGenesis goroutine (including releaseGenesis) to exit.
	a.bgWG.Wait()

	// 3. No ledger exists on disk after the cancelled pre-mint birth.
	if _, err := os.Stat(a.cfg.Identity.LedgerPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cancelled pre-mint birth left a ledger on disk (stat err=%v)", err)
	}
	if got := handlerCalls.Load(); got != 1 {
		t.Fatalf("handlerCalls after cancelled first birth = %d; want 1", got)
	}

	// 4. Next Begin on a new connection must be admitted (no stuck in-flight flag),
	//    counted once by the handler, and complete birth cleanly.
	conn2 := dial()
	defer conn2.Close(websocket.StatusNormalClosure, "")
	// Drain initial firstboot status on conn2.
	readFrame := func(c *websocket.Conn, timeout time.Duration) dashboard.ServerMessage {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		_, data, err := c.Read(ctx)
		if err != nil {
			t.Fatalf("read ws: %v", err)
		}
		var m dashboard.ServerMessage
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatalf("unmarshal %s: %v", data, err)
		}
		return m
	}
	for {
		m := readFrame(conn2, 3*time.Second)
		if m.Type == "status" {
			break
		}
	}

	// a.bgWG.Wait() above already joined the first wsGenesis goroutine, so
	// genesisInFlight must be cleared and this single Begin must be admitted.
	var gotStatus, gotResponse bool
	sendGenesis(conn2, "gen-retry-2")
	for !gotResponse {
		m := readFrame(conn2, 10*time.Second)
		switch m.Type {
		case "error":
			t.Fatalf("next Begin after disconnect was unexpectedly refused: %+v", m)
		case "status":
			if m.Stats != nil && m.Stats.Born {
				gotStatus = true
			}
		case "response":
			if !gotStatus {
				t.Fatalf("greeting response arrived before born=true status: %+v", m)
			}
			if !m.Done || m.Message != "Born cleanly after disconnect." {
				t.Fatalf("unexpected birth response: %+v", m)
			}
			gotResponse = true
		}
	}

	if got := handlerCalls.Load(); got != 2 {
		t.Fatalf("handlerCalls after next Begin = %d; want 2 (1 cancelled + 1 admitted)", got)
	}
	if _, err := os.Stat(a.cfg.Identity.LedgerPath); err != nil {
		t.Fatalf("expected ledger to exist after second Begin succeeded: %v", err)
	}
}
