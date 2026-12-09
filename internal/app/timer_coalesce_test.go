package app

import (
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/identity"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func TestTimerFiringAlarmIDRoundTripWithUnderscores(t *testing.T) {
	const alarmID = "promise_work_123"
	const schedID = "019a4f8b9c0d7e1f8a2b3c4d5e6f7081"

	legacy := identity.TimerWake{AlarmID: alarmID, Deadline: 42}
	if got := legacy.DeliveryID(); got != "timer_promise_work_123_42" {
		t.Fatalf("legacy DeliveryID = %q", got)
	}
	if got := identity.TimerFiringAlarmID(legacy.DeliveryID()); got != alarmID {
		t.Fatalf("legacy TimerFiringAlarmID = %q, want %q", got, alarmID)
	}

	gen := identity.TimerWake{AlarmID: alarmID, Deadline: 42, ScheduleID: schedID}
	if got := gen.DeliveryID(); got != "timer_promise_work_123_42@"+schedID {
		t.Fatalf("generation DeliveryID = %q", got)
	}
	if got := identity.TimerFiringAlarmID(gen.DeliveryID()); got != alarmID {
		t.Fatalf("generation TimerFiringAlarmID = %q, want %q", got, alarmID)
	}
}

func TestTimerRearmAndCancelThroughRealScheduler(t *testing.T) {
	t.Run("rearm_earlier_deadline_runs_through_real_scheduler_upsert_and_promise_cancel", func(t *testing.T) {
		for _, mode := range []string{"upsert", "cancel_promise_reuse"} {
			t.Run(mode, func(t *testing.T) {
				seen := make(chan string, 8)
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method != http.MethodPost {
						fmt.Fprint(w, `{"data":[]}`)
						return
					}
					b, _ := io.ReadAll(r.Body)
					seen <- requestText(t, string(b))
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, textReply("ok"))
				}))
				defer srv.Close()

				a, _ := liveIdentity(t, t.TempDir(), srv.URL)
				defer stopApp(t, a)

				alarmID := "rearm_early_1"
				if mode == "cancel_promise_reuse" {
					alarmID = identity.PromiseAlarmID("ws_rearm_1")
				}
				now := time.Now().UTC().UnixMilli()
				t2 := now - 1000
				t1 := now - 2000

				if err := a.store.SetAlarm(alarmID, "timers", "wall", t2, nil, `{"message":"SCHEDULE-ONE-T2"}`); err != nil {
					t.Fatal(err)
				}
				a.timeFac.TimeWake()
				select {
				case txt := <-seen:
					if !strings.Contains(txt, "SCHEDULE-ONE-T2") {
						t.Fatalf("first wake missing S1 message: %s", txt)
					}
				case <-time.After(15 * time.Second):
					t.Fatal("S1 at T2 did not fire through real scheduler")
				}
				waitFor(t, "S1 wake DONE", func() bool {
					var n int
					_ = a.store.DB().QueryRow(`SELECT COUNT(*) FROM work_queue WHERE kind = ? AND state = 'DONE'`, identity.TimerWakeWorkKind).Scan(&n)
					return n == 1
				})

				if mode == "cancel_promise_reuse" {
					if err := a.store.SetAlarm(alarmID, "timers", "wall", now+600_000, nil, `{"message":"FUTURE-HOLD"}`); err != nil {
						t.Fatal(err)
					}
					if err := a.store.CancelAlarm("timers", alarmID); err != nil {
						t.Fatal(err)
					}
				}
				if err := a.store.SetAlarm(alarmID, "timers", "wall", t1, nil, `{"message":"SCHEDULE-TWO-T1"}`); err != nil {
					t.Fatal(err)
				}
				a.timeFac.TimeWake()
				select {
				case txt := <-seen:
					if !strings.Contains(txt, "SCHEDULE-TWO-T1") {
						t.Fatalf("second wake missing S2 message: %s", txt)
					}
				case <-time.After(15 * time.Second):
					t.Fatal("rearmed earlier S2 at T1 was wrongly suppressed by old S1 DONE wake at T2")
				}
			})
		}
	})

	t.Run("identical_deadline_rearm_and_stale_replay_across_restart", func(t *testing.T) {
		var calls atomic.Int32
		seen := make(chan string, 8)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
				fmt.Fprint(w, `{"data":[]}`)
				return
			}
			b, _ := io.ReadAll(r.Body)
			calls.Add(1)
			seen <- requestText(t, string(b))
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, textReply("ok"))
		}))
		defer srv.Close()

		dir := t.TempDir()
		a, _ := liveIdentity(t, dir, srv.URL)
		cfg := a.configSnapshot()

		const alarmID = "same_deadline_alarm"
		deadline := time.Now().UTC().UnixMilli() - 1000

		if err := a.store.SetAlarm(alarmID, "timers", "wall", deadline, nil, `{"message":"GEN-ONE-SAME-T"}`); err != nil {
			t.Fatal(err)
		}
		al1, ok, err := a.store.AlarmByID(alarmID)
		if err != nil || !ok || al1.ScheduleID == "" || strings.Contains(al1.ScheduleID, "_") {
			t.Fatalf("S1 alarm row invalid: %+v ok=%t err=%v", al1, ok, err)
		}
		a.timeFac.TimeWake()
		select {
		case txt := <-seen:
			if !strings.Contains(txt, "GEN-ONE-SAME-T") {
				t.Fatalf("S1 wake text: %s", txt)
			}
		case <-time.After(15 * time.Second):
			t.Fatal("S1 did not run")
		}
		waitFor(t, "S1 alarm deleted and wake DONE", func() bool {
			_, still, _ := a.store.AlarmByID(alarmID)
			var done int
			_ = a.store.DB().QueryRow(`SELECT COUNT(*) FROM work_queue WHERE kind = ? AND state = 'DONE'`, identity.TimerWakeWorkKind).Scan(&done)
			return !still && done == 1
		})

		stopApp(t, a)
		a2 := New(&cfg)
		if err := startLiveForTest(a2); err != nil {
			t.Fatal(err)
		}
		defer stopApp(t, a2)

		if err := a2.acquireTurn(t.Context()); err != nil {
			t.Fatal(err)
		}
		turnHeld := true
		defer func() {
			if turnHeld {
				a2.releaseTurn()
			}
		}()

		if err := a2.store.SetAlarm(alarmID, "timers", "wall", deadline, nil, `{"message":"GEN-TWO-SAME-T"}`); err != nil {
			t.Fatal(err)
		}
		al2, ok, err := a2.store.AlarmByID(alarmID)
		if err != nil || !ok || al2.ScheduleID == "" || al2.ScheduleID == al1.ScheduleID {
			t.Fatalf("S2 alarm row did not get distinct schedule_id: s1=%q s2=%+v", al1.ScheduleID, al2)
		}

		res1 := a2.timeFac.InvokeAlarmOwner(t.Context(), a2.timerOwner, al1)
		if err := a2.timeFac.ApplyAlarmTransitions(al1, res1, 1); err != nil {
			t.Fatalf("stale S1 transition failed: %v", err)
		}
		stillS2, ok, err := a2.store.AlarmByID(alarmID)
		if err != nil || !ok || stillS2.ScheduleID != al2.ScheduleID {
			t.Fatalf("stale S1 replay damaged S2's schedule row: %+v ok=%t err=%v", stillS2, ok, err)
		}

		a2.timeFac.TimeWake()
		wantDedupKey1 := fmt.Sprintf("%s@%d@%s", alarmID, deadline, al1.ScheduleID)
		wantDedupKey2 := fmt.Sprintf("%s@%d@%s", alarmID, deadline, al2.ScheduleID)
		wantNotice1 := identity.TimerWake{AlarmID: alarmID, Deadline: deadline, ScheduleID: al1.ScheduleID}.DeliveryID()
		wantNotice2 := identity.TimerWake{AlarmID: alarmID, Deadline: deadline, ScheduleID: al2.ScheduleID}.DeliveryID()
		waitFor(t, "S2 dispatched through real alarm.timers queue and recorded notice + wake", func() bool {
			var alarmDone, noticeCount, wakeCount int
			_ = a2.store.DB().QueryRow(`SELECT COUNT(*) FROM work_queue WHERE kind = 'alarm.timers' AND state = 'DONE'`).Scan(&alarmDone)
			_ = a2.store.DB().QueryRow(`SELECT COUNT(*) FROM outbox WHERE id LIKE 'timer_same_deadline_alarm_%'`).Scan(&noticeCount)
			_ = a2.store.DB().QueryRow(`SELECT COUNT(*) FROM work_queue WHERE kind = ?`, identity.TimerWakeWorkKind).Scan(&wakeCount)
			return alarmDone == 2 && noticeCount == 2 && wakeCount == 2
		})

		for _, dedupKey := range []string{wantDedupKey1, wantDedupKey2} {
			var state string
			if err := a2.store.DB().QueryRow(`SELECT state FROM work_queue WHERE dedup_key = ? AND kind = 'alarm.timers'`, dedupKey).Scan(&state); err != nil || state != "DONE" {
				t.Fatalf("expected alarm.timers work_queue dedup_key %q in state DONE, got state=%q err=%v", dedupKey, state, err)
			}
		}
		for _, noticeID := range []string{wantNotice1, wantNotice2} {
			var got string
			if err := a2.store.DB().QueryRow(`SELECT id FROM outbox WHERE id = ?`, noticeID).Scan(&got); err != nil {
				t.Fatalf("expected outbox notice %q, err=%v", noticeID, err)
			}
		}

		if err := (alarmEnqueuerAdapter{ex: a2.executor}).EnqueueAlarm(al2, 0); err != nil {
			t.Fatalf("duplicate EnqueueAlarm(S2): %v", err)
		}

		turnHeld = false
		a2.releaseTurn()
		select {
		case txt := <-seen:
			if !strings.Contains(txt, "GEN-TWO-SAME-T") {
				t.Fatalf("S2 wake text: %s", txt)
			}
		case <-time.After(15 * time.Second):
			t.Fatal("S2 did not execute through real queue")
		}
		waitFor(t, "S2 wake DONE", func() bool {
			var done int
			_ = a2.store.DB().QueryRow(`SELECT COUNT(*) FROM work_queue WHERE kind = ? AND state = 'DONE'`, identity.TimerWakeWorkKind).Scan(&done)
			return done == 2
		})
		if calls.Load() != 2 {
			t.Fatalf("expected exactly 2 wake turns (S1 once, S2 once), got %d", calls.Load())
		}
	})

	t.Run("safe_transient_notice_id_matches_durable_replay_for_generation_and_legacy_alarms", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
				fmt.Fprint(w, `{"data":[]}`)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, textReply("ok"))
		}))
		defer srv.Close()

		dir := t.TempDir()
		a, _ := liveIdentity(t, dir, srv.URL)
		cfg := a.configSnapshot()

		future := time.Now().UTC().UnixMilli() + 60_000
		due := time.Now().UTC().UnixMilli() - 1000
		if err := a.store.SetAlarm("safe_gen_alarm", "timers", "wall", future, nil, `{"message":"SAFE-GEN"}`); err != nil {
			t.Fatal(err)
		}
		alGen, ok, err := a.store.AlarmByID("safe_gen_alarm")
		if err != nil || !ok || alGen.ScheduleID == "" {
			t.Fatalf("safe_gen_alarm missing schedule_id: %+v ok=%t err=%v", alGen, ok, err)
		}
		if _, err := a.store.DB().Exec(
			`INSERT INTO alarms (alarm_id, owner_name, clock, deadline, repeat_every, payload, schedule_id) VALUES (?, 'timers', 'wall', ?, NULL, ?, NULL)`,
			"safe_legacy_alarm", future, `{"message":"SAFE-LEGACY"}`,
		); err != nil {
			t.Fatal(err)
		}

		sc := watchScreen(t, a)
		if _, err := a.store.DB().Exec(`UPDATE alarms SET deadline = ? WHERE alarm_id IN ('safe_gen_alarm', 'safe_legacy_alarm')`, due); err != nil {
			t.Fatal(err)
		}
		a.enterSafe("test safe delivery id correlation")
		a.timeFac.TimeWake()

		wantGen := identity.TimerWake{AlarmID: "safe_gen_alarm", Deadline: due, ScheduleID: alGen.ScheduleID}.DeliveryID()
		wantLegacy := identity.TimerWake{AlarmID: "safe_legacy_alarm", Deadline: due, ScheduleID: ""}.DeliveryID()
		if wantLegacy != fmt.Sprintf("timer_safe_legacy_alarm_%d", due) {
			t.Fatalf("legacy DeliveryID = %q", wantLegacy)
		}

		seenTransient := map[string]bool{}
		deadlineWait := time.After(15 * time.Second)
		for len(seenTransient) < 2 {
			select {
			case item := <-sc.items:
				if item.ID == wantGen || item.ID == wantLegacy {
					seenTransient[item.ID] = true
				}
			case <-deadlineWait:
				t.Fatalf("timed out waiting for SAFE transient notices; got=%v want={%q, %q}", seenTransient, wantGen, wantLegacy)
			}
		}

		stopApp(t, a)
		a2 := New(&cfg)
		if err := startLiveForTest(a2); err != nil {
			t.Fatal(err)
		}
		defer stopApp(t, a2)
		a2.timeFac.TimeWake()

		waitFor(t, "durable replay wrote matching outbox delivery IDs", func() bool {
			var n int
			_ = a2.store.DB().QueryRow(`SELECT COUNT(*) FROM outbox WHERE id IN (?, ?)`, wantGen, wantLegacy).Scan(&n)
			return n == 2
		})
	})

	t.Run("same_schedule_backlog_coalesces_to_latest_and_cancel_stops_pending_wake", func(t *testing.T) {
		var calls atomic.Int32
		seen := make(chan string, 8)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
				fmt.Fprint(w, `{"data":[]}`)
				return
			}
			b, _ := io.ReadAll(r.Body)
			calls.Add(1)
			seen <- requestText(t, string(b))
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, textReply("ok"))
		}))
		defer srv.Close()

		a, _ := liveIdentity(t, t.TempDir(), srv.URL)
		defer stopApp(t, a)

		if err := a.acquireTurn(t.Context()); err != nil {
			t.Fatal(err)
		}

		every := int64(500)
		base := time.Now().UTC().UnixMilli() - 5000
		if err := a.store.SetAlarm("repeat_coal", "timers", "wall", base, &every, `{"message":"TICK-1"}`); err != nil {
			t.Fatal(err)
		}
		al, _, _ := a.store.AlarmByID("repeat_coal")
		for i, msg := range []string{"TICK-1", "TICK-2", "TICK-3"} {
			dl := base + int64(i)*every
			if i > 0 {
				if _, err := a.store.UpdateAlarmDeadlineScheduleCAS("repeat_coal", al.ScheduleID, base+int64(i-1)*every, dl); err != nil {
					t.Fatal(err)
				}
			}
			al.Deadline = dl
			al.Payload = `{"message":"` + msg + `"}`
			res := a.timeFac.InvokeAlarmOwner(t.Context(), a.timerOwner, al)
			if !res.Accepted {
				t.Fatalf("tick %d refused: %+v", i+1, res)
			}
		}

		if err := a.store.SetAlarm("cancel_me", "timers", "wall", base, nil, `{"message":"NEVER-WAKE"}`); err != nil {
			t.Fatal(err)
		}
		alCancel, _, _ := a.store.AlarmByID("cancel_me")
		if res := a.timeFac.InvokeAlarmOwner(t.Context(), a.timerOwner, alCancel); !res.Accepted {
			t.Fatalf("cancel_me first fire: %+v", res)
		}
		if err := a.store.CancelAlarm("timers", "cancel_me"); err != nil {
			t.Fatal(err)
		}

		staleCancel := alCancel
		staleCancel.Deadline = base + 123
		if res := a.timeFac.InvokeAlarmOwner(t.Context(), a.timerOwner, staleCancel); !res.Stale || res.Accepted {
			t.Fatalf("stale cancelled dispatch = %+v, want Stale=true Accepted=false", res)
		}

		a.releaseTurn()
		select {
		case txt := <-seen:
			if !strings.Contains(txt, "TICK-3") {
				t.Fatalf("expected latest coalesced TICK-3, got: %s", txt)
			}
		case <-time.After(15 * time.Second):
			t.Fatal("latest coalesced wake TICK-3 did not run")
		}
		waitFor(t, "all wake.timer rows DONE", func() bool {
			var live int
			_ = a.store.DB().QueryRow(`SELECT COUNT(*) FROM work_queue WHERE kind = ? AND state IN ('PENDING','CLAIMED')`, identity.TimerWakeWorkKind).Scan(&live)
			return live == 0
		})
		if calls.Load() != 1 {
			t.Fatalf("expected 1 coalesced wake turn (TICK-3 only), got %d", calls.Load())
		}

		var nNotices int
		_ = a.store.DB().QueryRow(`SELECT COUNT(*) FROM outbox WHERE id LIKE 'timer_repeat_coal_%'`).Scan(&nNotices)
		if nNotices != 3 {
			t.Fatalf("recurring outbox notices = %d, want 3", nNotices)
		}

		var disp sql.NullString
		_ = a.store.DB().QueryRow(`SELECT terminal_disposition FROM work_queue WHERE kind = ? AND json_extract(payload, '$.alarm_id') = 'cancel_me'`, identity.TimerWakeWorkKind).Scan(&disp)
		if disp.String != store.WorkDispositionCancelled {
			t.Fatalf("cancel_me disposition = %q, want %q", disp.String, store.WorkDispositionCancelled)
		}
	})
}
