package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

// an outbox query error in carryOutbox must not end a refresh
// silently — it must log a dashboard.error warning, and on an explicit outbox
// request (answer=true) send a correlated error frame back to the requesting
// client.
func TestOutboxRefreshErrorIsLoggedAndReportedNotSilent(t *testing.T) {
	wantErr := errors.New("outbox store locked")
	logs := logsink.CaptureForTest(t)

	var calls atomic.Int64
	s := New("127.0.0.1", 0, &WSHandler{
		TakeOutbox: func() ([]OutboxItem, func(bool), error) {
			calls.Add(1)
			return nil, nil, wantErr
		},
	})
	addr, err := s.Start(t.TempDir())
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer s.Shutdown(context.Background())

	conn := dialWS(t, addr)
	// Let connect-time carryOutbox (answer=false) complete and confirm it logged.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && calls.Load() == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	if calls.Load() == 0 {
		t.Fatal("connect-time TakeOutbox did not run")
	}

	// Explicit outbox refresh request must receive a correlated error frame.
	sendMsg(t, conn, ClientMessage{Type: "query", Query: "outbox", RequestID: "req-outbox-err"})

	readDeadline := time.Now().Add(2 * time.Second)
	var gotErr *ServerMessage
	for time.Now().Before(readDeadline) {
		rctx, cancel := context.WithTimeout(context.Background(), time.Until(readDeadline))
		_, data, err := conn.Read(rctx)
		cancel()
		if err != nil {
			break
		}
		var msg ServerMessage
		if json.Unmarshal(data, &msg) != nil {
			continue
		}
		if msg.Type == "error" && msg.RequestID == "req-outbox-err" {
			gotErr = &msg
			break
		}
	}
	if gotErr == nil {
		t.Fatal("explicit outbox refresh received no correlated error frame on TakeOutbox failure")
	}
	if !strings.Contains(gotErr.Message, wantErr.Error()) {
		t.Fatalf("outbox error message = %q, want %q", gotErr.Message, wantErr.Error())
	}
	if !strings.Contains(logs.String(), wantErr.Error()) {
		t.Fatalf("dashboard warning log did not record %q:\n%s", wantErr.Error(), logs.String())
	}
}
