package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/identity"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

type screen struct {
	items chan dashboard.OutboxItem
}

func watchScreen(t *testing.T, a *App) *screen {
	t.Helper()
	conn := dialWSS(t, a.dashboard.Origin())
	s := &screen{items: make(chan dashboard.OutboxItem, 256)}
	ready, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		announced := false
		for {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
			_, data, err := conn.Read(ctx)
			cancel()
			if err != nil {
				return
			}
			var msg struct {
				Type      string                 `json:"type"`
				RequestID string                 `json:"request_id"`
				Outbox    []dashboard.OutboxItem `json:"outbox"`
			}
			if json.Unmarshal(data, &msg) != nil {
				continue
			}
			if msg.Type == "probe" && msg.RequestID == "timer-screen-ready" && !announced {
				announced = true
				close(ready)
			}
			if msg.Type == "outbox" {
				for _, o := range msg.Outbox {
					select {
					case s.items <- o:
					case <-t.Context().Done():
						return
					}
				}
			}
		}
	}()
	t.Cleanup(func() {
		conn.CloseNow()
		<-done
	})

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	if err := wsjsonWrite(ctx, conn, map[string]any{"type": "probe", "request_id": "timer-screen-ready"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ready:
	case <-done:
		t.Fatal("timer screen closed before its readiness reply")
	case <-ctx.Done():
		t.Fatal("timer screen readiness:", ctx.Err())
	}
	return s
}

func TestTimerScreenWaitsForItsProbeAndKeepsStartupOutbox(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()

		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var request dashboard.ClientMessage
		if err := json.Unmarshal(data, &request); err != nil || request.Type != "probe" || request.RequestID != "timer-screen-ready" {
			t.Errorf("readiness request: %s (%v)", data, err)
			return
		}
		for _, msg := range []dashboard.ServerMessage{
			{Type: "outbox", Outbox: []dashboard.OutboxItem{{ID: "startup-notice", Content: "keep me"}}},
			{Type: "probe", RequestID: request.RequestID},
		} {
			if err := wsjsonWrite(ctx, conn, msg); err != nil {
				t.Error(err)
				return
			}
		}
		_, _, _ = conn.Read(ctx)
	}))
	t.Cleanup(srv.Close)
	a := &App{dashboard: dashboard.New("127.0.0.1", 0, &dashboard.WSHandler{})}
	a.dashboard.SetOrigin(srv.URL)
	scr := watchScreen(t, a)
	select {
	case got := <-scr.items:
		if got.ID != "startup-notice" || got.Content != "keep me" {
			t.Fatalf("startup outbox changed: %+v", got)
		}
	default:
		t.Fatal("screen returned before collecting the outbox preceding its readiness reply")
	}
}

func (s *screen) expect(t *testing.T, within time.Duration, id string) dashboard.OutboxItem {
	t.Helper()
	deadline := time.After(within)
	for {
		select {
		case o := <-s.items:
			if o.ID == id {
				return o
			}
		case <-deadline:
			t.Fatalf("no transient push with id %s within %v", id, within)
		}
	}
}

func (s *screen) expectPrefix(t *testing.T, within time.Duration, prefix string) dashboard.OutboxItem {
	t.Helper()
	deadline := time.After(within)
	for {
		select {
		case o := <-s.items:
			if strings.HasPrefix(o.ID, prefix) {
				return o
			}
		case <-deadline:
			t.Fatalf("no transient push with id prefix %s within %v", prefix, within)
		}
	}
}

func (s *screen) expectAll(t *testing.T, within time.Duration, want map[string]bool) {
	t.Helper()
	deadline := time.After(within)
	for len(want) > 0 {
		select {
		case o := <-s.items:
			delete(want, o.ID)
		case <-deadline:
			t.Fatalf("no transient push for %d id(s) within %v: %v", len(want), within, want)
		}
	}
}

func (s *screen) quiet(t *testing.T, for_ time.Duration) {
	t.Helper()
	select {
	case o := <-s.items:
		t.Fatalf("an unexpected push: %s: %q", o.ID, o.Content)
	case <-time.After(for_):
	}
}

func evaluateNow(t *testing.T, a *App) {
	t.Helper()
	if err := a.timeFac.EvaluateAll(a.bgCtx); err != nil {
		t.Fatal(err)
	}
}

func waitPast(ms int64) {
	if d := time.Until(time.UnixMilli(ms)); d > 0 {
		time.Sleep(d + 50*time.Millisecond)
	}
}

