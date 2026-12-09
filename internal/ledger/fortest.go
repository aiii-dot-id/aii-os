package ledger

func (l *Ledger) SetBeforeSyncForTest(fn func()) {
	l.mu.Lock()
	l.beforeSync = fn
	l.mu.Unlock()
}
