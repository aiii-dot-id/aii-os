package app

func (m *voiceSpeechMarks) set(id string, g uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.gens == nil {
		m.gens = map[string]uint64{}
	}
	m.gens[id] = g
}

func (m *voiceSpeechMarks) kept() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.gens)
}
