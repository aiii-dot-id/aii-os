package dashboard

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
)

var keptNoticeWrite atomic.Pointer[func(conn carrier, ev VoiceEvent)]

var refusalWritten atomic.Pointer[func(id string)]

type voiceOpeningKey struct{}

func WithVoiceOpening(ctx context.Context, note func(id string)) context.Context {
	return context.WithValue(ctx, voiceOpeningKey{}, note)
}

func VoiceOpening(ctx context.Context, id string) {
	if note, ok := ctx.Value(voiceOpeningKey{}).(func(string)); ok && note != nil {
		note(id)
	}
}

type noticeKey struct{ session, typ string }

type keptVoiceNotice struct {
	ev       VoiceEvent
	snapshot map[carrier]bool
	owed     bool
	taken    bool
}

type heldVoice struct {
	holder  carrier
	retired bool

	refusedWith string

	refusing bool
}

type voiceNotices struct {
	mu      sync.Mutex
	held    map[string]*heldVoice
	notices map[noticeKey]*keptVoiceNotice

	leaving map[carrier]bool
}

func (vn *voiceNotices) initLocked() {
	if vn.held == nil {
		vn.held = map[string]*heldVoice{}
		vn.notices = map[noticeKey]*keptVoiceNotice{}
	}
	if vn.leaving == nil {
		vn.leaving = map[carrier]bool{}
	}
}

func (s *Server) noteVoiceHeld(id string, conn carrier) {
	vn := &s.voiceNotices
	vn.mu.Lock()
	defer vn.mu.Unlock()
	vn.initLocked()
	if vn.leaving[conn] {
		conn = nil
	}
	if h := vn.held[id]; h != nil {
		h.holder = conn
		return
	}
	vn.held[id] = &heldVoice{holder: conn}
}

func (s *Server) beginVoiceRefusal(id string) {
	vn := &s.voiceNotices
	vn.mu.Lock()
	defer vn.mu.Unlock()
	if h := vn.held[id]; h != nil {
		h.refusing = true
	}
}

func (s *Server) endVoiceRefusal(id, reason string, landed bool) {
	vn := &s.voiceNotices
	vn.mu.Lock()
	h := vn.held[id]
	if h == nil {
		vn.mu.Unlock()
		return
	}
	h.refusing = false
	if landed {
		h.refusedWith = reason
	}
	key := noticeKey{session: id, typ: "host_fault"}
	n := vn.notices[key]
	if n == nil || !n.owed || n.taken {
		vn.mu.Unlock()
		return
	}
	if vn.refusalCoversLocked(key, n) {
		vn.settleLocked(key, n)
		vn.mu.Unlock()
		return
	}
	vn.mu.Unlock()
	s.deliverOwed(key, n)
}

func (vn *voiceNotices) refusalCoversLocked(key noticeKey, n *keptVoiceNotice) bool {
	h := vn.held[key.session]
	return key.session != "" && key.typ == "host_fault" && h != nil && h.refusedWith != "" && strings.Contains(h.refusedWith, n.ev.Reason)
}

func (s *Server) voiceHolderGone(conn carrier) {
	vn := &s.voiceNotices
	vn.mu.Lock()
	defer vn.mu.Unlock()
	vn.initLocked()
	vn.leaving[conn] = true
	for _, h := range vn.held {
		if h.holder == conn {
			h.holder = nil
		}
	}
}

func (s *Server) voiceConnForgotten(conn carrier) {
	vn := &s.voiceNotices
	vn.mu.Lock()
	defer vn.mu.Unlock()
	delete(vn.leaving, conn)
}

func (s *Server) VoiceSessionRetired(id string) {
	vn := &s.voiceNotices
	vn.mu.Lock()
	defer vn.mu.Unlock()
	if h := vn.held[id]; h != nil {
		h.retired = true
		vn.dropSettledLocked(id)
	}
}

func (vn *voiceNotices) dropSettledLocked(id string) {
	h := vn.held[id]
	if h == nil || !h.retired {
		return
	}
	for k := range vn.notices {
		if k.session == id {
			return
		}
	}
	delete(vn.held, id)
}