func timedPass(t *testing.T, a *App) (start, end int64) {
	t.Helper()
	start = time.Now().UnixMilli()
	evaluateNow(t, a)
	return start, time.Now().UnixMilli()
}

func nextBoundary(deadline, period, at int64) int64 {
	k := int64(1)
	if at >= deadline+period {
		k = (at-deadline)/period + 1
	}
	return deadline + k*period
}

const safeTickPeriod = 1000

func nextSafeTick(t *testing.T, a *App, scr *screen, deadline, start, end int64) (int64, []string) {
	t.Helper()
	lo := nextBoundary(deadline, safeTickPeriod, start)
	hi := nextBoundary(deadline, safeTickPeriod, end)
	waitPast(hi)
	evaluateNow(t, a)
	first := timerDeliveryID(t, a, "tick", deadline)
	got, seen := scr.expectWhere(t, 15*time.Second, "timer_tick_ after "+first, func(id string) bool {
		return strings.HasPrefix(id, "timer_tick_") && id != first
	})
	var n int64
	if _, err := fmt.Sscanf(got.ID, "timer_tick_%d", &n); err != nil || timerDeliveryID(t, a, "tick", n) != got.ID {
		t.Fatalf("the next notice's id names no deadline for tick's schedule: %s", got.ID)
	}
	if n <= deadline || (n-deadline)%safeTickPeriod != 0 || n < lo || n > hi {
		t.Fatalf("the next notice is for %d: want a period boundary after %d, from %d to %d", n, deadline, lo, hi)
	}
	return n, seen
}

func (s *screen) expectWhere(t *testing.T, within time.Duration, what string, match func(id string) bool) (dashboard.OutboxItem, []string) {
	t.Helper()
	deadline := time.After(within)
	var before []string
	for {
		select {
		case o := <-s.items:
			if match(o.ID) {
				return o, before
			}
			before = append(before, o.ID)
		case <-deadline:
			t.Fatalf("no transient push with id %s within %v", what, within)
		}
	}
}

func (s *screen) expectExactly(t *testing.T, within time.Duration, id string) []string {
	t.Helper()
	_, before := s.expectWhere(t, within, id, func(got string) bool { return got == id })
	return before
}

func armTimer(t *testing.T, a *App, args map[string]any) int64 {
	t.Helper()
	if _, err := a.engine.ExecuteAction(context.Background(), "verb", "timer", args); err != nil {
		t.Fatal(err)
	}
	return alarmDeadline(t, a, args["id"].(string))
}

func alarmDeadline(t *testing.T, a *App, id string) int64 {
	t.Helper()
	rows, err := a.store.DueAlarms("wall", int64(1)<<62, 1000)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.AlarmID == id {
			return r.Deadline
		}
	}
	t.Fatalf("alarm %s is not in the table", id)
	return 0
}

func timerDeliveryID(t *testing.T, a *App, id string, deadline int64) string {
	t.Helper()
	row, found, err := a.store.AlarmByID(id)
	if err != nil || !found {
		t.Fatalf("alarm %s is not in the table: found=%v err=%v", id, found, err)
	}
	return identity.TimerWake{AlarmID: id, Deadline: deadline, ScheduleID: row.ScheduleID}.DeliveryID()
}

func alarmPresent(t *testing.T, a *App, id string) bool {
	t.Helper()
	rows, err := a.store.DueAlarms("wall", int64(1)<<62, 1000)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.AlarmID == id {
			return true
		}
	}
	return false
}

type frozenSnapshot struct {
	tables map[string]string
	ledger string
}

func snapshotUnderSafe(t *testing.T, a *App, ledgerPath string) frozenSnapshot {
	t.Helper()
	ledger, _ := fileDigest(t, ledgerPath)
	return frozenSnapshot{tables: projectionSnapshot(t, a.store), ledger: ledger}
}

func (s frozenSnapshot) unchanged(t *testing.T, a *App, ledgerPath string) {
	t.Helper()
	after := projectionSnapshot(t, a.store)
	for name, digest := range s.tables {
		if after[name] != digest {
			t.Errorf("table %s changed under the freeze: %s -> %s", name, digest, after[name])
		}
	}
	if len(after) != len(s.tables) {
		t.Errorf("the set of tables changed under the freeze: %d -> %d", len(s.tables), len(after))
	}
	if got, _ := fileDigest(t, ledgerPath); got != s.ledger {
		t.Error("the ledger's bytes changed under SAFE")
	}
}

