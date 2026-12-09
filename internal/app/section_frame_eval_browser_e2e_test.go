package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func (c *cdp) noteTargetEvent(data []byte) {
	var ev struct {
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if json.Unmarshal(data, &ev) != nil {
		return
	}
	switch ev.Method {
	case "Target.attachedToTarget":
		var a struct {
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal(ev.Params, &a) == nil && a.SessionID != "" {
			if c.attached == nil {
				c.attached = map[string]bool{}
			}
			c.attached[a.SessionID] = true
		}
	case "Target.detachedFromTarget":
		var d struct {
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal(ev.Params, &d) == nil && d.SessionID != "" {
			delete(c.attached, d.SessionID)
		}
	}
}

func (c *cdp) inSession(session, method string, params map[string]any, budget time.Duration) (json.RawMessage, error) {
	c.seq++
	id := c.seq
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	msg := map[string]any{"id": id, "method": method, "params": params}
	if session != "" {
		msg["sessionId"] = session
	}
	req, err := json.Marshal(msg)
	if err != nil {
		return nil, err
	}
	if err := c.conn.Write(ctx, websocket.MessageText, req); err != nil {
		return nil, fmt.Errorf("cdp write: %w", err)
	}
	for {
		_, data, err := c.conn.Read(ctx)
		if err != nil {
			return nil, fmt.Errorf("cdp read: %w", err)
		}
		c.noteTargetEvent(data)
		var resp struct {
			ID     int             `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(data, &resp) != nil {
			continue
		}
		if resp.ID != id {
			continue
		}
		if resp.Error != nil {
			return nil, fmt.Errorf("cdp: %s", resp.Error.Message)
		}
		return resp.Result, nil
	}
}

func (c *cdp) evalInFrame(part, expr string, budget time.Duration) (string, error) {
	deadline := time.Now().Add(budget)
	remaining := func(cap time.Duration) time.Duration {
		rem := time.Until(deadline)
		if rem <= 0 {
			return 0
		}
		if cap > 0 && rem > cap {
			return cap
		}
		return rem
	}
	session := ""
	for session == "" {
		attachBudget := remaining(5 * time.Second)
		if attachBudget <= 0 {
			return "", fmt.Errorf("no frame at %q in %s (attached: %v)", part, budget, c.attached)
		}
		if _, err := c.inSession("", "Target.setAutoAttach", map[string]any{"autoAttach": true, "waitForDebuggerOnStart": false, "flatten": true}, attachBudget); err != nil {
			if !time.Now().Before(deadline) {
				return "", fmt.Errorf("no frame at %q in %s (attached: %v): %w", part, budget, c.attached, err)
			}
			return "", err
		}

		sessions := make([]string, 0, len(c.attached))
		for s := range c.attached {
			sessions = append(sessions, s)
		}
		sort.Strings(sessions)
		for _, s := range sessions {
			if !c.attached[s] {
				continue
			}
			probeBudget := remaining(5 * time.Second)
			if probeBudget <= 0 {
				return "", fmt.Errorf("no frame at %q in %s (attached: %v)", part, budget, c.attached)
			}
			res, err := c.inSession(s, "Runtime.evaluate", map[string]any{"expression": "location.href", "returnByValue": true}, probeBudget)
			if err == nil && c.attached[s] && strings.Contains(string(res), part) {
				session = s
				break
			}
			if !time.Now().Before(deadline) {
				return "", fmt.Errorf("no frame at %q in %s (attached: %v)", part, budget, c.attached)
			}
		}
		if session != "" {
			break
		}
		wait := remaining(100 * time.Millisecond)
		if wait <= 0 {
			return "", fmt.Errorf("no frame at %q in %s (attached: %v)", part, budget, c.attached)
		}
		time.Sleep(wait)
	}
	finalRem := time.Until(deadline)
	if finalRem <= 0 {
		return "", fmt.Errorf("no frame at %q in %s (attached: %v)", part, budget, c.attached)
	}
	res, err := c.inSession(session, "Runtime.evaluate", map[string]any{"expression": expr, "returnByValue": true, "awaitPromise": true}, finalRem+5*time.Second)
	if err != nil {
		return "", err
	}
	var out struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	if err := json.Unmarshal(res, &out); err != nil {
		return "", err
	}
	if out.ExceptionDetails != nil {
		return "", fmt.Errorf("frame threw: %s", out.ExceptionDetails.Text)
	}
	return out.Result.Value, nil
}

type mockCDPSwap struct {
	matchMethod  string
	matchSession string
	matchExpr    string
	oldSession   string
	newSession   string
	newURL       string
}

type mockCDPServer struct {
	mu             sync.Mutex
	active         map[string]string
	autoAttached   bool
	pendingSwap    *mockCDPSwap
	probedDetached []string
	evalSessions   []string
	delayAttach    time.Duration
	delayProbe     time.Duration
	srv            *httptest.Server
}

func newMockCDPServer(t *testing.T, initial map[string]string) (*mockCDPServer, *cdp) {
	t.Helper()
	m := &mockCDPServer{active: map[string]string{}}
	for k, v := range initial {
		m.active[k] = v
	}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "")
		ctx := r.Context()
		writeMsg := func(v any) error {
			b, err := json.Marshal(v)
			if err != nil {
				return err
			}
			return conn.Write(ctx, websocket.MessageText, b)
		}
		for {
			_, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var req struct {
				ID        int             `json:"id"`
				SessionID string          `json:"sessionId"`
				Method    string          `json:"method"`
				Params    json.RawMessage `json:"params"`
			}
			if json.Unmarshal(data, &req) != nil {
				continue
			}
			var expr string
			if req.Method == "Runtime.evaluate" {
				var ep struct {
					Expression string `json:"expression"`
				}
				_ = json.Unmarshal(req.Params, &ep)
				expr = ep.Expression
			}

			m.mu.Lock()
			var swapToEmit *mockCDPSwap
			if sw := m.pendingSwap; sw != nil &&
				req.Method == sw.matchMethod &&
				req.SessionID == sw.matchSession &&
				(sw.matchExpr == "" || expr == sw.matchExpr) {
				swapToEmit = sw
				m.pendingSwap = nil
				delete(m.active, sw.oldSession)
				m.active[sw.newSession] = sw.newURL
			}
			m.mu.Unlock()

			if swapToEmit != nil {
				_ = writeMsg(map[string]any{
					"method": "Target.detachedFromTarget",
					"params": map[string]any{"sessionId": swapToEmit.oldSession},
				})
				_ = writeMsg(map[string]any{
					"method": "Target.attachedToTarget",
					"params": map[string]any{"sessionId": swapToEmit.newSession},
				})
			}

			switch req.Method {
			case "Target.setAutoAttach":
				m.mu.Lock()
				delayAttach := m.delayAttach
				m.mu.Unlock()
				if delayAttach > 0 {
					select {
					case <-time.After(delayAttach):
					case <-ctx.Done():
						return
					}
				}
				m.mu.Lock()
				var announce []string
				if !m.autoAttached {
					m.autoAttached = true
					for sid := range m.active {
						announce = append(announce, sid)
					}
				}
				m.mu.Unlock()
				for _, sid := range announce {
					_ = writeMsg(map[string]any{
						"method": "Target.attachedToTarget",
						"params": map[string]any{"sessionId": sid},
					})
				}
				_ = writeMsg(map[string]any{"id": req.ID, "result": map[string]any{}})
			case "Runtime.evaluate":
				if req.SessionID == "" {
					_ = writeMsg(map[string]any{
						"id": req.ID,
						"result": map[string]any{
							"result": map[string]any{"type": "string", "value": "page:" + expr},
						},
					})
					continue
				}
				m.mu.Lock()
				m.evalSessions = append(m.evalSessions, req.SessionID)
				href, ok := m.active[req.SessionID]
				if !ok && (swapToEmit == nil || swapToEmit.oldSession != req.SessionID) {
					m.probedDetached = append(m.probedDetached, req.SessionID)
				}
				m.mu.Unlock()
				if !ok && (swapToEmit == nil || swapToEmit.oldSession != req.SessionID) {
					_ = writeMsg(map[string]any{
						"id":    req.ID,
						"error": map[string]any{"message": "Session with given id not found."},
					})
					continue
				}
				val := req.SessionID + ":" + expr
				if expr == "location.href" {
					m.mu.Lock()
					delayProbe := m.delayProbe
					m.mu.Unlock()
					if delayProbe > 0 {
						select {
						case <-time.After(delayProbe):
						case <-ctx.Done():
							return
						}
					}
					val = href
				}
				_ = writeMsg(map[string]any{
					"id": req.ID,
					"result": map[string]any{
						"result": map[string]any{"type": "string", "value": val},
					},
				})
			default:
				_ = writeMsg(map[string]any{"id": req.ID, "result": map[string]any{}})
			}
		}
	}))
	t.Cleanup(m.srv.Close)
	wsURL := "ws" + strings.TrimPrefix(m.srv.URL, "http")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("mock cdp dial: %v", err)
	}
	t.Cleanup(func() { conn.Close(websocket.StatusNormalClosure, "") })
	return m, &cdp{conn: conn}
}

func (m *mockCDPServer) scheduleSwap(sw mockCDPSwap) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pendingSwap = &sw
}

func (m *mockCDPServer) snapshotProbedDetached() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, len(m.probedDetached))
	copy(out, m.probedDetached)
	return out
}

func (m *mockCDPServer) snapshotEvalSessions() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, len(m.evalSessions))
	copy(out, m.evalSessions)
	return out
}

func TestEvalInFrameTracksSessionsAcrossCallsAndCommands(t *testing.T) {
	const about = "/built-in-sections/about/"
	const aboutURL = "http://127.0.0.1:41675/built-in-sections/about/"

	t.Run("repeat_eval_single_attach_announcement", func(t *testing.T) {
		_, page := newMockCDPServer(t, map[string]string{"s1": aboutURL})
		for i, expr := range []string{"read-card", "type-cue", "read-recall"} {
			got, err := page.evalInFrame(about, expr, 400*time.Millisecond)
			if err != nil {
				t.Fatalf("evalInFrame call %d (%s) failed: %v", i+1, expr, err)
			}
			if want := "s1:" + expr; got != want {
				t.Fatalf("evalInFrame call %d got %q, want %q", i+1, got, want)
			}
		}
	})

	t.Run("detach_and_replace_during_other_commands", func(t *testing.T) {
		cases := []struct {
			name    string
			trigger func(t *testing.T, m *mockCDPServer, page *cdp, oldS, newS string)
		}{
			{
				name: "command",
				trigger: func(t *testing.T, m *mockCDPServer, page *cdp, oldS, newS string) {
					m.scheduleSwap(mockCDPSwap{matchMethod: "Page.nop", oldSession: oldS, newSession: newS, newURL: aboutURL})
					if _, err := page.command("Page.nop", map[string]any{}, 2*time.Second); err != nil {
						t.Fatalf("command: %v", err)
					}
				},
			},
			{
				name: "eval",
				trigger: func(t *testing.T, m *mockCDPServer, page *cdp, oldS, newS string) {
					m.scheduleSwap(mockCDPSwap{matchMethod: "Runtime.evaluate", matchExpr: "page-ping", oldSession: oldS, newSession: newS, newURL: aboutURL})
					if got, err := page.eval("page-ping", false, 2*time.Second); err != nil || got != "page:page-ping" {
						t.Fatalf("eval: got=%q err=%v", got, err)
					}
				},
			},
			{
				name: "commandIn",
				trigger: func(t *testing.T, m *mockCDPServer, page *cdp, oldS, newS string) {
					m.scheduleSwap(mockCDPSwap{matchMethod: "Page.nopIn", matchSession: "aux", oldSession: oldS, newSession: newS, newURL: aboutURL})
					if _, err := page.commandIn("aux", "Page.nopIn", map[string]any{}, 2*time.Second); err != nil {
						t.Fatalf("commandIn: %v", err)
					}
				},
			},
			{
				name: "call",
				trigger: func(t *testing.T, m *mockCDPServer, page *cdp, oldS, newS string) {
					m.scheduleSwap(mockCDPSwap{matchMethod: "Input.nop", oldSession: oldS, newSession: newS, newURL: aboutURL})
					if err := page.call("Input.nop", map[string]any{}, 2*time.Second); err != nil {
						t.Fatalf("call: %v", err)
					}
				},
			},
			{
				name: "evalInFrame_final_eval",
				trigger: func(t *testing.T, m *mockCDPServer, page *cdp, oldS, newS string) {
					m.scheduleSwap(mockCDPSwap{matchMethod: "Runtime.evaluate", matchSession: oldS, matchExpr: "trigger-swap", oldSession: oldS, newSession: newS, newURL: aboutURL})
					got, err := page.evalInFrame(about, "trigger-swap", 400*time.Millisecond)
					if err != nil || got != oldS+":trigger-swap" {
						t.Fatalf("trigger evalInFrame: got=%q err=%v", got, err)
					}
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				oldS, newS := "s-"+tc.name+"-1", "s-"+tc.name+"-2"
				m, page := newMockCDPServer(t, map[string]string{oldS: aboutURL})
				got, err := page.evalInFrame(about, "initial", 400*time.Millisecond)
				if err != nil || got != oldS+":initial" {
					t.Fatalf("initial evalInFrame: got=%q err=%v", got, err)
				}
				tc.trigger(t, m, page, oldS, newS)
				got, err = page.evalInFrame(about, "after-swap", 400*time.Millisecond)
				if err != nil {
					t.Fatalf("post-swap evalInFrame failed: %v", err)
				}
				if want := newS + ":after-swap"; got != want {
					t.Fatalf("post-swap evalInFrame got %q, want %q", got, want)
				}
				if detached := m.snapshotProbedDetached(); len(detached) != 0 {
					t.Fatalf("detached session was still probed after Target.detachedFromTarget: %v", detached)
				}
			})
		}
	})

	t.Run("fresh_connection_inherits_no_prior_session", func(t *testing.T) {
		_, page1 := newMockCDPServer(t, map[string]string{"s-conn1": aboutURL})
		got, err := page1.evalInFrame(about, "first", 400*time.Millisecond)
		if err != nil || got != "s-conn1:first" {
			t.Fatalf("page1 evalInFrame: got=%q err=%v", got, err)
		}
		m2, page2 := newMockCDPServer(t, nil)
		_, err = page2.evalInFrame(about, "second", 250*time.Millisecond)
		if err == nil {
			t.Fatalf("fresh connection unexpectedly succeeded without any attached frame")
		}
		if !strings.Contains(err.Error(), `no frame at "/built-in-sections/about/"`) || !strings.Contains(err.Error(), "attached: map[]") {
			t.Fatalf("unexpected fresh connection error: %v", err)
		}
		if sessions := m2.snapshotEvalSessions(); len(sessions) != 0 {
			t.Fatalf("fresh connection probed unexpected sessions: %v", sessions)
		}
	})
}

func TestEvalInFrameRespectsCallerBudgetOnSlowTargets(t *testing.T) {
	const about = "/built-in-sections/about/"
	const aboutURL = "http://127.0.0.1:41675/built-in-sections/about/"

	t.Run("delayed_probe_times_out_within_budget", func(t *testing.T) {
		m, page := newMockCDPServer(t, map[string]string{"s-slow": aboutURL})
		m.mu.Lock()
		m.delayProbe = 1500 * time.Millisecond
		m.mu.Unlock()
		start := time.Now()
		_, err := page.evalInFrame(about, "read-card", 150*time.Millisecond)
		elapsed := time.Since(start)
		if err == nil {
			t.Fatalf("evalInFrame unexpectedly succeeded after %s on a 150ms budget", elapsed)
		}
		if elapsed > 600*time.Millisecond {
			t.Fatalf("slow probe overran 150ms caller budget: elapsed=%s err=%v", elapsed, err)
		}
	})

	t.Run("delayed_auto_attach_times_out_within_budget", func(t *testing.T) {
		m, page := newMockCDPServer(t, map[string]string{"s-slow": aboutURL})
		m.mu.Lock()
		m.delayAttach = 1500 * time.Millisecond
		m.mu.Unlock()
		start := time.Now()
		_, err := page.evalInFrame(about, "read-card", 150*time.Millisecond)
		elapsed := time.Since(start)
		if err == nil {
			t.Fatalf("evalInFrame unexpectedly succeeded after %s on a 150ms budget", elapsed)
		}
		if elapsed > 600*time.Millisecond {
			t.Fatalf("slow Target.setAutoAttach overran 150ms caller budget: elapsed=%s err=%v", elapsed, err)
		}
	})

	t.Run("polling_wait_capped_to_remaining_budget", func(t *testing.T) {
		_, page := newMockCDPServer(t, nil)
		start := time.Now()
		_, err := page.evalInFrame(about, "read-card", 40*time.Millisecond)
		elapsed := time.Since(start)
		if err == nil {
			t.Fatalf("evalInFrame unexpectedly succeeded without targets")
		}
		if elapsed > 90*time.Millisecond {
			t.Fatalf("polling sleep overran 40ms caller budget: elapsed=%s err=%v", elapsed, err)
		}
	})
}
