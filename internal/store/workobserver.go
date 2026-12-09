package store

import (
	"database/sql"
	"errors"
	"strings"
)

const (
	WorkStarted   = "started"
	WorkDelivered = "delivered"
	WorkHarvested = "harvested"
)

type WorkEvent struct {
	Kind    string
	ID      string
	Project string

	Actor string

	Outcome string

	Evidence string
}

func (s *Store) SetWorkObserver(fn func(WorkEvent)) {
	s.mu.Lock()
	s.workObserver = fn
	s.mu.Unlock()
}

func (s *Store) notifyWork(ev **WorkEvent) {
	if ev == nil || *ev == nil {
		return
	}
	s.mu.RLock()
	fn := s.workObserver
	s.mu.RUnlock()
	if fn != nil {
		fn(**ev)
	}
}

func workActor(child bool) string {
	if child {
		return "subagent"
	}
	return "main"
}

func outcomeClass(result string) string {
	for _, c := range []string{"served", "partial", "unserved"} {
		if strings.HasPrefix(result, c+":") {
			return c
		}
	}
	if strings.HasPrefix(result, "FAILED") {
		return "failed"
	}
	return ""
}

type rowQuerier interface {
	QueryRow(query string, args ...any) *sql.Row
}

func workRow(q rowQuerier, id string) (project string, child bool, err error) {
	err = q.QueryRow(`SELECT project_id, `+queuedChild("")+` FROM work_sessions WHERE id=?`,
		SubagentWorkKind, SubagentWorkKind, id).Scan(&project, &child)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return project, child, err
}