func TestSafeTimerFiresTransientlyAndWritesNothing(t *testing.T) {
	dir := t.TempDir()
	forbidden := filepath.Join(dir, "must-not-exist.txt")
	llm, srv := newScriptedToolLLM(t, "SAFEWAKE", []toolStep{
		{"ls", map[string]any{"path": "."}},
		{"write", map[string]any{"file_path": forbidden, "content": "x"}},
	}, "VERDICT: awake", -1)
	app, ledgerPath := liveIdentity(t, dir, srv.URL)
	defer stopApp(t, app)

	app.timeFac.Stop()

	deadline := armTimer(t, app, map[string]any{
		"action": "set", "id": "wakeup", "tag": "safe", "when": time.Now().Add(-time.Minute).UTC().Format(time.RFC3339), "message": "SAFEWAKE look around",
	})
	app.enterSafe("test: integrity lost at runtime")
	if _, frozen := app.store.Frozen(); !frozen {
		t.Fatal("fixture: the transition must freeze the store")
	}
	before := snapshotUnderSafe(t, app, ledgerPath)
	scr := watchScreen(t, app)
	evaluateNow(t, app)

	notice := scr.expect(t, 15*time.Second, timerDeliveryID(t, app, "wakeup", deadline))
	if !strings.HasPrefix(notice.Content, "[timer wakeup #safe fired ") || !strings.HasSuffix(notice.Content, "] SAFEWAKE look around") {
		t.Fatalf("the notice reads like the floor would: %q", notice.Content)
	}
	reply := scr.expect(t, 30*time.Second, fmt.Sprintf("wake_wakeup_%d_safe", deadline))
	if reply.Content != "VERDICT: awake" {
		t.Fatalf("the wake's reply reaches the screen: %q", reply.Content)
	}

	seen := llm.results()
	if len(seen) != 2 {
		t.Fatalf("two tool results must reach the model, got %d: %q", len(seen), seen)
	}
	if !strings.Contains(seen[0], "  log"+string(filepath.Separator)+"\n") || !strings.Contains(seen[0], "kept by the host (on the substrate floor, or among the places the shell's wall keeps) were not listed") {
		t.Errorf("ls must run and list the directory: %q", seen[0])
	}
	if !strings.Contains(seen[1], "safe mode") {
		t.Errorf("a mutation must still be refused in SAFE, naming it: %q", seen[1])
	}
	if _, err := os.Stat(forbidden); !os.IsNotExist(err) {
		t.Errorf("the refused write must not have happened: %v", err)
	}
	events := app.safeTools.Events()
	if len(events) != 2 || events[0].Tool != "ls" || !events[0].Done || events[0].Outcome != "succeeded" {
		t.Fatalf("the wake's calls are in the transient record only: %+v", events)
	}

	evaluateNow(t, app)
	scr.quiet(t, 1500*time.Millisecond)
	before.unchanged(t, app, ledgerPath)
	if got := alarmDeadline(t, app, "wakeup"); got != deadline {
		t.Fatalf("the alarm row must be untouched: deadline %d, want %d", got, deadline)
	}
	if msgs, _ := app.engine.UndeliveredMessages(); len(msgs) != 0 {
		t.Fatalf("nothing durable was delivered: %+v", msgs)
	}
}

