package app

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/identity"
	"github.com/aiii-dot-id/aii-os/internal/limits"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

const writeTestSession = "ws_write"

func directLeg(t *testing.T, endpoint string) (*store.Store, func() error) {
	t.Helper()
	a, st, ex := legFixture(t, endpoint, AgencyConfig{
		MaxToolRounds: limits.Of(6), SubagentMaxToolRounds: limits.Of(6),
		SubagentMaxToolCalls: limits.Of(64), SubagentMaxLegs: limits.Of(4), SubagentWallSeconds: 5,
	})
	ex.Stop()
	req := identity.SubagentRequest{SessionID: writeTestSession, Goal: "count the beans", Depth: 1, WallSeconds: 5, Context: "folded"}
	if err := st.StartWorkSession(t.Context(), req.SessionID, store.SubagentDescription(req.Goal)); err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	item := store.WorkItem{Kind: identity.SubagentWorkKind, Payload: string(payload), MaxRetries: 3}
	return st, func() error { return (&subagentHandler{a: a}).RunWork(t.Context(), &item) }
}

func legWriteState(t *testing.T, st *store.Store) (*store.WorkSession, int, int) {
	t.Helper()
	ws, err := st.WorkSessionByID(writeTestSession)
	if err != nil || ws == nil {
		t.Fatalf("read child session: %v, %v", ws, err)
	}
	leg, err := st.WorkSessionStartedLeg(writeTestSession)
	if err != nil {
		t.Fatal(err)
	}
	var notices int
	if err := st.DB().QueryRow("SELECT COUNT(*) FROM outbox WHERE id = ?", "subagent_"+writeTestSession).Scan(&notices); err != nil {
		t.Fatal(err)
	}
	return ws, leg, notices
}

func answeredLeg(t *testing.T, onRequest func()) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		onRequest()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"c","model":"fake-child","choices":[{"index":0,"message":{"role":"assistant","content":"served: counted beans"},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":5,"total_tokens":105}}`)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestRunWorkRefusedStartMarkerLeavesFirstLegUnstarted(t *testing.T) {
	for _, block := range []bool{false, true} {
		t.Run(fmt.Sprintf("blocked=%t", block), func(t *testing.T) {
			var db atomic.Pointer[store.Store]
			var calls, firstMarker atomic.Int32
			firstMarker.Store(-1)
			url := answeredLeg(t, func() {
				calls.Add(1)
				n, err := db.Load().WorkSessionStartedLeg(writeTestSession)
				if err != nil {
					t.Errorf("read start marker inside model call: %v", err)
					return
				}
				firstMarker.CompareAndSwap(-1, int32(n))
			})
			st, run := directLeg(t, url)
			db.Store(st)
			if block {
				if _, err := st.DB().Exec(`CREATE TRIGGER refuse_start BEFORE UPDATE OF started_leg ON work_sessions
					WHEN OLD.id='ws_write' BEGIN SELECT RAISE(ABORT, 'fixture refused start marker'); END`); err != nil {
					t.Fatal(err)
				}
			}
			err := run()
			ws, leg, notices := legWriteState(t, st)
			if block {
				if err == nil || !strings.Contains(err.Error(), "subagent first call:") || !strings.Contains(err.Error(), "fixture refused start marker") {
					t.Fatalf("refused marker must return the first-call phase error: %v", err)
				}
				if leg != 0 || calls.Load() != 0 || notices != 0 || ws.Status != "delivered" || ws.Evidence != store.EvidenceNotRun {
					t.Fatalf("pre-start: marker=%d requests=%d notices=%d session=%+v", leg, calls.Load(), notices, ws)
				}
				return
			}
			if err != nil || calls.Load() != 1 || firstMarker.Load() != 1 || leg != 1 || notices != 1 || ws.Status != "delivered" || !strings.Contains(ws.Result, "counted beans") {
				t.Fatalf("unblocked marker: err=%v calls=%d marker at first call=%d stored=%d notices=%d session=%+v", err, calls.Load(), firstMarker.Load(), leg, notices, ws)
			}
		})
	}
}

func TestRunWorkRefusedContinuationDeliversPartial(t *testing.T) {
	for _, block := range []bool{false, true} {
		t.Run(fmt.Sprintf("blocked=%t", block), func(t *testing.T) {
			logs := logsink.CaptureForTest(t)
			srv, requests := boundedChild(t, fenceRound(700_010))
			st, run := directLeg(t, srv.URL)
			if block {
				if _, err := st.DB().Exec(`CREATE TRIGGER refuse_next BEFORE INSERT ON work_queue
					WHEN NEW.dedup_key='ws_write#2' BEGIN SELECT RAISE(ABORT, 'fixture refused second leg'); END`); err != nil {
					t.Fatal(err)
				}
			}
			if err := run(); err != nil {
				t.Fatal(err)
			}
			ws, leg, notices := legWriteState(t, st)
			var next int
			if err := st.DB().QueryRow("SELECT COUNT(*) FROM work_queue WHERE kind=? AND dedup_key=?", identity.SubagentWorkKind, writeTestSession+"#2").Scan(&next); err != nil {
				t.Fatal(err)
			}
			if leg != 1 || requests.Load() != 2 {
				t.Fatalf("fixture did not run one bounded leg and wrap up: marker=%d requests=%d", leg, requests.Load())
			}
			if block {
				if !logs.Contains("fixture refused second leg") {
					t.Fatal("fixture did not observe the refused successor insert")
				}
				if ws.Status != "delivered" || !strings.HasPrefix(ws.Result, "partial: UNFINISHED") || !strings.Contains(ws.Result, "could not be enqueued") || notices != 1 || next != 0 {
					t.Fatalf("refused continuation must deliver a partial result once: notices=%d successors=%d session=%+v", notices, next, ws)
				}
				return
			}
			if ws.Status != "active" || notices != 0 || next != 1 {
				t.Fatalf("unblocked continuation: notices=%d successors=%d session=%+v", notices, next, ws)
			}
		})
	}
}

func TestRunWorkRefusedTerminalDeliveryCompletesWithoutNotice(t *testing.T) {
	for _, block := range []bool{false, true} {
		t.Run(fmt.Sprintf("blocked=%t", block), func(t *testing.T) {
			logs := logsink.CaptureForTest(t)
			var calls atomic.Int32
			st, run := directLeg(t, answeredLeg(t, func() { calls.Add(1) }))
			if block {
				if _, err := st.DB().Exec(`CREATE TRIGGER refuse_terminal BEFORE UPDATE OF status ON work_sessions
					WHEN OLD.id='ws_write' AND NEW.status='delivered' BEGIN SELECT RAISE(ABORT, 'fixture refused terminal delivery'); END`); err != nil {
					t.Fatal(err)
				}
			}
			if err := run(); err != nil {
				t.Fatalf("started leg must complete without asking for replay: %v", err)
			}
			ws, leg, notices := legWriteState(t, st)
			if calls.Load() != 1 || leg != 1 {
				t.Fatalf("fixture did not start exactly once: calls=%d marker=%d", calls.Load(), leg)
			}
			if block {
				if !logs.Contains("fixture refused terminal delivery") || ws.Status != "active" || ws.Result != "" || notices != 0 {
					t.Fatalf("terminal write refusal: notices=%d session=%+v logs=%s", notices, ws, logs.String())
				}
				return
			}
			if ws.Status != "delivered" || !strings.Contains(ws.Result, "counted beans") || notices != 1 {
				t.Fatalf("unblocked terminal delivery: notices=%d session=%+v", notices, ws)
			}
		})
	}
}