func (s *Server) keptNotice(ev VoiceEvent) (noticeKey, bool) {
	if ev.SessionID == "" {
		return noticeKey{typ: ev.Type}, ev.Type == "failed" || ev.Type == "host_fault"
	}
	if ev.Type != "failure" && ev.Type != "host_fault" {
		return noticeKey{}, false
	}
	vn := &s.voiceNotices
	vn.mu.Lock()
	defer vn.mu.Unlock()
	return noticeKey{session: ev.SessionID, typ: ev.Type}, vn.held[ev.SessionID] != nil
}

func (s *Server) writeKept(conn carrier, ev VoiceEvent) bool {
	if hook := keptNoticeWrite.Load(); hook != nil {
		(*hook)(conn, ev)
	}
	return s.fanOut(context.Background(), []carrier{conn}, ServerMessage{Type: "voice_event", VoiceEvent: &ev})
}

func (s *Server) sayKeptNotice(key noticeKey, ev VoiceEvent) {
	conns := s.conns(nil)
	n := &keptVoiceNotice{ev: ev, snapshot: make(map[carrier]bool, len(conns))}
	for _, c := range conns {
		n.snapshot[c] = true
	}
	vn := &s.voiceNotices
	vn.mu.Lock()
	vn.initLocked()
	var holder carrier
	reached := false
	if h := vn.held[key.session]; key.session != "" && h != nil {
		holder = h.holder

		reached = key.typ == "host_fault" && h.refusedWith != "" && strings.Contains(h.refusedWith, ev.Reason)
	}
	vn.notices[key] = n
	vn.mu.Unlock()
	for _, c := range conns {
		if s.writeKept(c, ev) && c == holder {
			reached = true
		}
	}
	vn.mu.Lock()

	if reached || vn.refusalCoversLocked(key, n) {
		vn.settleLocked(key, n)
		vn.mu.Unlock()
		return
	}
	n.owed = true
	vn.mu.Unlock()
	s.deliverOwed(key, n)
}

func (vn *voiceNotices) settleLocked(key noticeKey, n *keptVoiceNotice) {
	if vn.notices[key] == n {
		delete(vn.notices, key)
	}
	vn.dropSettledLocked(key.session)
}

func (vn *voiceNotices) takeOwed(key noticeKey, n *keptVoiceNotice, conn carrier) bool {
	vn.mu.Lock()
	defer vn.mu.Unlock()
	if vn.notices[key] != n || !n.owed || n.taken || n.snapshot[conn] {
		return false
	}

	if h := vn.held[key.session]; key.session != "" && key.typ == "host_fault" && h != nil && h.refusing {
		return false
	}
	n.taken = true
	return true
}

func (s *Server) deliverOwed(key noticeKey, n *keptVoiceNotice) {
	vn := &s.voiceNotices
	for {
		var to carrier
		for _, c := range s.conns(nil) {
			if vn.takeOwed(key, n, c) {
				to = c
				break
			}
		}
		if to == nil {
			return
		}
		landed := s.writeKept(to, n.ev)
		vn.mu.Lock()
		n.taken = false
		if landed || vn.refusalCoversLocked(key, n) {
			vn.settleLocked(key, n)
			vn.mu.Unlock()
			return
		}
		vn.mu.Unlock()
	}
}

func (s *Server) replayOwedVoiceNotices(conn carrier) {
	vn := &s.voiceNotices
	vn.mu.Lock()
	type kept struct {
		key noticeKey
		n   *keptVoiceNotice
	}
	var owed []kept
	for k, n := range vn.notices {
		owed = append(owed, kept{k, n})
	}
	vn.mu.Unlock()
	for _, o := range owed {
		if !vn.takeOwed(o.key, o.n, conn) {
			continue
		}
		landed := s.writeKept(conn, o.n.ev)
		vn.mu.Lock()
		o.n.taken = false
		if landed || vn.refusalCoversLocked(o.key, o.n) {
			vn.settleLocked(o.key, o.n)
			vn.mu.Unlock()
			continue
		}
		vn.mu.Unlock()
		s.deliverOwed(o.key, o.n)
	}
}

func (s *Server) connectionGone(conn carrier, cl *wsClient) {
	s.voiceHolderGone(conn)
	s.dropVoiceSession(cl)
	s.forgetConn(conn)
	s.voiceConnForgotten(conn)
	if cl != nil {
		s.forgetVoiceSessions(cl.takeOpened())
	}
}
