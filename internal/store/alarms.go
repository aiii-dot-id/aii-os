package store

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

func (s *Store) SetAlarm(alarmID, ownerName, clock string, deadline int64, repeatEvery *int64, payload string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.setAlarmLocked(alarmID, ownerName, clock, deadline, repeatEvery, payload, newWorkID())
}

func (s *Store) EnsureAlarm(alarmID, ownerName, clock string, deadline int64, repeatEvery *int64, payload string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var oldOwner, oldClock, oldPayload string
	var oldDeadline int64
	var oldRepeat sql.NullInt64
	var oldSchedule sql.NullString
	err := s.w().QueryRow(`SELECT owner_name, clock, deadline, repeat_every, payload, schedule_id FROM alarms WHERE alarm_id = ?`, alarmID).
		Scan(&oldOwner, &oldClock, &oldDeadline, &oldRepeat, &oldPayload, &oldSchedule)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("read alarm %s before arming: %w", alarmID, err)
	}
	sameRepeat := repeatEvery == nil && !oldRepeat.Valid || repeatEvery != nil && oldRepeat.Valid && *repeatEvery == oldRepeat.Int64
	scheduleID := newWorkID()
	if err == nil && oldOwner == ownerName && oldClock == clock {
		if oldPayload == payload && sameRepeat {
			return nil
		}
		deadline = oldDeadline
		scheduleID = oldSchedule.String
	}
	return s.setAlarmLocked(alarmID, ownerName, clock, deadline, repeatEvery, payload, scheduleID)
}

func (s *Store) setAlarmLocked(alarmID, ownerName, clock string, deadline int64, repeatEvery *int64, payload, scheduleID string) error {
	res, err := s.w().Exec(
		`INSERT INTO alarms (alarm_id, owner_name, clock, deadline, repeat_every, payload, schedule_id)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(alarm_id) DO UPDATE SET
		   clock = excluded.clock,
		   deadline = excluded.deadline,
		   repeat_every = excluded.repeat_every,
		   payload = excluded.payload,
		   schedule_id = excluded.schedule_id
		 WHERE alarms.owner_name = excluded.owner_name`,
		alarmID, ownerName, clock, deadline, repeatEvery, payload, nullable(scheduleID),
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {

		var existing string
		err := s.db.QueryRow(`SELECT owner_name FROM alarms WHERE alarm_id = ?`, alarmID).Scan(&existing)
		if err == nil && existing != ownerName {
			return fmt.Errorf("set alarm %s: owner mismatch (row owner %q, caller %q) — replacing never changes owner", alarmID, existing, ownerName)
		}
	}
	return nil
}

func (s *Store) CancelAlarm(ownerName, alarmID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.w().Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	res, err := tx.Exec(
		`DELETE FROM alarms WHERE alarm_id = ? AND owner_name = ?`,
		alarmID, ownerName,
	)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("cancel alarm %s: cannot tell whether it was removed: %w", alarmID, err)
	}
	if n == 0 {
		var existing string
		switch err := tx.QueryRow(`SELECT owner_name FROM alarms WHERE alarm_id = ?`, alarmID).Scan(&existing); {
		case errors.Is(err, sql.ErrNoRows):
			return fmt.Errorf("no alarm %q to cancel", alarmID)
		case err != nil:
			return fmt.Errorf("cancel alarm %s: nothing was removed: %w", alarmID, err)
		default:
			return fmt.Errorf("alarm %q belongs to %q, not %q — nothing was cancelled", alarmID, existing, ownerName)
		}
	}
	if ownerName == "timers" {
		now := time.Now().UTC().UnixMilli()
		if _, err := tx.Exec(
			`UPDATE work_queue
			    SET state = 'DONE',
			        done_at = ?,
			        terminal_disposition = ?,
			        error_msg = 'alarm cancelled'
			  WHERE kind IN ('wake.timer', 'alarm.timers')
			    AND state = 'PENDING'
			    AND json_extract(payload, '$.alarm_id') = ?`,
			now, WorkDispositionCancelled, alarmID,
		); err != nil {
			return fmt.Errorf("cancel pending timer work for %s: %w", alarmID, err)
		}
		if _, err := tx.Exec(
			`UPDATE work_queue
			    SET terminal_disposition = ?,
			        error_msg = 'alarm cancelled'
			  WHERE kind IN ('wake.timer', 'alarm.timers')
			    AND state = 'CLAIMED'
			    AND json_extract(payload, '$.alarm_id') = ?`,
			WorkDispositionCancelled, alarmID,
		); err != nil {
			return fmt.Errorf("mark claimed timer work cancelled for %s: %w", alarmID, err)
		}
	}
	return tx.Commit()
}