func TestSafeTimerFiresBehindAPageOfHeldRows(t *testing.T) {
	dir := t.TempDir()
	_, srv := newScriptedToolLLM(t, "SAFEWAKE", nil, "VERDICT: awake", -1)
	app, ledgerPath := liveIdentity(t, dir, srv.URL)
	defer stopApp(t, app)

	app.timeFac.Stop()

	at := time.Now().Add(-time.Minute).UnixMilli()
	const holds = 105
	for i := 0; i < holds; i++ {
		if err := app.store.SetAlarm(fmt.Sprintf("hold_%03d", i), app.continuity.AlarmOwner().Name(), "wall", at, nil, ""); err != nil {
			t.Fatal(err)
		}
	}

	deadline := armTimer(t, app, map[string]any{
		"action": "set", "id": "zz_wakeup", "when": time.Now().Add(-30 * time.Second).UTC().Format(time.RFC3339), "message": "SAFEWAKE behind the crowd",
	})
	app.enterSafe("test: integrity lost at runtime")
	before := snapshotUnderSafe(t, app, ledgerPath)
	scr := watchScreen(t, app)
	passDone := make(chan error, 1)
	go func() { passDone <- app.timeFac.EvaluateAll(app.bgCtx) }()

	notice := scr.expect(t, 15*time.Second, timerDeliveryID(t, app, "zz_wakeup", deadline))
	if !strings.Contains(notice.Content, "SAFEWAKE behind the crowd") {
		t.Fatalf("notice: %q", notice.Content)
	}
	scr.expect(t, 30*time.Second, fmt.Sprintf("wake_zz_wakeup_%d_safe", deadline))
	select {
	case err := <-passDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("TIME's pass did not finish")
	}
	before.unchanged(t, app, ledgerPath)
	for i := 0; i < holds; i++ {
		if got := alarmDeadline(t, app, fmt.Sprintf("hold_%03d", i)); got != at {
			t.Fatalf("a held row moved: hold_%03d at %d, want %d", i, got, at)
		}
	}
}

func TestSafeRecurringTimerFiresAgainAtTheNextBoundaryInMemory(t *testing.T) {
	dir := t.TempDir()
	_, srv := newScriptedToolLLM(t, "SAFEWAKE", nil, "VERDICT: tick", -1)
	app, ledgerPath := liveIdentity(t, dir, srv.URL)
	defer stopApp(t, app)

	app.timeFac.Stop()

	deadline := armTimer(t, app, map[string]any{
		"action": "set", "id": "tick", "duration": "5s", "every": "1s", "message": "SAFEWAKE tick",
	})
	app.enterSafe("test: integrity lost at runtime")
	before := snapshotUnderSafe(t, app, ledgerPath)
	scr := watchScreen(t, app)

	waitPast(deadline)
	start, end := timedPass(t, app)
	scr.expect(t, 15*time.Second, timerDeliveryID(t, app, "tick", deadline))
	scr.expect(t, 30*time.Second, fmt.Sprintf("wake_tick_%d_safe", deadline))
	next, _ := nextSafeTick(t, app, scr, deadline, start, end)
	scr.expect(t, 30*time.Second, fmt.Sprintf("wake_tick_%d_safe", next))

	before.unchanged(t, app, ledgerPath)
	if got := alarmDeadline(t, app, "tick"); got != deadline {
		t.Fatalf("the durable deadline moved: %d, want %d", got, deadline)
	}
}

func TestSafeRecurringTimerSkipsABoundaryAPassArrivedAfter(t *testing.T) {
	dir := t.TempDir()
	_, srv := newScriptedToolLLM(t, "SAFEWAKE", nil, "VERDICT: tick", -1)
	app, ledgerPath := liveIdentity(t, dir, srv.URL)
	defer stopApp(t, app)
	app.timeFac.Stop()

	deadline := armTimer(t, app, map[string]any{
		"action": "set", "id": "tick", "duration": "5s", "every": "1s", "message": "SAFEWAKE tick",
	})
	app.enterSafe("test: integrity lost at runtime")
	before := snapshotUnderSafe(t, app, ledgerPath)
	scr := watchScreen(t, app)

	waitPast(deadline + 1500)
	start, end := timedPass(t, app)
	seen := scr.expectExactly(t, 15*time.Second, timerDeliveryID(t, app, "tick", deadline))
	seen = append(seen, scr.expectExactly(t, 30*time.Second, fmt.Sprintf("wake_tick_%d_safe", deadline))...)
	next, more := nextSafeTick(t, app, scr, deadline, start, end)
	seen = append(seen, more...)
	seen = append(seen, scr.expectExactly(t, 30*time.Second, fmt.Sprintf("wake_tick_%d_safe", next))...)
	skipped := deadline + safeTickPeriod
	if next == skipped || next < deadline+2*safeTickPeriod {
		t.Fatalf("the next firing is at %d: the late pass came after %d, so the first boundary after it is at least %d", next, skipped, deadline+2*safeTickPeriod)
	}
	for _, id := range seen {
		if id == timerDeliveryID(t, app, "tick", skipped) {
			t.Fatalf("the boundary the late pass arrived after fired: %s", id)
		}
	}

	before.unchanged(t, app, ledgerPath)
	if got := alarmDeadline(t, app, "tick"); got != deadline {
		t.Fatalf("the durable deadline moved: %d, want %d", got, deadline)
	}
}

