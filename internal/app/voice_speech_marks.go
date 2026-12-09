package app

import "sync"

type voiceSpeechMarks struct {
	mu   sync.Mutex
	gens map[string]uint64
}

func (m *voiceSpeechMarks) ended(h *voiceHandle) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if g := h.speechGen.Load(); g != 0 && !h.speechForgotten {
		if m.gens == nil {
			m.gens = map[string]uint64{}
		}
		m.gens[h.id] = g
	}
}

func (m *voiceSpeechMarks) forget(ids []string, handleOf func(string) *voiceHandle) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, id := range ids {
		if h := handleOf(id); h != nil {
			h.speechForgotten = true
		}
		delete(m.gens, id)
	}
}

func (m *voiceSpeechMarks) of(id string) (uint64, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	g, ok := m.gens[id]
	return g, ok
}