func (s *Store) AlarmDeadline(ownerName, alarmID string) (deadline int64, stands bool, err error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	err = s.db.QueryRow(`SELECT deadline FROM alarms WHERE alarm_id = ? AND owner_name = ?`, alarmID, ownerName).Scan(&deadline)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return deadline, err == nil, err
}

func (s *Store) TimerAlarms() ([]Alarm, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(
		`SELECT alarm_id, owner_name, clock, deadline, repeat_every, payload, COALESCE(schedule_id, '')
		 FROM alarms WHERE owner_name = 'timers' AND clock = 'wall'
		 ORDER BY deadline ASC, alarm_id ASC`)
	if err != nil {
		return nil, err
	}
	return scanAlarms(rows)
}

func (s *Store) DueAlarms(clock string, nowOrLess int64, limit int) ([]Alarm, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	rows, err := s.db.Query(
		`SELECT alarm_id, owner_name, clock, deadline, repeat_every, payload, COALESCE(schedule_id, '')
		 FROM alarms WHERE clock = ? AND deadline <= ?
		 ORDER BY deadline ASC, alarm_id ASC LIMIT ?`,
		clock, nowOrLess, limit,
	)
	if err != nil {
		return nil, err
	}
	return scanAlarms(rows)
}

func (s *Store) DueAlarmsAfter(clock string, nowOrLess, afterDeadline int64, afterID string, limit int) ([]Alarm, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	rows, err := s.db.Query(
		`SELECT alarm_id, owner_name, clock, deadline, repeat_every, payload, COALESCE(schedule_id, '')
		 FROM alarms WHERE clock = ? AND deadline <= ?
		   AND (deadline > ? OR (deadline = ? AND alarm_id > ?))
		 ORDER BY deadline ASC, alarm_id ASC LIMIT ?`,
		clock, nowOrLess, afterDeadline, afterDeadline, afterID, limit,
	)
	if err != nil {
		return nil, err
	}
	return scanAlarms(rows)
}

func scanAlarms(rows *sql.Rows) ([]Alarm, error) {
	defer rows.Close()
	var alarms []Alarm
	for rows.Next() {
		var a Alarm
		var repeat sql.NullInt64
		var payload sql.NullString
		var scheduleID sql.NullString
		if err := rows.Scan(&a.AlarmID, &a.OwnerName, &a.Clock, &a.Deadline, &repeat, &payload, &scheduleID); err != nil {
			return nil, err
		}
		if repeat.Valid {
			v := repeat.Int64
			a.RepeatEvery = &v
		}
		a.Payload = payload.String
		a.ScheduleID = scheduleID.String
		alarms = append(alarms, a)
	}
	return alarms, rows.Err()
}

func (s *Store) DeleteAlarm(alarmID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	_, err := s.w().Exec(`DELETE FROM alarms WHERE alarm_id = ?`, alarmID)
	return err
}

func (s *Store) AlarmByID(alarmID string) (Alarm, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	q, err := s.db.Query(
		`SELECT alarm_id, owner_name, clock, deadline, repeat_every, payload, COALESCE(schedule_id, '')
		 FROM alarms WHERE alarm_id = ?`, alarmID,
	)
	if err != nil {
		return Alarm{}, false, err
	}
	alarms, err := scanAlarms(q)
	if err != nil {
		return Alarm{}, false, err
	}
	if len(alarms) == 0 {
		return Alarm{}, false, nil
	}
	return alarms[0], true, nil
}

func (s *Store) UpdateAlarmDeadlineCAS(alarmID string, expectedDeadline, newDeadline int64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	res, err := s.w().Exec(
		`UPDATE alarms SET deadline = ? WHERE alarm_id = ? AND deadline = ?`,
		newDeadline, alarmID, expectedDeadline,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (s *Store) UpdateAlarmDeadlineScheduleCAS(alarmID, expectedScheduleID string, expectedDeadline, newDeadline int64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	res, err := s.w().Exec(
		`UPDATE alarms SET deadline = ? WHERE alarm_id = ? AND deadline = ? AND COALESCE(schedule_id, '') = ?`,
		newDeadline, alarmID, expectedDeadline, expectedScheduleID,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (s *Store) DeleteAlarmCAS(alarmID string, expectedDeadline int64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	res, err := s.w().Exec(
		`DELETE FROM alarms WHERE alarm_id = ? AND deadline = ?`,
		alarmID, expectedDeadline,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (s *Store) DeleteAlarmScheduleCAS(alarmID, expectedScheduleID string, expectedDeadline int64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	res, err := s.w().Exec(
		`DELETE FROM alarms WHERE alarm_id = ? AND deadline = ? AND COALESCE(schedule_id, '') = ?`,
		alarmID, expectedDeadline, expectedScheduleID,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}
