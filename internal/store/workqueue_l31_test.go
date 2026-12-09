package store

import (
	"errors"
	"testing"
	"time"
)

func TestSweepAbandonedClaimsOptionA1AndSafeFreeze(t *testing.T) {
	s := wqStore(t)
	now := int64(1_700_000_000_000)
	const thirtyMinMs = int64(30 * time.Minute / time.Millisecond)

	seed := func(id, state string, retry, maxRetries int, claimedAt, sched int64) {
		t.Helper()
		_, err := s.DB().Exec(
			`INSERT INTO work_queue (id, kind, payload, dedup_key, source, state, priority, scheduled_ms, claimed_at, lease_ms, retry_count, max_retries, created_ms)
			 VALUES (?, 'alarm.timers', '{}', ?, 'time', ?, 1, ?, ?, ?, ?, ?, ?)`,
			id, id+"@1", state, sched, claimedAt, thirtyMinMs, retry, maxRetries, now-1000,
		)
		if err != nil {
			t.Fatal(err)
		}
	}

	seed("first-crash", "CLAIMED", 0, 3, now-10, 0)
	seed("second-crash", "CLAIMED", 1, 3, now-10, 0)
	seed("third-crash", "CLAIMED", 2, 3, now-10, 0)
	seed("already-pending", "PENDING", 0, 3, 0, now+9999)
	seed("already-done", "DONE", 0, 3, 0, 0)
	seed("already-failed", "FAILED", 3, 3, 0, 0)

	s.SetFrozen(true, "fixture SAFE")
	n, err := s.SweepAbandonedClaims(now)
	if err != nil || n != 0 {
		t.Fatalf("SAFE SweepAbandonedClaims = (%d, %v); want (0, nil)", n, err)
	}
	var st string
	var rc int
	if err := s.DB().QueryRow(`SELECT state, retry_count FROM work_queue WHERE id='first-crash'`).Scan(&st, &rc); err != nil {
		t.Fatal(err)
	}
	if st != "CLAIMED" || rc != 0 {
		t.Fatalf("SAFE mutated forensic CLAIMED row: state=%s retry=%d", st, rc)
	}
	s.SetFrozen(false, "")

	n, err = s.SweepAbandonedClaims(now)
	if err != nil || n != 3 {
		t.Fatalf("SweepAbandonedClaims = (%d, %v); want (3, nil)", n, err)
	}

	check := func(id, wantState string, wantRetry int, wantSched int64) {
		t.Helper()
		var state string
		var retry int
		var claimedAt, sched int64
		if err := s.DB().QueryRow(
			`SELECT state, retry_count, claimed_at, scheduled_ms FROM work_queue WHERE id=?`, id,
		).Scan(&state, &retry, &claimedAt, &sched); err != nil {
			t.Fatalf("read %s: %v", id, err)
		}
		if state != wantState || retry != wantRetry || claimedAt != 0 || sched != wantSched {
			t.Fatalf("%s: got (state=%s retry=%d claimed_at=%d sched=%d); want (%s, %d, 0, %d)",
				id, state, retry, claimedAt, sched, wantState, wantRetry, wantSched)
		}
	}

	check("first-crash", "PENDING", 1, now)
	check("second-crash", "PENDING", 2, now+2000)
	check("third-crash", "FAILED", 3, now+4000)
	check("already-pending", "PENDING", 0, now+9999)
	check("already-done", "DONE", 0, 0)
	check("already-failed", "FAILED", 3, 0)
}

