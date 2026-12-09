package cognitive

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/store/rows"
)

type scriptedAlarmEnqueuer struct {
	mu      sync.Mutex
	results map[int64]error
	calls   []int64
}

func (s *scriptedAlarmEnqueuer) EnqueueAlarm(a rows.Alarm, _ uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, a.Deadline)
	return s.results[a.Deadline]
}

type noopOwner struct{ name string }

func (o noopOwner) Name() string { return o.name }
func (o noopOwner) OnAlarm(_ context.Context, _, _ string, _ int64, _ string) AlarmResult {
	return AlarmResult{Accepted: true}
}

func TestTIMEExhaustedWarningW1PollsRestartSecondDeadlineAndReadError(t *testing.T) {
	tm1, st := newTIME(t)
	tm1.RegisterOwner(noopOwner{name: "timers"})
	enq := &scriptedAlarmEnqueuer{
		results: map[int64]error{
			1000: rows.ErrWorkExhausted,
			2000: nil,
			3000: errors.New("sqlite: disk I/O error"),
		},
	}
	tm1.SetAlarmEnqueuer(enq)

	countExhausted := func(s string) int {
		return strings.Count(s, "exhausted 3 consumed claims")
	}

	buf1 := logsink.CaptureForTest(t)

	a1 := rows.Alarm{AlarmID: "a1", OwnerName: "timers", Clock: "wall", Deadline: 1000, ScheduleID: "sched-1"}
	tm1.dispatchAlarm(t.Context(), a1)
	if got := countExhausted(buf1.String()); got != 1 {
		t.Fatalf("first exhausted poll warnings=%d; want 1\n%s", got, buf1.String())
	}

	tm1.mu.Lock()
	delete(tm1.pendingDispatch, a1.AlarmID)
	tm1.mu.Unlock()
	tm1.dispatchAlarm(t.Context(), a1)
	if got := countExhausted(buf1.String()); got != 1 {
		t.Fatalf("repeated poll emitted duplicate W1 warning: count=%d; want 1\n%s", got, buf1.String())
	}

	a2 := rows.Alarm{AlarmID: "a1", OwnerName: "timers", Clock: "wall", Deadline: 2000}
	tm1.mu.Lock()
	delete(tm1.pendingDispatch, a2.AlarmID)
	tm1.mu.Unlock()
	tm1.dispatchAlarm(t.Context(), a2)
	if got := countExhausted(buf1.String()); got != 1 {
		t.Fatalf("healthy second deadline triggered exhaustion warning: %d\n%s", got, buf1.String())
	}
	enq.mu.Lock()
	enq.results[2000] = rows.ErrWorkExhausted
	enq.mu.Unlock()
	tm1.mu.Lock()
	delete(tm1.pendingDispatch, a2.AlarmID)
	tm1.mu.Unlock()
	tm1.dispatchAlarm(t.Context(), a2)
	if got := countExhausted(buf1.String()); got != 2 {
		t.Fatalf("exhausted second deadline did not emit its own warning: count=%d; want 2\n%s", got, buf1.String())
	}
	tm1.mu.Lock()
	delete(tm1.pendingDispatch, a2.AlarmID)
	tm1.mu.Unlock()
	tm1.dispatchAlarm(t.Context(), a2)
	if got := countExhausted(buf1.String()); got != 2 {
		t.Fatalf("repeated poll on second deadline duplicated warning: count=%d; want 2\n%s", got, buf1.String())
	}

	a3 := rows.Alarm{AlarmID: "a1", OwnerName: "timers", Clock: "wall", Deadline: 3000}
	tm1.mu.Lock()
	delete(tm1.pendingDispatch, a3.AlarmID)
	tm1.mu.Unlock()
	tm1.dispatchAlarm(t.Context(), a3)
	if got := countExhausted(buf1.String()); got != 2 {
		t.Fatalf("DB read error falsely emitted exhaustion warning: count=%d; want 2\n%s", got, buf1.String())
	}
	if !strings.Contains(buf1.String(), "enqueue failed (row preserved for retry): sqlite: disk I/O error") {
		t.Fatalf("DB read error did not log enqueue failure:\n%s", buf1.String())
	}
	enq.mu.Lock()
	enq.results[3000] = rows.ErrWorkExhausted
	enq.mu.Unlock()
	tm1.mu.Lock()
	delete(tm1.pendingDispatch, a3.AlarmID)
	tm1.mu.Unlock()
	tm1.dispatchAlarm(t.Context(), a3)
	if got := countExhausted(buf1.String()); got != 3 {
		t.Fatalf("confirmed exhaustion after earlier DB read error was suppressed: count=%d; want 3\n%s", got, buf1.String())
	}

	a1Gen2 := rows.Alarm{AlarmID: "a1", OwnerName: "timers", Clock: "wall", Deadline: 1000, ScheduleID: "sched-2"}
	tm1.mu.Lock()
	delete(tm1.pendingDispatch, a1Gen2.AlarmID)
	tm1.mu.Unlock()
	tm1.dispatchAlarm(t.Context(), a1Gen2)
	if got := countExhausted(buf1.String()); got != 4 {
		t.Fatalf("re-armed schedule generation at same deadline did not emit its own W1 warning: count=%d; want 4\n%s", got, buf1.String())
	}
	tm1.mu.Lock()
	delete(tm1.pendingDispatch, a1Gen2.AlarmID)
	tm1.mu.Unlock()
	tm1.dispatchAlarm(t.Context(), a1Gen2)
	if got := countExhausted(buf1.String()); got != 4 {
		t.Fatalf("repeated poll on re-armed schedule generation duplicated warning: count=%d; want 4\n%s", got, buf1.String())
	}

	buf2 := logsink.CaptureForTest(t)
	tm2 := NewTIME(st, st)
	tm2.RegisterOwner(noopOwner{name: "timers"})
	tm2.SetAlarmEnqueuer(enq)
	tm2.dispatchAlarm(t.Context(), a1)
	if got := countExhausted(buf2.String()); got != 1 {
		t.Fatalf("restarted process W1 warning count=%d; want 1\n%s", got, buf2.String())
	}
	tm2.mu.Lock()
	delete(tm2.pendingDispatch, a1.AlarmID)
	tm2.mu.Unlock()
	tm2.dispatchAlarm(t.Context(), a1)
	if got := countExhausted(buf2.String()); got != 1 {
		t.Fatalf("restarted process duplicated W1 warning: count=%d; want 1\n%s", got, buf2.String())
	}
}
