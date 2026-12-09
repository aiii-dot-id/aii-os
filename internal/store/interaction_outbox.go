package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
	"uuid"

	"github.com/aiii-dot-id/aii-os/internal/interaction"
)

func (s *Store) AddOutboxMessageForInteraction(id, toRole, toIdentity, content string, ref InteractionRef) error {
	_, err := s.insertOutboxInteraction(id, toRole, toIdentity, content, nil, false, &ref, false)
	return err
}
func (s *Store) insertOutboxInteraction(id, toRole, toIdentity, content string, createdSeq *uint64, once bool, linked *InteractionRef, notice bool) (bool, error) {
	return s.insertOutboxInteractionWithWork(id, toRole, toIdentity, content, createdSeq, once, linked, notice, nil)
}

type TimerFiringSchedule struct {
	AlarmID      string
	Deadline     int64
	ScheduleID   string
	RequireAlarm bool
}

func (s *Store) AddTimerNoticeWithWork(id, content string, work *WorkItem, sched TimerFiringSchedule) (added bool, stale bool, err error) {
	if work == nil || work.ID == "" || work.DedupKey == "" {
		return false, false, interaction.Invalid("a notice's work requires its stable ID and firing key")
	}
	if sched.AlarmID == "" {
		return false, false, interaction.Invalid("a timer firing requires its alarm ID")
	}
	original := content
	if s.operatorASCII.Load() {
		content = foldOperatorASCII(content)
	}
	changed, outboxChanged := false, false
	defer s.notifyInteraction(&changed)
	defer func() {
		if outboxChanged {
			s.notifyOutbox()
		}
	}()
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.w().Begin()
	if err != nil {
		return false, false, err
	}
	defer tx.Rollback()

	var kind, payload, key string
	err = tx.QueryRow(`SELECT kind,payload,COALESCE(dedup_key,'') FROM work_queue WHERE id=?`, work.ID).Scan(&kind, &payload, &key)
	if err == nil {
		if kind != work.Kind || payload != work.Payload || key != work.DedupKey {
			return false, false, interaction.Invalid("notice work identity holds different inputs")
		}
		return false, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, false, err
	}

	if sched.RequireAlarm {
		var one int
		err = tx.QueryRow(
			`SELECT 1 FROM alarms WHERE alarm_id = ? AND owner_name = 'timers' AND deadline = ? AND COALESCE(schedule_id, '') = ?`,
			sched.AlarmID, sched.Deadline, sched.ScheduleID,
		).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			return false, true, nil
		}
		if err != nil {
			return false, false, err
		}
	}

	now := time.Now().UTC().UnixMilli()

	var newerCount int
	if err := tx.QueryRow(
		`SELECT COUNT(*) FROM work_queue
		  WHERE kind = ?
		    AND json_extract(payload, '$.alarm_id') = ?
		    AND COALESCE(json_extract(payload, '$.schedule_id'), '') = ?
		    AND CAST(json_extract(payload, '$.deadline') AS INTEGER) > ?`,
		work.Kind, sched.AlarmID, sched.ScheduleID, sched.Deadline,
	).Scan(&newerCount); err != nil {
		return false, false, err
	}

	if newerCount == 0 {
		if _, err := tx.Exec(
			`UPDATE work_queue
			    SET state = 'DONE',
			        done_at = ?,
			        terminal_disposition = ?,
			        error_msg = 'superseded by newer firing'
			  WHERE kind = ?
			    AND state = 'PENDING'
			    AND json_extract(payload, '$.alarm_id') = ?
			    AND COALESCE(json_extract(payload, '$.schedule_id'), '') = ?
			    AND CAST(json_extract(payload, '$.deadline') AS INTEGER) < ?`,
			now, WorkDispositionSuperseded, work.Kind, sched.AlarmID, sched.ScheduleID, sched.Deadline,
		); err != nil {
			return false, false, err
		}
		if _, err := tx.Exec(
			`UPDATE work_queue
			    SET terminal_disposition = ?,
			        error_msg = 'superseded by newer firing'
			  WHERE kind = ?
			    AND state = 'CLAIMED'
			    AND json_extract(payload, '$.alarm_id') = ?
			    AND COALESCE(json_extract(payload, '$.schedule_id'), '') = ?
			    AND CAST(json_extract(payload, '$.deadline') AS INTEGER) < ?`,
			WorkDispositionSuperseded, work.Kind, sched.AlarmID, sched.ScheduleID, sched.Deadline,
		); err != nil {
			return false, false, err
		}
	}

	var oldRole, oldTo, oldContent string
	err = tx.QueryRow(`SELECT to_role,COALESCE(to_identity,''),content FROM outbox WHERE id=?`, id).Scan(&oldRole, &oldTo, &oldContent)
	outboxExisted := false
	switch {
	case err == nil:
		if oldRole != "operator" || oldTo != "" {
			return false, false, &interaction.Error{Code: "INTERACTION_CONFLICT", Detail: "outbox identity holds different inputs"}
		}
		outboxExisted = true
	case errors.Is(err, sql.ErrNoRows):
		r, _, e := s.appendInteractionTx(context.Background(), tx, InteractionInput{
			ID:        "outbound_" + uuid.New().String(),
			Kind:      interaction.Notice,
			Role:      interaction.System,
			ProjectID: s.activeProject,
			Source:    &interaction.Source{Kind: "outbox", ID: id},
		})
		if e != nil {
			return false, false, e
		}
		if _, err := tx.Exec(
			`INSERT INTO outbox(id,to_role,to_identity,content,delivered,created_seq,created_ms,interaction_id) VALUES(?,?,?,?,0,NULL,?,?)`,
			id, "operator", "", content, now, r.ID,
		); err != nil {
			return false, false, err
		}
		changed = true
		outboxChanged = true
	default:
		return false, false, err
	}
	_ = original

	if newerCount > 0 {
		maxRetries := work.MaxRetries
		if maxRetries == 0 {
			maxRetries = 3
		}
		priority := work.Priority
		if priority == 0 {
			priority = 5
		}
		leaseMs := work.LeaseMs
		if leaseMs == 0 {
			leaseMs = 300000
		}
		if _, err := tx.Exec(
			`INSERT INTO work_queue (id, kind, payload, dedup_key, source, state, priority, scheduled_ms, lease_ms, done_at, retry_count, max_retries, error_msg, created_ms, terminal_disposition)
			 VALUES (?, ?, ?, ?, ?, 'DONE', ?, ?, ?, ?, 0, ?, 'superseded by newer firing', ?, ?)`,
			work.ID, work.Kind, work.Payload, nullable(work.DedupKey), work.Source,
			priority, work.Scheduled, leaseMs, now, maxRetries, now, WorkDispositionSuperseded,
		); err != nil {
			return false, false, err
		}
		if err := tx.Commit(); err != nil {
			return false, false, err
		}
		return false, false, nil
	}

	if _, err := s.enqueueWorkLocked(tx, work); err != nil {
		return false, false, err
	}
	if err := tx.Commit(); err != nil {
		return false, false, err
	}
	_ = outboxExisted
	return true, false, nil
}

