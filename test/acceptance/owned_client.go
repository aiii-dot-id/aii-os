//go:build acceptance

package main

import (
	"context"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/acceptance"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/interaction"
)

type ownedSession struct {
	raw        *session
	ctx        context.Context
	cancel     context.CancelFunc
	done       chan struct{}
	notify     chan struct{}
	seq        int
	mu         sync.Mutex
	frames     []dashboard.ServerMessage
	turnErrors []dashboard.ServerMessage
	responses  []dashboard.ServerMessage
	outboxSeen map[string]bool
	outboxIDs  []string
	readErr    error
}

func connectOwned(ctx context.Context, t target) (*ownedSession, error) {
	dctx, dcancel := context.WithTimeout(ctx, probeWait)
	raw, err := connect(dctx, t)
	dcancel()
	if err != nil {
		return nil, err
	}
	rctx, cancel := context.WithCancel(ctx)
	s := &ownedSession{
		raw:        raw,
		ctx:        rctx,
		cancel:     cancel,
		done:       make(chan struct{}),
		notify:     make(chan struct{}, 1),
		outboxSeen: map[string]bool{},
	}
	go s.readLoop()
	pctx, pcancel := context.WithTimeout(ctx, probeWait)
	_, err = s.probe(pctx)
	pcancel()
	if err != nil {
		s.close()
		return nil, fmt.Errorf("confirm dashboard registration: %w", err)
	}
	return s, nil
}

func (s *ownedSession) readLoop() {
	defer close(s.done)
	for {
		m, err := s.raw.read(s.ctx)
		s.mu.Lock()
		if err != nil {
			s.readErr = err
			s.mu.Unlock()
			s.signal()
			return
		}
		if m.Type == "outbox" {
			for _, item := range m.Outbox {
				if item.ID != "" && !s.outboxSeen[item.ID] {
					s.outboxSeen[item.ID] = true
					s.outboxIDs = append(s.outboxIDs, item.ID)
				}
			}
		}
		if m.Type == "error" && m.TurnRef != nil {
			s.turnErrors = append(s.turnErrors, m)
		}
		if m.Type == "response" && m.Done {
			s.responses = append(s.responses, m)
		}
		s.frames = append(s.frames, m)
		s.mu.Unlock()
		s.signal()
	}
}

func (s *ownedSession) signal() {
	select {
	case s.notify <- struct{}{}:
	default:
	}
}

func (s *ownedSession) close() {
	if s == nil {
		return
	}
	s.cancel()
	s.raw.close()
	<-s.done
}

func (s *ownedSession) outboxSnapshot() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.outboxIDs) == 0 {
		return nil
	}
	return append([]string(nil), s.outboxIDs...)
}

func (s *ownedSession) nextID(prefix string) string {
	s.seq++
	return prefix + "-" + strconv.Itoa(s.seq)
}

func (s *ownedSession) waitFrame(ctx context.Context, match func(dashboard.ServerMessage) bool) (dashboard.ServerMessage, error) {
	for {
		s.mu.Lock()
		for i, m := range s.frames {
			if match(m) {
				s.frames = append(s.frames[:i], s.frames[i+1:]...)
				s.mu.Unlock()
				return m, nil
			}
		}
		err := s.readErr
		s.mu.Unlock()
		if err != nil {
			return dashboard.ServerMessage{}, err
		}
		select {
		case <-ctx.Done():
			return dashboard.ServerMessage{}, ctx.Err()
		case <-s.notify:
		}
	}
}

func (s *ownedSession) probe(ctx context.Context) (bool, error) {
	id := s.nextID("probe")
	if err := s.raw.send(ctx, dashboard.ClientMessage{Type: "probe", RequestID: id}); err != nil {
		return false, err
	}
	m, err := s.waitFrame(ctx, func(m dashboard.ServerMessage) bool {
		return m.Type == "probe" && m.RequestID == id
	})
	if err != nil {
		return false, err
	}
	return m.TurnActive, nil
}

func formatLocation(loc *interaction.Location) string {
	if loc == nil || loc.ID == "" {
		return ""
	}
	return fmt.Sprintf("%s/%s/%s/%s", loc.Identity, loc.Source, loc.Incarnation, loc.ID)
}