func TestSafeTimerWakeFailureIsToldOnceAndNotRetried(t *testing.T) {
	dir := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(string(body), "SAFEWAKE") {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"message":"the model is gone"}}`)
			return
		}
		_, _ = io.WriteString(w, textReply("noted"))
	}))
	t.Cleanup(srv.Close)
	app, ledgerPath := liveIdentity(t, dir, srv.URL)
	defer stopApp(t, app)
	app.timeFac.Stop()

	deadline := armTimer(t, app, map[string]any{
		"action": "set", "id": "wakeup", "when": time.Now().Add(-time.Minute).UTC().Format(time.RFC3339), "message": "SAFEWAKE think",
	})
	app.enterSafe("test: integrity lost at runtime")
	before := snapshotUnderSafe(t, app, ledgerPath)
	scr := watchScreen(t, app)
	evaluateNow(t, app)

	scr.expect(t, 15*time.Second, timerDeliveryID(t, app, "wakeup", deadline))
	told := scr.expect(t, 30*time.Second, fmt.Sprintf("wake_wakeup_%d_safe", deadline))
	if !strings.Contains(told.Content, "did not finish") || !strings.Contains(told.Content, "the model is gone") {
		t.Fatalf("the operator is told what happened, in the substrate's voice: %q", told.Content)
	}

	evaluateNow(t, app)
	scr.quiet(t, 2*time.Second)
	before.unchanged(t, app, ledgerPath)
	if got := alarmDeadline(t, app, "wakeup"); got != deadline {
		t.Fatalf("the row must be untouched for recovery: %d", got)
	}
}

func TestSafeTimerWakeEndsOnCancelAndOnShutdown(t *testing.T) {
	for _, how := range []string{"cancel", "stop"} {
		t.Run(how, func(t *testing.T) {
			dir := t.TempDir()
			llm, srv := newScriptedToolLLM(t, "SAFEWAKE", nil, "never", 0)
			app, ledgerPath := liveIdentity(t, dir, srv.URL)
			stopped := false
			defer func() {
				if !stopped {
					stopApp(t, app)
				}
			}()

			app.timeFac.Stop()

			deadline := armTimer(t, app, map[string]any{
				"action": "set", "id": "wakeup", "when": time.Now().Add(-time.Minute).UTC().Format(time.RFC3339), "message": "SAFEWAKE hold on",
			})
			app.enterSafe("test: integrity lost at runtime")
			before := snapshotUnderSafe(t, app, ledgerPath)
			scr := watchScreen(t, app)
			if err := app.timeFac.EvaluateAll(app.bgCtx); err != nil {
				t.Fatal(err)
			}
			scr.expect(t, 15*time.Second, timerDeliveryID(t, app, "wakeup", deadline))
			select {
			case <-llm.blocked:
			case <-time.After(20 * time.Second):
				t.Fatal("the wake never reached the provider")
			}

			if how == "cancel" {
				if !app.CancelTurn() {
					t.Fatal("the wake turn must be cancellable")
				}
				told := scr.expect(t, 15*time.Second, fmt.Sprintf("wake_wakeup_%d_safe", deadline))
				if !strings.Contains(told.Content, "did not finish") {
					t.Fatalf("the cancelled wake is reported: %q", told.Content)
				}
				before.unchanged(t, app, ledgerPath)
				return
			}
			halted := stopAppAside(app)
			stopped = true
			select {
			case <-halted.done:
				halted.check(t)
			case <-time.After(30 * time.Second):
				t.Fatal("Stop did not return with a SAFE wake turn in flight")
			}
		})
	}
}

func TestSafeBeginningDuringAWakeDeliversTheReplyTransiently(t *testing.T) {
	dir := t.TempDir()
	held := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(string(body), "SAFEWAKE") {
			once.Do(func() { close(held) })
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
			_, _ = io.WriteString(w, textReply("I am awake."))
			return
		}
		_, _ = io.WriteString(w, textReply("noted"))
	}))
	t.Cleanup(srv.Close)
	app, ledgerPath := liveIdentity(t, dir, srv.URL)
	defer stopApp(t, app)

	deadline := armTimer(t, app, map[string]any{
		"action": "set", "id": "wakeup", "duration": "300ms", "message": "SAFEWAKE while normal",
	})
	wantFloorID := timerDeliveryID(t, app, "wakeup", deadline)
	select {
	case <-held:
	case <-time.After(20 * time.Second):
		t.Fatal("the NORMAL wake never reached the provider")
	}
	if !alarmPresent(t, app, "wakeup") {

		t.Log("the row was already settled by the durable path")
	}
	app.enterSafe("test: integrity lost while the identity was thinking")
	before := snapshotUnderSafe(t, app, ledgerPath)
	scr := watchScreen(t, app)
	close(release)

	reply := scr.expectPrefix(t, 30*time.Second, "wake_wakeup_")
	if reply.Content != "I am awake." {
		t.Fatalf("the reply reaches the screen when the outbox cannot take it: %q", reply.Content)
	}
	before.unchanged(t, app, ledgerPath)
	msgs, _ := app.engine.UndeliveredMessages()
	floor := false
	for _, m := range msgs {
		if m.ID == wantFloorID {
			floor = true
		}
		if strings.HasPrefix(m.ID, "wake_wakeup_") {
			t.Fatalf("the reply must not have been written under the freeze: %+v", m)
		}
	}
	if !floor {
		t.Fatal("the floor landed durably before SAFE and must still be there")
	}
}

func TestSafeFiredTimerFiresDurablyAfterRestart(t *testing.T) {
	dir := t.TempDir()
	_, srv := newScriptedToolLLM(t, "SAFEWAKE", nil, "VERDICT: awake", -1)
	app, _ := liveIdentity(t, dir, srv.URL)
	t.Cleanup(func() { stopApp(t, app) })
	app.timeFac.Stop()
	deadline := armTimer(t, app, map[string]any{
		"action": "set", "id": "wakeup", "tag": "again", "when": time.Now().Add(-time.Minute).UTC().Format(time.RFC3339), "message": "SAFEWAKE restart me",
	})
	wantDeliveryID := timerDeliveryID(t, app, "wakeup", deadline)
	app.enterSafe("test: integrity lost at runtime")
	scr := watchScreen(t, app)
	evaluateNow(t, app)
	scr.expect(t, 15*time.Second, wantDeliveryID)
	scr.expect(t, 30*time.Second, fmt.Sprintf("wake_wakeup_%d_safe", deadline))
	if got := alarmDeadline(t, app, "wakeup"); got != deadline {
		t.Fatalf("the row must survive the SAFE firing: %d", got)
	}
	stopApp(t, app)

	cfg := safebootConfig(t, dir, "RuntimeSafe",
		filepath.Join(dir, "identity.sec"), filepath.Join(dir, "ledger.jsonl"), filepath.Join(dir, "aii.db"))
	cfg.LLM = withTestProvider(t, dir, "test", srv.URL, "m", "sk-x")
	again := New(cfg)
	if err := startLiveForTest(again); err != nil {
		t.Fatalf("second boot: %v", err)
	}
	defer stopApp(t, again)
	if _, safe := again.SafeMode(); safe {
		t.Fatal("fixture: the second boot was meant to be NORMAL")
	}
	wait := time.Now().Add(15 * time.Second)
	floor, wake := false, false
	for time.Now().Before(wait) {
		msgs, _ := again.engine.UndeliveredMessages()
		for _, m := range msgs {
			if m.ID == wantDeliveryID && strings.Contains(m.Content, "SAFEWAKE restart me") {
				floor = true
			}
			if strings.HasPrefix(m.ID, "wake_wakeup_") && m.Content == "VERDICT: awake" {
				wake = true
			}
		}

		if floor && wake && !alarmPresent(t, again, "wakeup") {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !floor || !wake {
		t.Fatalf("the durable firing after recovery: floor=%v wake=%v", floor, wake)
	}
	if alarmPresent(t, again, "wakeup") {
		t.Fatal("the durable path deletes the accepted one-shot")
	}
}

func TestSafeTimerBacklogIsOneWaiterAndOneTurn(t *testing.T) {
	dir := t.TempDir()
	var mu sync.Mutex
	var wakes []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(string(body), "SAFEBACKLOG") {
			mu.Lock()
			wakes = append(wakes, string(body))
			mu.Unlock()
		}
		_, _ = io.WriteString(w, textReply("VERDICT: all of them"))
	}))
	t.Cleanup(srv.Close)
	app, ledgerPath := liveIdentity(t, dir, srv.URL)
	defer stopApp(t, app)

	app.timeFac.Stop()

	const n = 150

	deadline := armTimer(t, app, map[string]any{
		"action": "set", "id": "bk_000", "when": time.Now().Add(-time.Minute).UTC().Format(time.RFC3339), "message": "SAFEBACKLOG item",
	})
	for i := 1; i < n; i++ {
		if err := app.store.SetAlarm(fmt.Sprintf("bk_%03d", i), "timers", "wall", deadline, nil, `{"message":"SAFEBACKLOG item"}`); err != nil {
			t.Fatal(err)
		}
	}
	logs := logsink.CaptureForTest(t)
	app.enterSafe("test: integrity lost at runtime")
	before := snapshotUnderSafe(t, app, ledgerPath)

	if err := app.acquireTurn(context.Background()); err != nil {
		t.Fatal(err)
	}
	held := true
	defer func() {
		if held {
			app.releaseTurn()
		}
	}()
	q := app.timerOwner.SafeWakes()
	base, peak := runtime.NumGoroutine(), 0
	passDone := make(chan error, 1)
	go func() { passDone <- app.timeFac.EvaluateAll(app.bgCtx) }()
	wait := time.Now().Add(20 * time.Second)
	for q.Len() < n && time.Now().Before(wait) {
		if g := runtime.NumGoroutine(); g > peak {
			peak = g
		}
		time.Sleep(time.Millisecond)
	}
	if got := q.Len(); got != n {
		t.Fatalf("all %d firings wait in the queue: %d", n, got)
	}
	select {
	case err := <-passDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("TIME's backlog pass did not finish")
	}
	if extra := peak - base; extra > 10 {
		t.Fatalf("a backlog of %d spawned %d goroutines: one drainer is the budget", n, extra)
	}
	app.releaseTurn()
	held = false

	app.timerOwner.Stop()
	mu.Lock()
	got := append([]string(nil), wakes...)
	mu.Unlock()
	if len(got) != 1 {
		t.Fatalf("one wake turn answers the backlog, got %d provider calls", len(got))
	}
	var fired, announced int
	var announcedText strings.Builder
	for _, line := range logs.Lines() {
		if strings.Contains(line, "fired transiently under SAFE") {
			fired++
		}
		if strings.Contains(line, "were transient-only") {
			announced++
			announcedText.WriteString(line)
		}
	}
	if fired == 0 || fired > 3 {
		t.Errorf("TIME logs the SAFE firings as a summary per pass, got %d lines", fired)
	}
	if announced == 0 || announced > 10 {
		t.Errorf("with nobody connected the notices are logged in a few lines, got %d", announced)
	}
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("bk_%03d", i)
		if !strings.Contains(got[0], id) {
			t.Errorf("the turn was not told of %s", id)
		}
		if !strings.Contains(announcedText.String(), id) {
			t.Errorf("the log does not record %s's notice", id)
		}
	}
	before.unchanged(t, app, ledgerPath)
}

func TestSafeTimerBatchReachesAConnectedScreen(t *testing.T) {
	dir := t.TempDir()
	_, srv := newScriptedToolLLM(t, "SAFEBATCH", nil, "VERDICT: three", -1)
	app, ledgerPath := liveIdentity(t, dir, srv.URL)
	defer stopApp(t, app)
	app.timeFac.Stop()
	deadline := armTimer(t, app, map[string]any{
		"action": "set", "id": "b_0", "when": time.Now().Add(-time.Minute).UTC().Format(time.RFC3339), "message": "SAFEBATCH one",
	})
	for _, id := range []string{"b_1", "b_2"} {
		if err := app.store.SetAlarm(id, "timers", "wall", deadline, nil, `{"message":"SAFEBATCH more"}`); err != nil {
			t.Fatal(err)
		}
	}
	app.enterSafe("test: integrity lost at runtime")
	before := snapshotUnderSafe(t, app, ledgerPath)
	scr := watchScreen(t, app)
	evaluateNow(t, app)
	scr.expectAll(t, 15*time.Second, map[string]bool{
		timerDeliveryID(t, app, "b_0", deadline): true,
		timerDeliveryID(t, app, "b_1", deadline): true,
		timerDeliveryID(t, app, "b_2", deadline): true,
	})
	if reply := scr.expectPrefix(t, 30*time.Second, "wake_b_"); reply.Content != "VERDICT: three" {
		t.Fatalf("one turn's reply: %q", reply.Content)
	}
	scr.quiet(t, time.Second)
	before.unchanged(t, app, ledgerPath)
}