func (s *Store) AddOutboxNoticeWithWork(id, content string, work *WorkItem) (bool, error) {
	if work == nil || work.ID == "" || work.DedupKey == "" {
		return false, interaction.Invalid("a notice's work requires its stable ID and firing key")
	}
	return s.insertOutboxInteractionWithWork(id, "operator", "", content, nil, true, nil, true, work)
}

func (s *Store) insertOutboxInteractionWithWork(id, toRole, toIdentity, content string, createdSeq *uint64, once bool, linked *InteractionRef, notice bool, work *WorkItem) (bool, error) {
	original := content
	if toRole == "operator" && s.operatorASCII.Load() {
		content = foldOperatorASCII(content)
	}
	changed, outboxChanged := false, false
	defer s.notifyInteraction(&changed)
	defer func() {
		if outboxChanged {
			s.notifyOutbox()
		}
	}()
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.w().Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if work != nil {
		var kind, payload, key string
		err := tx.QueryRow(`SELECT kind,payload,COALESCE(dedup_key,'') FROM work_queue WHERE id=?`, work.ID).Scan(&kind, &payload, &key)
		if err == nil {
			if kind != work.Kind || payload != work.Payload || key != work.DedupKey {
				return false, interaction.Invalid("notice work identity holds different inputs")
			}
			return false, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
	}
	var oldRole, oldTo, oldContent string
	err = tx.QueryRow(`SELECT to_role,COALESCE(to_identity,''),content FROM outbox WHERE id=?`, id).Scan(&oldRole, &oldTo, &oldContent)
	if err == nil {
		if !once {
			return false, fmt.Errorf("outbox ID already exists: %s", id)
		}
		if oldRole != toRole || oldTo != toIdentity || (work == nil && oldContent != content) {
			return false, &interaction.Error{Code: "INTERACTION_CONFLICT", Detail: "outbox identity holds different inputs"}
		}
		if work == nil {
			return false, nil
		}

		if _, err := s.enqueueWorkLocked(tx, work); err != nil {
			return false, err
		}
		err = tx.Commit()
		return err == nil, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	var ref any
	if linked != nil {
		var role, text string
		var seq uint64
		if err = tx.QueryRow(`SELECT role,content,turn_seq FROM conversations WHERE id=?`, linked.ID).Scan(&role, &text, &seq); err != nil {
			return false, err
		}
		if role != "resident" || text != original || seq != linked.Sequence {
			return false, interaction.Invalid("delivery does not match its recorded utterance")
		}
		ref = linked.ID
	} else if toRole == "operator" {
		kind, role := interaction.Outbound, interaction.Resident
		if notice {
			kind, role = interaction.Notice, interaction.System
		}
		r, _, e := s.appendInteractionTx(context.Background(), tx, InteractionInput{ID: "outbound_" + uuid.New().String(), Kind: kind, Role: role, ProjectID: s.activeProject, Source: &interaction.Source{Kind: "outbox", ID: id}})
		if e != nil {
			return false, e
		}
		ref = r.ID
	}
	_, err = tx.Exec(`INSERT INTO outbox(id,to_role,to_identity,content,delivered,created_seq,created_ms,interaction_id) VALUES(?,?,?,?,0,?,?,?)`, id, toRole, toIdentity, content, createdSeq, time.Now().UTC().UnixMilli(), ref)
	if err != nil {
		return false, err
	}
	if work != nil {
		if _, err := s.enqueueWorkLocked(tx, work); err != nil {
			return false, err
		}
	}
	err = tx.Commit()
	changed = ref != nil
	outboxChanged = err == nil
	return err == nil, err
}

func (s *Store) AddOutboxNotice(id, toRole, toIdentity, content string, seq *uint64) error {
	_, err := s.insertOutboxInteraction(id, toRole, toIdentity, content, seq, false, nil, true)
	return err
}
func (s *Store) AddOutboxNoticeOnce(id, toRole, toIdentity, content string, seq *uint64) (bool, error) {
	return s.insertOutboxInteraction(id, toRole, toIdentity, content, seq, true, nil, true)
}
