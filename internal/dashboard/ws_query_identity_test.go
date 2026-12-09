package dashboard

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
)

func TestIdentityQueryEchoesRequestID(t *testing.T) {
	var failNext atomic.Bool
	s := New("127.0.0.1", 0, &WSHandler{
		GetIdentity: func() (*IdentityState, error) {
			if failNext.Load() {
				return nil, errors.New("the note to the operator: read failed")
			}
			return &IdentityState{Synthesis: "ok"}, nil
		},
	})
	addr, err := s.Start(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(context.Background())
	conn := dialWS(t, addr)

	sendMsg(t, conn, ClientMessage{Type: "query", Query: "identity", RequestID: "id-req-1"})
	m := drainUntil(t, conn, "identity")
	if m.RequestID != "id-req-1" || m.Identity == nil || m.Identity.Synthesis != "ok" {
		t.Fatalf("identity reply did not echo RequestID: got req=%q id=%+v", m.RequestID, m.Identity)
	}

	failNext.Store(true)
	sendMsg(t, conn, ClientMessage{Type: "query", Query: "identity", RequestID: "id-req-2"})
	em := drainUntil(t, conn, "error")
	if em.RequestID != "id-req-2" || em.Message != "the note to the operator: read failed" {
		t.Fatalf("identity error did not echo RequestID: got req=%q msg=%q", em.RequestID, em.Message)
	}
}
