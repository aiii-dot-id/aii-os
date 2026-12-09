package store

import (
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func isUnderscoreFreeHex(s string) bool {
	if s == "" || strings.Contains(s, "_") {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func TestAlarmScheduleIDAlphabetAndLifecycle(t *testing.T) {
	s := wqStore(t)
	every := int64(60_000)

	if err := s.SetAlarm("promise_work_1", "timers", "wall", 2000, &every, `{"message":"first"}`); err != nil {
		t.Fatal(err)
	}
	a1, ok, err := s.AlarmByID("promise_work_1")
	if err != nil || !ok {
		t.Fatalf("read first alarm: ok=%t err=%v", ok, err)
	}
	if !isUnderscoreFreeHex(a1.ScheduleID) {
		t.Fatalf("SetAlarm schedule_id = %q, want non-empty underscore-free lowercase hex", a1.ScheduleID)
	}

	moved, err := s.UpdateAlarmDeadlineScheduleCAS("promise_work_1", a1.ScheduleID, 2000, 3000)
	if err != nil || !moved {
		t.Fatalf("schedule-bound deadline advance failed: moved=%t err=%v", moved, err)
	}
	a1Next, ok, err := s.AlarmByID("promise_work_1")
	if err != nil || !ok || a1Next.ScheduleID != a1.ScheduleID || a1Next.Deadline != 3000 {
		t.Fatalf("recurring advance altered schedule_id: %+v (want sched=%q deadline=3000)", a1Next, a1.ScheduleID)
	}

	if err := s.EnsureAlarm("promise_work_1", "timers", "wall", 9999, &every, `{"message":"updated"}`); err != nil {
		t.Fatal(err)
	}
	a1Ensured, ok, err := s.AlarmByID("promise_work_1")
	if err != nil || !ok || a1Ensured.ScheduleID != a1.ScheduleID || a1Ensured.Deadline != 3000 {
		t.Fatalf("EnsureAlarm replaced owed schedule_id or deadline: %+v", a1Ensured)
	}

	if err := s.SetAlarm("promise_work_1", "timers", "wall", 1000, nil, `{"message":"rearmed"}`); err != nil {
		t.Fatal(err)
	}
	a2, ok, err := s.AlarmByID("promise_work_1")
	if err != nil || !ok {
		t.Fatalf("read rearmed alarm: ok=%t err=%v", ok, err)
	}
	if !isUnderscoreFreeHex(a2.ScheduleID) || a2.ScheduleID == a1.ScheduleID {
		t.Fatalf("SetAlarm upsert did not mint a fresh underscore-free hex schedule_id: old=%q new=%q", a1.ScheduleID, a2.ScheduleID)
	}

	if err := s.SetAlarm("promise_work_1", "timers", "wall", 3000, nil, `{"message":"same-deadline"}`); err != nil {
		t.Fatal(err)
	}
	a3, _, _ := s.AlarmByID("promise_work_1")
	if del, err := s.DeleteAlarmScheduleCAS("promise_work_1", a1.ScheduleID, 3000); err != nil || del {
		t.Fatalf("stale S1 delete touched S3 at identical deadline: del=%t err=%v", del, err)
	}
	if upd, err := s.UpdateAlarmDeadlineScheduleCAS("promise_work_1", a1.ScheduleID, 3000, 4000); err != nil || upd {
		t.Fatalf("stale S1 update touched S3 at identical deadline: upd=%t err=%v", upd, err)
	}
	still, ok, err := s.AlarmByID("promise_work_1")
	if err != nil || !ok || still.ScheduleID != a3.ScheduleID || still.Deadline != 3000 {
		t.Fatalf("S3 schedule altered by stale S1 CAS: %+v", still)
	}
}

func TestFailWorkAndSweepExpiredLeasesUseStructuredDisposition(t *testing.T) {
	now := time.Now().UTC().UnixMilli()
	claim := func(t *testing.T, s *Store, id string) {
		t.Helper()
		if _, err := s.EnqueueWork(&WorkItem{
			ID: id, Kind: "wake.timer", Payload: `{"alarm_id":"a","deadline":10}`,
			DedupKey: id, Source: "time", MaxRetries: 3, LeaseMs: 1000,
		}); err != nil {
			t.Fatal(err)
		}
		w, err := s.ClaimWork([]string{"wake.timer"}, now)
		if err != nil || w == nil || w.ID != id {
			t.Fatalf("claim %s: got=%+v err=%v", id, w, err)
		}
	}
	readState := func(t *testing.T, s *Store, id string) (state string, retries int, disp sql.NullString) {
		t.Helper()
		if err := s.DB().QueryRow(`SELECT state, retry_count, terminal_disposition FROM work_queue WHERE id = ?`, id).Scan(&state, &retries, &disp); err != nil {
			t.Fatal(err)
		}
		return state, retries, disp
	}

	t.Run("FailWork", func(t *testing.T) {
		s := wqStore(t)
		for _, disp := range []string{WorkDispositionSuperseded, WorkDispositionCancelled} {
			id := "marked-" + disp
			claim(t, s, id)
			if _, err := s.DB().Exec(`UPDATE work_queue SET terminal_disposition = ? WHERE id = ?`, disp, id); err != nil {
				t.Fatal(err)
			}
			if err := s.FailWork(id, "transient error"); err != nil {
				t.Fatal(err)
			}
			st, retries, gotDisp := readState(t, s, id)
			if st != "DONE" || retries != 0 || gotDisp.String != disp {
				t.Fatalf("FailWork on %s row: state=%s retries=%d disp=%q, want DONE/0/%s", disp, st, retries, gotDisp.String, disp)
			}
		}

		for i, msg := range []string{"superseded by newer firing", "alarm cancelled", "ordinary failure"} {
			id := "ordinary-" + string(rune('a'+i))
			claim(t, s, id)
			if err := s.FailWork(id, msg); err != nil {
				t.Fatal(err)
			}
			st, retries, gotDisp := readState(t, s, id)
			if st != "PENDING" || retries != 1 || gotDisp.Valid {
				t.Fatalf("ordinary FailWork(%q): state=%s retries=%d disp=%v, want PENDING/1/NULL", msg, st, retries, gotDisp)
			}
		}
	})

	t.Run("SweepExpiredLeases", func(t *testing.T) {
		s := wqStore(t)
		for _, disp := range []string{WorkDispositionSuperseded, WorkDispositionCancelled} {
			id := "sweep-marked-" + disp
			claim(t, s, id)
			if _, err := s.DB().Exec(`UPDATE work_queue SET terminal_disposition = ?, claimed_at = 1 WHERE id = ?`, disp, id); err != nil {
				t.Fatal(err)
			}
		}
		for i, msg := range []string{"superseded by newer firing", "alarm cancelled", "ordinary error"} {
			id := "sweep-ordinary-" + string(rune('a'+i))
			claim(t, s, id)
			if _, err := s.DB().Exec(`UPDATE work_queue SET error_msg = ?, claimed_at = 1 WHERE id = ?`, msg, id); err != nil {
				t.Fatal(err)
			}
		}
		n, err := s.SweepExpiredLeases(now + 10_000)
		if err != nil || n != 5 {
			t.Fatalf("SweepExpiredLeases: n=%d err=%v (want 5)", n, err)
		}
		for _, disp := range []string{WorkDispositionSuperseded, WorkDispositionCancelled} {
			st, retries, gotDisp := readState(t, s, "sweep-marked-"+disp)
			if st != "DONE" || retries != 0 || gotDisp.String != disp {
				t.Fatalf("SweepExpiredLeases on %s row: state=%s retries=%d disp=%q, want DONE/0/%s", disp, st, retries, gotDisp.String, disp)
			}
		}
		for i, msg := range []string{"superseded by newer firing", "alarm cancelled", "ordinary error"} {
			st, retries, gotDisp := readState(t, s, "sweep-ordinary-"+string(rune('a'+i)))
			if st != "PENDING" || retries != 1 || gotDisp.Valid {
				t.Fatalf("SweepExpiredLeases on ordinary row with error_msg=%q: state=%s retries=%d disp=%v, want PENDING/1/NULL", msg, st, retries, gotDisp)
			}
		}
	})
}

func TestTimerCoalescingAndLegacyOutboxHistories(t *testing.T) {
	mkWake := func(alarmID, schedID string, deadline int64) (deliveryID string, item *WorkItem, sched TimerFiringSchedule) {
		payload, _ := json.Marshal(map[string]any{
			"alarm_id":    alarmID,
			"deadline":    deadline,
			"schedule_id": schedID,
			"message":     "ping",
		})
		if schedID != "" {
			deliveryID = "timer_" + alarmID + "_" + itoa64(deadline) + "@" + schedID
			item = &WorkItem{
				ID: "wake_" + deliveryID, Kind: "wake.timer", Payload: string(payload),
				DedupKey: alarmID + "@" + itoa64(deadline) + "@" + schedID, Source: "time", Priority: 1,
			}
		} else {
			deliveryID = "timer_" + alarmID + "_" + itoa64(deadline)
			item = &WorkItem{
				ID: "wake_" + deliveryID, Kind: "wake.timer", Payload: string(payload),
				DedupKey: alarmID + "@" + itoa64(deadline), Source: "time", Priority: 1,
			}
		}
		sched = TimerFiringSchedule{AlarmID: alarmID, Deadline: deadline, ScheduleID: schedID, RequireAlarm: true}
		return deliveryID, item, sched
	}

	t.Run("forward_backlog_and_reverse_arrival_within_same_schedule_preserve_all_notices", func(t *testing.T) {
		s := wqStore(t)
		every := int64(1000)
		if err := s.SetAlarm("rec_1", "timers", "wall", 1000, &every, `{"message":"tick"}`); err != nil {
			t.Fatal(err)
		}
		al, _, _ := s.AlarmByID("rec_1")

		d1, w1, sc1 := mkWake("rec_1", al.ScheduleID, 1000)
		if added, stale, err := s.AddTimerNoticeWithWork(d1, "notice T1", w1, sc1); err != nil || !added || stale {
			t.Fatalf("T1: added=%t stale=%t err=%v", added, stale, err)
		}
		claimed, err := s.ClaimWork([]string{"wake.timer"}, time.Now().UTC().UnixMilli())
		if err != nil || claimed == nil || claimed.ID != w1.ID {
			t.Fatalf("claim T1: %+v %v", claimed, err)
		}

		if _, err := s.UpdateAlarmDeadlineScheduleCAS("rec_1", al.ScheduleID, 1000, 2000); err != nil {
			t.Fatal(err)
		}
		d2, w2, sc2 := mkWake("rec_1", al.ScheduleID, 2000)
		if added, stale, err := s.AddTimerNoticeWithWork(d2, "notice T2", w2, sc2); err != nil || !added || stale {
			t.Fatalf("T2: added=%t stale=%t err=%v", added, stale, err)
		}

		if _, err := s.UpdateAlarmDeadlineScheduleCAS("rec_1", al.ScheduleID, 2000, 3000); err != nil {
			t.Fatal(err)
		}
		d3, w3, sc3 := mkWake("rec_1", al.ScheduleID, 3000)
		if added, stale, err := s.AddTimerNoticeWithWork(d3, "notice T3", w3, sc3); err != nil || !added || stale {
			t.Fatalf("T3: added=%t stale=%t err=%v", added, stale, err)
		}

		if _, err := s.UpdateAlarmDeadlineScheduleCAS("rec_1", al.ScheduleID, 3000, 500); err != nil {
			t.Fatal(err)
		}
		d0, w0, sc0 := mkWake("rec_1", al.ScheduleID, 500)
		if added, stale, err := s.AddTimerNoticeWithWork(d0, "notice T0", w0, sc0); err != nil || added || stale {
			t.Fatalf("reverse T0: added=%t stale=%t err=%v (want false, false, nil)", added, stale, err)
		}

		for _, id := range []string{d0, d1, d2, d3} {
			if _, err := s.OutboxContent(id); err != nil {
				t.Fatalf("missing outbox notice %s: %v", id, err)
			}
		}

		check := func(id, wantState, wantDisp string) {
			t.Helper()
			var st string
			var disp sql.NullString
			if err := s.DB().QueryRow(`SELECT state, terminal_disposition FROM work_queue WHERE id = ?`, id).Scan(&st, &disp); err != nil {
				t.Fatal(err)
			}
			if st != wantState || disp.String != wantDisp {
				t.Fatalf("%s: got (%s, %q), want (%s, %q)", id, st, disp.String, wantState, wantDisp)
			}
		}
		check(w1.ID, "CLAIMED", WorkDispositionSuperseded)
		check(w2.ID, "DONE", WorkDispositionSuperseded)
		check(w3.ID, "PENDING", "")
		check(w0.ID, "DONE", WorkDispositionSuperseded)

		if err := s.FailWork(w1.ID, "interrupted"); err != nil {
			t.Fatal(err)
		}
		check(w1.ID, "DONE", WorkDispositionSuperseded)
	})

	t.Run("legacy_outbox_owed_vs_cancelled_vs_accepted_oneshot", func(t *testing.T) {
		s := wqStore(t)

		if _, err := s.DB().Exec(`INSERT INTO alarms (alarm_id, owner_name, clock, deadline, repeat_every, payload, schedule_id) VALUES ('leg_owed', 'timers', 'wall', 500, NULL, '{"message":"owed"}', NULL)`); err != nil {
			t.Fatal(err)
		}
		if _, err := s.AddOutboxNoticeOnce("timer_leg_owed_500", "operator", "", "original legacy text", nil); err != nil {
			t.Fatal(err)
		}
		dLeg, wLeg, scLeg := mkWake("leg_owed", "", 500)
		if added, stale, err := s.AddTimerNoticeWithWork(dLeg, "rewritten text", wLeg, scLeg); err != nil || !added || stale {
			t.Fatalf("legacy owed upgrade: added=%t stale=%t err=%v (want true, false, nil)", added, stale, err)
		}
		if got, err := s.OutboxContent(dLeg); err != nil || got != "original legacy text" {
			t.Fatalf("legacy outbox text rewritten: %q %v", got, err)
		}

		if _, err := s.DB().Exec(`INSERT INTO alarms (alarm_id, owner_name, clock, deadline, repeat_every, payload, schedule_id) VALUES ('leg_canc', 'timers', 'wall', 600, NULL, '{"message":"canc"}', NULL)`); err != nil {
			t.Fatal(err)
		}
		if _, err := s.AddOutboxNoticeOnce("timer_leg_canc_600", "operator", "", "surviving old notice", nil); err != nil {
			t.Fatal(err)
		}
		if err := s.CancelAlarm("timers", "leg_canc"); err != nil {
			t.Fatal(err)
		}
		dCanc, wCanc, scCanc := mkWake("leg_canc", "", 600)
		if added, stale, err := s.AddTimerNoticeWithWork(dCanc, "late rewrite", wCanc, scCanc); err != nil || added || !stale {
			t.Fatalf("cancelled alarm with surviving outbox: added=%t stale=%t err=%v (want false, true, nil)", added, stale, err)
		}
		var nWork int
		if err := s.DB().QueryRow(`SELECT COUNT(*) FROM work_queue WHERE id = ?`, wCanc.ID).Scan(&nWork); err != nil || nWork != 0 {
			t.Fatalf("cancelled alarm created wake row: count=%d err=%v", nWork, err)
		}
		if got, err := s.OutboxContent(dCanc); err != nil || got != "surviving old notice" {
			t.Fatalf("surviving old notice altered: %q %v", got, err)
		}

		if err := s.SetAlarm("one_shot", "timers", "wall", 700, nil, `{"message":"once"}`); err != nil {
			t.Fatal(err)
		}
		alOne, _, _ := s.AlarmByID("one_shot")
		dOne, wOne, scOne := mkWake("one_shot", alOne.ScheduleID, 700)
		if added, stale, err := s.AddTimerNoticeWithWork(dOne, "once notice", wOne, scOne); err != nil || !added || stale {
			t.Fatalf("one-shot first commit: added=%t stale=%t err=%v", added, stale, err)
		}
		if del, err := s.DeleteAlarmScheduleCAS("one_shot", alOne.ScheduleID, 700); err != nil || !del {
			t.Fatalf("delete one-shot alarm: del=%t err=%v", del, err)
		}

		if added, stale, err := s.AddTimerNoticeWithWork(dOne, "duplicate rendering", wOne, scOne); err != nil || added || stale {
			t.Fatalf("accepted one-shot duplicate dispatch: added=%t stale=%t err=%v (want false, false, nil)", added, stale, err)
		}
		if got, err := s.OutboxContent(dOne); err != nil || got != "once notice" {
			t.Fatalf("accepted one-shot notice altered: %q %v", got, err)
		}
	})
}

func itoa64(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}