func TestEnqueueWorkBoundedExhaustionAndReadErrorDistinction(t *testing.T) {
	s := wqStore(t)
	now := time.Now().UTC().UnixMilli()

	mk := func(dedup string) *WorkItem {
		return &WorkItem{
			Kind:     "alarm.timers",
			Payload:  `{"alarm_id":"a1"}`,
			DedupKey: dedup,
			Source:   "time",
			Priority: 1,
			LeaseMs:  1_800_000,
		}
	}

	id1, err := s.EnqueueWorkBounded(mk("a1@1000"))
	if err != nil || id1 == "" {
		t.Fatalf("initial bounded enqueue failed: id=%q err=%v", id1, err)
	}

	idDup, err := s.EnqueueWorkBounded(mk("a1@1000"))
	if err != nil || idDup != id1 {
		t.Fatalf("in-flight dedup: got (%q, %v); want (%q, nil)", idDup, err, id1)
	}

	for attempt := 0; attempt < 3; attempt++ {
		w, err := s.ClaimWork(nil, now+int64(attempt)*10_000)
		if err != nil || w == nil {
			t.Fatalf("attempt %d ClaimWork: w=%+v err=%v", attempt+1, w, err)
		}
		if err := s.FailWork(w.ID, "boom"); err != nil {
			t.Fatalf("attempt %d FailWork: %v", attempt+1, err)
		}
	}

	id2, err := s.EnqueueWorkBounded(mk("a1@1000"))
	if !errors.Is(err, ErrWorkExhausted) || id2 != "" {
		t.Fatalf("exhausted firing enqueue = (%q, %v); want (\"\", ErrWorkExhausted)", id2, err)
	}
	var count int
	if err := s.DB().QueryRow(`SELECT COUNT(*) FROM work_queue WHERE kind='alarm.timers' AND dedup_key='a1@1000'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("exhausted firing inserted extra rows: count=%d; want 1 preserved FAILED row", count)
	}

	idNext, err := s.EnqueueWorkBounded(mk("a1@2000"))
	if err != nil || idNext == "" || idNext == id1 {
		t.Fatalf("second deadline enqueue failed: id=%q err=%v", idNext, err)
	}

	if _, err := s.DB().Exec(`DROP TABLE work_queue`); err != nil {
		t.Fatal(err)
	}
	_, readErr := s.EnqueueWorkBounded(mk("a1@3000"))
	if readErr == nil {
		t.Fatal("expected SQLite read error after dropping work_queue, got nil")
	}
	if errors.Is(readErr, ErrWorkExhausted) {
		t.Fatalf("SQLite read error was falsely classified as ErrWorkExhausted: %v", readErr)
	}
}

func TestNextPendingScheduledMsRespectsFutureAndClaimLimits(t *testing.T) {
	s := wqStore(t)
	now := int64(1_700_000_000_000)

	if next, has, err := s.NextPendingScheduledMs(); err != nil || has || next != 0 {
		t.Fatalf("empty queue: got (%d, %v, %v); want (0, false, nil)", next, has, err)
	}

	if _, err := s.EnqueueWork(&WorkItem{Kind: "alarm.timers", Payload: "{}", Source: "time", Scheduled: now + 5000}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.EnqueueWork(&WorkItem{Kind: "alarm.timers", Payload: "{}", Source: "time", Scheduled: now + 2000}); err != nil {
		t.Fatal(err)
	}
	if next, has, err := s.NextPendingScheduledMs(); err != nil || !has || next != now+2000 {
		t.Fatalf("earliest future: got (%d, %v, %v); want (%d, true, nil)", next, has, err, now+2000)
	}

	s.SetClaimLimit("subagent.run", 1)
	if _, err := s.DB().Exec(
		`INSERT INTO work_queue (id, kind, payload, source, state, priority, scheduled_ms, claimed_at, lease_ms, retry_count, max_retries, created_ms)
		 VALUES ('sa-running', 'subagent.run', '{}', 'test', 'CLAIMED', 5, 0, ?, 300000, 0, 3, ?)`,
		now, now,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := s.EnqueueWork(&WorkItem{Kind: "subagent.run", Payload: "{}", Source: "test", Scheduled: now + 500}); err != nil {
		t.Fatal(err)
	}
	if next, has, err := s.NextPendingScheduledMs(); err != nil || !has || next != now+2000 {
		t.Fatalf("claim-limited kind should be skipped: got (%d, %v, %v); want (%d, true, nil)", next, has, err, now+2000)
	}

	if _, err := s.EnqueueWork(&WorkItem{Kind: "alarm.timers", Payload: "{}", Source: "time", Scheduled: now}); err != nil {
		t.Fatal(err)
	}
	if next, has, err := s.NextPendingScheduledMs(); err != nil || !has || next != now {
		t.Fatalf("due row must be returned for immediate wake: got (%d, %v, %v); want (%d, true, nil)", next, has, err, now)
	}

	s.SetFrozen(true, "safe freeze test")
	if next, has, err := s.NextPendingScheduledMs(); err != nil || has || next != 0 {
		t.Fatalf("frozen store must report no pending wake: got (%d, %v, %v); want (0, false, nil)", next, has, err)
	}
}
