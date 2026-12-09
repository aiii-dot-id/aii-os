package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/aiii-dot-id/aii-os/internal/interaction"
	"github.com/aiii-dot-id/aii-os/internal/store/rows"
	"strings"
	"time"
)

var ErrWorkExhausted = rows.ErrWorkExhausted

func (s *Store) EnqueueWork(item *WorkItem) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.enqueueWorkLocked(s.w(), item)
}

func (s *Store) EnqueueWorkBounded(item *WorkItem) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if item.Kind == "" {
		return "", fmt.Errorf("work item requires kind")
	}
	h := s.w()
	if item.DedupKey != "" {
		var existing string
		err := h.QueryRow(
			`SELECT id FROM work_queue WHERE kind = ? AND dedup_key = ? AND state IN ('PENDING','CLAIMED') LIMIT 1`,
			item.Kind, item.DedupKey,
		).Scan(&existing)
		if err == nil {
			return existing, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return "", fmt.Errorf("check active work (%s, %s): %w", item.Kind, item.DedupKey, err)
		}
		var failed int
		err = h.QueryRow(
			`SELECT 1 FROM work_queue WHERE kind = ? AND dedup_key = ? AND state = 'FAILED' LIMIT 1`,
			item.Kind, item.DedupKey,
		).Scan(&failed)
		if err == nil {
			return "", ErrWorkExhausted
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return "", fmt.Errorf("check exhausted work (%s, %s): %w", item.Kind, item.DedupKey, err)
		}
	}
	return s.enqueueWorkLocked(h, item)
}

func (s *Store) enqueueWorkLocked(h dbi, item *WorkItem) (string, error) {
	if item.Kind == "" {
		return "", fmt.Errorf("work item requires kind")
	}
	if item.State == "" {
		item.State = "PENDING"
	}
	if item.MaxRetries == 0 {
		item.MaxRetries = 3
	}

	if item.Priority == 0 {
		item.Priority = 5
	}
	if item.LeaseMs == 0 {
		item.LeaseMs = 300000
	}
	item.CreatedMs = time.Now().UTC().UnixMilli()
	if item.ID == "" {
		item.ID = newWorkID()
	}

	if item.DedupKey != "" {
		var existing string
		err := h.QueryRow(
			`SELECT id FROM work_queue WHERE kind = ? AND dedup_key = ? AND state IN ('PENDING','CLAIMED') LIMIT 1`,
			item.Kind, item.DedupKey,
		).Scan(&existing)
		if err == nil {
			return existing, nil
		}
	}

	_, err := h.Exec(
		`INSERT INTO work_queue (id, kind, payload, dedup_key, source, state, priority, scheduled_ms, lease_ms, retry_count, max_retries, created_ms)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?)`,
		item.ID, item.Kind, item.Payload, nullable(item.DedupKey), item.Source,
		item.State, item.Priority, item.Scheduled, item.LeaseMs, item.MaxRetries, item.CreatedMs,
	)
	if err != nil {
		return "", err
	}
	return item.ID, nil
}

func (s *Store) SetClaimLimit(kind string, limit int) {
	s.claimLimitMu.Lock()
	defer s.claimLimitMu.Unlock()
	if s.claimLimits == nil {
		s.claimLimits = map[string]int{}
	}
	if limit <= 0 {
		delete(s.claimLimits, kind)
		return
	}
	s.claimLimits[kind] = limit
}

func (s *Store) claimExclusionLocked() (string, []any) {
	s.claimLimitMu.RLock()
	defer s.claimLimitMu.RUnlock()
	clause := ""
	var args []any
	for kind, limit := range s.claimLimits {
		clause += " AND NOT (kind = ? AND (SELECT COUNT(*) FROM work_queue w2 WHERE w2.kind = ? AND w2.state = 'CLAIMED') >= ?)"
		args = append(args, kind, kind, limit)
	}
	return clause, args
}

func (s *Store) SubagentQueueStates(kind string) (map[string]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(`SELECT dedup_key, state FROM work_queue WHERE kind = ? AND dedup_key IS NOT NULL AND state IN ('PENDING','CLAIMED')`, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var key, state string
		if err := rows.Scan(&key, &state); err != nil {
			return nil, err
		}
		if i := strings.Index(key, "#"); i >= 0 {
			key = key[:i]
		}
		if out[key] != "CLAIMED" {
			out[key] = state
		}
	}
	return out, rows.Err()
}