func (s *ownedSession) chatWithReceipt(ctx context.Context, id, text string) (string, string, error) {
	if err := s.raw.send(ctx, dashboard.ClientMessage{Type: "chat", Message: text, RequestID: id}); err != nil {
		d, err := transportOr(ctx, err)
		return d, "", err
	}
	var ack string
	var receipt *dashboard.ChatRecording
	for {
		m, err := s.waitFrame(ctx, func(m dashboard.ServerMessage) bool {
			return m.RequestID == id && (m.Type == "chat_ack" || m.Type == "chat_receipt" || m.Type == "error")
		})
		if err != nil {
			d, err := transportOr(ctx, err)
			return d, "", err
		}
		switch m.Type {
		case "chat_ack":
			ack = m.Message
		case "chat_receipt":
			receipt = m.ChatRecording
			if receipt == nil {
				receipt = &dashboard.ChatRecording{}
			}
		case "error":
			return acceptance.Refused, "", nil
		}
		switch {
		case ack == "refused":
			return acceptance.Refused, "", nil
		case receipt != nil && receipt.Error == nil && receipt.Ref != nil:
			return acceptance.Recorded, formatLocation(receipt.Ref), nil
		case receipt != nil && ack == "accepted":
			return acceptance.Unconfirmed, "", nil
		}
	}
}

func isProviderTurnFailure(code string) bool {
	switch code {
	case "provider_failed", "provider_timeout", "provider_rate_limited", "provider_quota_limited":
		return true
	}
	return false
}

func (s *ownedSession) awaitTurnFailure(ctx context.Context, reqID, receiptRef string, poll time.Duration) (dashboard.ServerMessage, error) {
	quiet := 0
	for {
		s.mu.Lock()
		for i, m := range s.turnErrors {
			if formatLocation(m.TurnRef) == receiptRef {
				s.turnErrors = append(s.turnErrors[:i], s.turnErrors[i+1:]...)
				s.mu.Unlock()
				if m.RequestID != "" && m.RequestID != reqID {
					return dashboard.ServerMessage{}, fmt.Errorf("terminal error request_id %q disagrees with %q", m.RequestID, reqID)
				}
				if !isProviderTurnFailure(m.TurnFailure) {
					return dashboard.ServerMessage{}, fmt.Errorf("terminal error turn_failure %q is not a provider failure", m.TurnFailure)
				}
				return m, nil
			}
		}
		readErr := s.readErr
		s.mu.Unlock()
		if readErr != nil {
			return dashboard.ServerMessage{}, readErr
		}
		pctx, cancel := context.WithTimeout(ctx, probeWait)
		active, err := s.probe(pctx)
		cancel()
		if err != nil {
			return dashboard.ServerMessage{}, err
		}
		if !active {
			quiet++
			if quiet >= restSettle {

				s.mu.Lock()
				for _, m := range s.turnErrors {
					if formatLocation(m.TurnRef) == receiptRef && isProviderTurnFailure(m.TurnFailure) && (m.RequestID == "" || m.RequestID == reqID) {
						s.mu.Unlock()
						return m, nil
					}
				}
				s.mu.Unlock()
				return dashboard.ServerMessage{}, fmt.Errorf("turn %s ended without a matching terminal provider failure for %s", reqID, receiptRef)
			}
		} else {
			quiet = 0
		}
		select {
		case <-ctx.Done():
			return dashboard.ServerMessage{}, ctx.Err()
		case <-s.notify:
		case <-time.After(poll):
		}
	}
}

func (s *ownedSession) backups(ctx context.Context, req dashboard.ContinuityRequest) (dashboard.ContinuityReply, error) {
	id := s.nextID("backups-" + req.Action)
	if err := s.raw.send(ctx, dashboard.ClientMessage{Type: "backups", RequestID: id, Backups: &req}); err != nil {
		return dashboard.ContinuityReply{}, err
	}
	m, err := s.waitFrame(ctx, func(m dashboard.ServerMessage) bool {
		return m.RequestID == id && (m.Type == "backups" || m.Type == "error")
	})
	if err != nil {
		return dashboard.ContinuityReply{}, err
	}
	if m.Type == "error" {
		return dashboard.ContinuityReply{}, fmt.Errorf("backups %s refused: %s", req.Action, m.Message)
	}
	if m.Backups == nil {
		return dashboard.ContinuityReply{}, fmt.Errorf("backups %s returned empty reply", req.Action)
	}
	return *m.Backups, nil
}
