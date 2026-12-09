package dashboard

import "slices"

func (s *Server) LivePageVoiceSession(heard string) (string, []string) {
	if heard == "" {
		return "", nil
	}
	s.wsMu.Lock()
	clients := make([]*wsClient, 0, len(s.wsConns))
	for _, cl := range s.wsConns {
		clients = append(clients, cl)
	}
	s.wsMu.Unlock()
	return livePageSession(clients, heard)
}

const pageSessionsKept = 64

func (cl *wsClient) noteOpenedLocked(id string) []string {
	if !slices.Contains(cl.opened, id) {
		cl.opened = append(cl.opened, id)
	}
	if n := len(cl.opened) - pageSessionsKept; n > 0 {
		dropped := slices.Clone(cl.opened[:n])
		cl.opened = slices.Clone(cl.opened[n:])
		return dropped
	}
	return nil
}

func (cl *wsClient) takeOpened() []string {
	cl.vmu.Lock()
	defer cl.vmu.Unlock()
	ids := cl.opened
	cl.opened = nil
	return ids
}

func (s *Server) SetVoiceSessionsForgotten(f func([]string)) { s.voiceForgotten = f }

func (s *Server) forgetVoiceSessions(ids []string) {
	if len(ids) != 0 && s.voiceForgotten != nil {
		s.voiceForgotten(ids)
	}
}

func livePageSession(clients []*wsClient, heard string) (string, []string) {
	for _, cl := range clients {
		cl.vmu.Lock()
		at := slices.Index(cl.opened, heard)
		var later []string
		if at >= 0 {
			later = slices.Clone(cl.opened[at+1:])
		}
		cv := cl.voice
		cl.vmu.Unlock()
		if at < 0 {
			continue
		}
		if cv == nil || cv.session == nil || cv.retiring.Load() || voiceSessionOver(cv.session) || cv.session.ID() == heard {
			return "", later
		}
		return cv.session.ID(), later
	}
	return "", nil
}