func (s *Store) HasWorkItem(kind, dedupKey string) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var one int
	err := s.db.QueryRow(`SELECT 1 FROM work_queue WHERE kind = ? AND dedup_key = ? LIMIT 1`, kind, dedupKey).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (s *Store) ClaimWork(kinds []string, nowMs int64) (*WorkItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	excl, exclArgs := s.claimExclusionLocked()

	row := struct {
		id string
	}{}
	q := `SELECT id FROM work_queue WHERE state = 'PENDING' AND scheduled_ms <= ?` + excl + `
	      ORDER BY priority ASC, created_ms ASC LIMIT 1`
	args := append([]any{nowMs}, exclArgs...)
	if len(kinds) > 0 {

		clauses := ""
		for _, k := range kinds {
			if len(k) > 2 && k[len(k)-2:] == ".*" {
				clauses += " OR kind LIKE ?"
				args = append(args, k[:len(k)-1]+"%")
			} else {
				clauses += " OR kind = ?"
				args = append(args, k)
			}
		}
		q = `SELECT id FROM work_queue WHERE state = 'PENDING' AND scheduled_ms <= ?` + excl + ` AND (` + clauses[4:] + `)
		      ORDER BY priority ASC, created_ms ASC LIMIT 1`
		args = append(append([]any{nowMs}, exclArgs...), args[1+len(exclArgs):]...)
	}

	tx, err := s.w().Begin()
	if errors.As(err, new(*FrozenError)) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("claim: %w", err)
	}
	defer tx.Rollback()
	err = tx.QueryRow(q, args...).Scan(&row.id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {

		return nil, fmt.Errorf("claim select: %w", err)
	}

	var w WorkItem
	var dedup sql.NullString
	err = tx.QueryRow(
		`UPDATE work_queue SET state = 'CLAIMED', claimed_at = ?
		 WHERE id = ? AND state = 'PENDING' RETURNING id, kind, payload, dedup_key, source, state, priority, scheduled_ms, claimed_at, lease_ms, retry_count, max_retries, created_ms`,
		nowMs, row.id,
	).Scan(&w.ID, &w.Kind, &w.Payload, &dedup, &w.Source, &w.State, &w.Priority,
		&w.Scheduled, &w.ClaimedAt, &w.LeaseMs, &w.RetryCount, &w.MaxRetries, &w.CreatedMs)
	w.DedupKey = dedup.String
	if err != nil {
		return nil, fmt.Errorf("claim %s: %w", row.id, err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("claim %s: %w", row.id, err)
	}
	return &w, nil
}

func (s *Store) CompleteWork(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC().UnixMilli()
	_, err := s.w().Exec(
		`UPDATE work_queue SET state = 'DONE', done_at = ? WHERE id = ? AND state = 'CLAIMED'`,
		now, id,
	)
	return withheld("completion", id, err)
}

func withheld(what, id string, err error) error {
	if errors.As(err, new(*FrozenError)) {
		return fmt.Errorf("%s withheld — row %s stays CLAIMED as the forensic record: %w", what, id, err)
	}
	return err
}

const (
	retryBackoffBaseMs   = 1000
	retryBackoffMaxShift = 6
)

const (
	WorkDispositionSuperseded = "superseded"
	WorkDispositionCancelled  = "cancelled"
)

func (s *Store) WorkTerminalDisposition(id string) (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var disp sql.NullString
	err := s.db.QueryRow(`SELECT terminal_disposition FROM work_queue WHERE id = ?`, id).Scan(&disp)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return disp.String, err
}

func (s *Store) FailWork(id string, errMsg string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC().UnixMilli()
	_, err := s.w().Exec(
		`UPDATE work_queue
		   SET state = CASE
		                 WHEN terminal_disposition IS NOT NULL THEN 'DONE'
		                 WHEN retry_count + 1 >= max_retries THEN 'FAILED'
		                 ELSE 'PENDING'
		               END,
		       done_at = CASE WHEN terminal_disposition IS NOT NULL THEN ? ELSE done_at END,
		       retry_count = CASE WHEN terminal_disposition IS NOT NULL THEN retry_count ELSE retry_count + 1 END,
		       claimed_at = 0,
		       scheduled_ms = CASE WHEN terminal_disposition IS NOT NULL THEN scheduled_ms ELSE ? + (? << MIN(retry_count, ?)) END,
		       error_msg = ?
		 WHERE id = ? AND state = 'CLAIMED'`,
		now, now, retryBackoffBaseMs, retryBackoffMaxShift, errMsg, id,
	)
	return withheld("failure", id, err)
}

func (s *Store) SweepExpiredLeases(nowMs int64, running ...string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	exclude := ""
	args := []any{nowMs, nowMs, retryBackoffBaseMs, retryBackoffMaxShift, nowMs}
	for _, id := range running {
		exclude += " AND id != ?"
		args = append(args, id)
	}
	res, err := s.w().Exec(
		`UPDATE work_queue
		   SET state = CASE
		                 WHEN terminal_disposition IS NOT NULL THEN 'DONE'
		                 WHEN retry_count + 1 >= max_retries THEN 'FAILED'
		                 ELSE 'PENDING'
		               END,
		       done_at = CASE WHEN terminal_disposition IS NOT NULL THEN ? ELSE done_at END,
		       retry_count = CASE WHEN terminal_disposition IS NOT NULL THEN retry_count ELSE retry_count + 1 END,
		       claimed_at = 0,
		       scheduled_ms = CASE WHEN terminal_disposition IS NOT NULL THEN scheduled_ms ELSE ? + (? << MIN(retry_count, ?)) END,
		       error_msg = COALESCE(NULLIF(error_msg,''), 'lease expired')
		 WHERE state = 'CLAIMED' AND claimed_at + lease_ms < ?`+exclude,
		args...,
	)
	if errors.As(err, new(*FrozenError)) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func (s *Store) SweepAbandonedClaims(nowMs int64) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.w().Exec(
		`UPDATE work_queue
		   SET state = CASE WHEN retry_count + 1 >= max_retries THEN 'FAILED' ELSE 'PENDING' END,
		       retry_count = retry_count + 1,
		       claimed_at = 0,
		       scheduled_ms = CASE
		           WHEN retry_count = 0 THEN ?
		           ELSE ? + (? << MIN(retry_count, ?))
		       END,
		       error_msg = COALESCE(NULLIF(error_msg,''), 'claim abandoned by prior process')
		 WHERE state = 'CLAIMED'`,
		nowMs, nowMs, retryBackoffBaseMs, retryBackoffMaxShift,
	)
	if errors.As(err, new(*FrozenError)) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func (s *Store) NextPendingScheduledMs() (int64, bool, error) {
	if _, frozen := s.Frozen(); frozen {
		return 0, false, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	excl, exclArgs := s.claimExclusionLocked()
	q := `SELECT MIN(scheduled_ms) FROM work_queue WHERE state = 'PENDING'` + excl
	var next sql.NullInt64
	if err := s.db.QueryRow(q, exclArgs...).Scan(&next); err != nil {
		return 0, false, err
	}
	if !next.Valid {
		return 0, false, nil
	}
	return next.Int64, true, nil
}

func (s *Store) PendingWorkCount() (int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var n int
	err := s.db.QueryRow(
		`SELECT COUNT(*) FROM work_queue WHERE state IN ('PENDING','CLAIMED')`,
	).Scan(&n)
	return n, err
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func newWorkID() string {
	var b [16]byte
	rand.Read(b[:])
	ms := time.Now().UTC().UnixMilli()
	b[0] = byte(ms >> 40)
	b[1] = byte(ms >> 32)
	b[2] = byte(ms >> 24)
	b[3] = byte(ms >> 16)
	b[4] = byte(ms >> 8)
	b[5] = byte(ms)
	b[6] = (b[6] & 0x0f) | 0x70
	b[8] = (b[8] & 0x3f) | 0x80
	return hex.EncodeToString(b[:])
}

func (s *Store) CountLiveWork(kind string) (int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var n int
	err := s.db.QueryRow(
		`SELECT COUNT(*) FROM work_queue WHERE kind = ? AND state IN ('PENDING','CLAIMED')`, kind,
	).Scan(&n)
	return n, err
}

func (s *Store) EnqueueWorkWithSessionBelowLimit(item *WorkItem, limit int, sessionID, description string) (int, bool, error) {
	return s.EnqueueWorkOfKind(item, limit, sessionID, description, "")
}

func (s *Store) EnqueueWorkOfKind(item *WorkItem, limit int, sessionID, description, family string) (int, bool, error) {
	if family != "" && !familySlug.MatchString(family) {
		return 0, false, fmt.Errorf("family %q is not a slug: lowercase letters, digits and hyphens, at most 40 characters", family)
	}
	changed := false
	defer s.notifyInteraction(&changed)
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.w().Begin()
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback()
	var live int
	if err := tx.QueryRow(
		`SELECT COUNT(*) FROM work_queue WHERE kind = ? AND state IN ('PENDING','CLAIMED')`, item.Kind,
	).Scan(&live); err != nil {
		return 0, false, err
	}
	if live >= limit {
		return live, false, nil
	}
	project := s.activeProject
	if item.Kind == SubagentWorkKind {

		var parentType, parent sql.NullString
		if err := tx.QueryRow(`SELECT json_type(?, '$.parent_work_session_id'), json_extract(?, '$.parent_work_session_id')`,
			item.Payload, item.Payload).Scan(&parentType, &parent); err != nil {
			return live, false, fmt.Errorf("read queued work parent: %w", err)
		}
		if parentType.Valid && parentType.String != "text" && parentType.String != "null" {
			return live, false, fmt.Errorf("queued work parent must be a session ID string")
		}
		if parent.Valid && parent.String != "" {
			var parentFamily string
			if err := tx.QueryRow(`SELECT project_id, family FROM work_sessions WHERE id = ?`, parent.String).Scan(&project, &parentFamily); err != nil {
				return live, false, fmt.Errorf("read queued work parent %q: %w", parent.String, err)
			}
			if family == "" {
				family = parentFamily
			}
		}
	}
	if _, err := s.enqueueWorkLocked(tx, item); err != nil {
		return live, false, err
	}
	if _, err := tx.Exec(
		`INSERT INTO work_sessions (id, description, status, state, project_id, family) VALUES (?, ?, 'active', '', ?, ?)`,
		sessionID, description, project, family,
	); err != nil {
		return live, false, err
	}
	if err := s.recordWorkChangeTx(context.Background(), tx, interaction.WorkChange{Session: sessionID}, "", "Work queued: "+description); err != nil {
		return live, false, err
	}
	changed = true
	if err := tx.Commit(); err != nil {
		return live, false, err
	}
	return live, true, nil
}
