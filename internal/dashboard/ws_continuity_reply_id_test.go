package dashboard

import (
	"context"
	"errors"
	"sync"
	"testing"
)

func TestContinuityQueryEchoesRequestIDAndBroadcastCarriesNone(t *testing.T) {
	var mu sync.Mutex
	cur := &ContinuityState{LedgerSeq: 7, AnchoredSeq: 7}
	var curErr error

	s := New("127.0.0.1", 0, &WSHandler{
		GetContinuity: func() (*ContinuityState, error) {
			mu.Lock()
			defer mu.Unlock()
			if curErr != nil {
				return nil, curErr
			}
			cp := *cur
			return &cp, nil
		},
	})
	addr, err := s.Start(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(context.Background())

	conn := dialWS(t, addr)

	sendMsg(t, conn, ClientMessage{Type: "query", Query: "continuity", RequestID: "cont-req-1"})
	got := drainUntil(t, conn, "continuity")
	if got.RequestID != "cont-req-1" {
		t.Fatalf("continuity query reply RequestID = %q, want %q", got.RequestID, "cont-req-1")
	}
	if got.Continuity == nil || got.Continuity.LedgerSeq != 7 {
		t.Fatalf("continuity query payload = %+v, want LedgerSeq=7", got.Continuity)
	}

	mu.Lock()
	cur = &ContinuityState{LedgerSeq: 8, Mode: "degraded_witness", DegradedWhy: "witness offline"}
	mu.Unlock()
	s.BroadcastContinuity()
	bc := drainUntil(t, conn, "continuity")
	if bc.RequestID != "" {
		t.Fatalf("BroadcastContinuity RequestID = %q, want empty", bc.RequestID)
	}
	if bc.Continuity == nil || bc.Continuity.LedgerSeq != 8 || bc.Continuity.Mode != "degraded_witness" {
		t.Fatalf("BroadcastContinuity payload = %+v, want LedgerSeq=8 degraded_witness", bc.Continuity)
	}

	sendMsg(t, conn, ClientMessage{Type: "query", Query: "continuity", RequestID: "cont-req-2"})
	got2 := drainUntil(t, conn, "continuity")
	if got2.RequestID != "cont-req-2" {
		t.Fatalf("second continuity query reply RequestID = %q, want %q", got2.RequestID, "cont-req-2")
	}

	mu.Lock()
	curErr = errors.New("continuity store unavailable")
	mu.Unlock()
	sendMsg(t, conn, ClientMessage{Type: "query", Query: "continuity", RequestID: "cont-req-err"})
	gotErr := drainUntil(t, conn, "error")
	if gotErr.RequestID != "cont-req-err" {
		t.Fatalf("continuity error reply RequestID = %q, want %q", gotErr.RequestID, "cont-req-err")
	}
}
