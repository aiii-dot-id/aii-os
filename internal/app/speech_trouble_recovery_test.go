package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
)

func flakySpeechEngine(t *testing.T, text string) (*httptest.Server, *atomic.Value, *atomic.Int32) {
	t.Helper()
	var failMsg atomic.Value
	failMsg.Store("")
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		if msg, _ := failMsg.Load().(string); msg != "" {
			http.Error(w, msg, http.StatusServiceUnavailable)
			return
		}
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if _, _, err := r.FormFile("file"); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"text": text})
	}))
	t.Cleanup(srv.Close)
	return srv, &failMsg, &asked
}

type speechTestClock struct {
	mu    sync.Mutex
	cur   time.Time
	queue []time.Time
}

func (c *speechTestClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.queue) > 0 {
		c.cur = c.queue[0]
		c.queue = c.queue[1:]
	}
	return c.cur
}

func (c *speechTestClock) Set(at time.Time) {
	c.mu.Lock()
	c.cur = at
	c.queue = nil
	c.mu.Unlock()
}

func (c *speechTestClock) SetSequence(times ...time.Time) {
	c.mu.Lock()
	c.queue = append([]time.Time(nil), times...)
	c.mu.Unlock()
}

func (c *speechTestClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.cur = c.cur.Add(d)
	c.queue = nil
	c.mu.Unlock()
}

func withSpeechClock(t *testing.T, start time.Time) *speechTestClock {
	t.Helper()
	clk := &speechTestClock{cur: start}
	prev := voiceNow
	voiceNow = clk.Now
	t.Cleanup(func() { voiceNow = prev })
	return clk
}

func TestTransientSpeechErrorRecoversWithoutSettingsSave(t *testing.T) {
	t.Run("recovers_after_transient_503_and_admits_next_utterance", func(t *testing.T) {
		clk := withSpeechClock(t, time.Date(2026, 3, 31, 23, 50, 0, 0, time.UTC))
		srv, failMsg, asked := flakySpeechEngine(t, "back online")
		failMsg.Store("upstream outage one")
		a := speechApp(t, srv.URL)

		if state, reason, _ := a.VoiceStatus(); state != "cloud" || reason != "" {
			t.Fatalf("initial status = %q (%q), want cloud", state, reason)
		}
		if err := a.HearUtterance(context.Background(), make([]byte, 3200), 16000, 1, false); err == nil {
			t.Fatal("expected HTTP 503 transcription failure")
		}
		if asked.Load() != 1 {
			t.Fatalf("provider requests = %d, want 1", asked.Load())
		}
		if state, reason, _ := a.VoiceStatus(); state != "unreachable" || !strings.Contains(reason, "upstream outage one") {
			t.Fatalf("immediately after transient error status = %q (%q), want unreachable with first diagnostic", state, reason)
		}

		failMsg.Store("")
		clk.Advance(29 * time.Second)
		if state, reason, _ := a.VoiceStatus(); state != "unreachable" || !strings.Contains(reason, "upstream outage one") {
			t.Fatalf("at 29s before 30s boundary status = %q (%q), want unreachable", state, reason)
		}
		if asked.Load() != 1 {
			t.Fatalf("speculative provider request sent before 30s boundary: %d", asked.Load())
		}

		clk.Advance(1 * time.Second)
		if state, reason, source := a.VoiceStatus(); state != "cloud" || reason != "" || source != "local-speech · whisper-1" {
			t.Fatalf("after transient error recovery window status = %q (%q, %q), want cloud with no Settings save", state, reason, source)
		}
		if asked.Load() != 1 {
			t.Fatalf("speculative provider request sent on recovery: %d", asked.Load())
		}
		if err := a.HearUtterance(context.Background(), make([]byte, 3200), 16000, 1, false); err != nil {
			t.Fatalf("next utterance after provider recovery failed: %v", err)
		}
		if asked.Load() != 2 {
			t.Fatalf("provider requests after recovery = %d, want 2", asked.Load())
		}
		turns, err := a.store.RecentTurns(10)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, turn := range turns {
			if turn.Role == roleOperator && strings.Contains(turn.Content, "back online") {
				found = true
			}
		}
		if !found {
			t.Fatalf("recovered spoken utterance was not recorded: %+v", turns)
		}
		if state, reason, _ := a.VoiceStatus(); state != "cloud" || reason != "" {
			t.Fatalf("status after successful recovery utterance = %q (%q), want cloud", state, reason)
		}
	})

	t.Run("still_failing_service_re_latches_on_retry", func(t *testing.T) {
		clk := withSpeechClock(t, time.Date(2026, 3, 31, 23, 50, 0, 0, time.UTC))
		srv, failMsg, asked := flakySpeechEngine(t, "never")
		failMsg.Store("first outage alpha")
		a := speechApp(t, srv.URL)

		if err := a.HearUtterance(context.Background(), make([]byte, 3200), 16000, 1, false); err == nil {
			t.Fatal("expected first 503 failure")
		}
		if state, reason, _ := a.VoiceStatus(); state != "unreachable" || !strings.Contains(reason, "first outage alpha") {
			t.Fatalf("status after first 503 = %q (%q), want unreachable naming first outage alpha", state, reason)
		}

		failMsg.Store("second outage beta")
		clk.Advance(30 * time.Second)
		if state, reason, _ := a.VoiceStatus(); state != "cloud" || reason != "" {
			t.Fatalf("after transient cooldown status = %q (%q), want cloud so operator can retry without saving Settings", state, reason)
		}
		if err := a.HearUtterance(context.Background(), make([]byte, 3200), 16000, 1, false); err == nil {
			t.Fatal("expected second 503 failure from still-down service")
		}
		if asked.Load() != 2 {
			t.Fatalf("provider requests = %d, want 2", asked.Load())
		}
		if state, reason, _ := a.VoiceStatus(); state != "unreachable" || !strings.Contains(reason, "second outage beta") || strings.Contains(reason, "first outage alpha") {
			t.Fatalf("status after failed retry = %q (%q), want unreachable with fresh second outage beta diagnostic", state, reason)
		}
	})

	t.Run("broken_configuration_stays_unreachable", func(t *testing.T) {
		clk := withSpeechClock(t, time.Date(2026, 3, 31, 23, 50, 0, 0, time.UTC))
		srv := fakeEngine(t, "hello")
		defer srv.Close()
		a := speechApp(t, srv.URL)
		a.cfg.Speech.STT.Provider = "not-in-providers"

		clk.Advance(24 * time.Hour)
		if state, reason, _ := a.VoiceStatus(); state != "unreachable" || !strings.Contains(reason, "not-in-providers") {
			t.Fatalf("broken configuration status = %q (%q), want unreachable naming missing provider", state, reason)
		}
	})
}

func TestSpendCeilingRefusalHoldsWithinPeriodAndRecoversNextPeriod(t *testing.T) {
	oneMinutePCM := make([]byte, 2*16000*60)
	sixtyOneSecPCM := make([]byte, 2*16000*61)
	oneSecondPCM := make([]byte, 2*16000)
	tenthSecondPCM := make([]byte, 3200)

	t.Run("oversized_recording_refuses_immediately_then_admits_shorter_recording_same_month", func(t *testing.T) {
		clk := withSpeechClock(t, time.Date(2026, 3, 31, 23, 0, 0, 0, time.UTC))
		srv, _, asked := flakySpeechEngine(t, "short retry fits")
		a := speechApp(t, srv.URL)
		a.cfg.Timezone = "UTC"
		a.cfg.Speech.STT.MonthlyMinutes = 1

		if err := a.HearUtterance(context.Background(), tenthSecondPCM, 16000, 1, false); err != nil {
			t.Fatalf("first short utterance failed: %v", err)
		}
		if err := a.HearUtterance(context.Background(), tenthSecondPCM, 16000, 1, false); err != nil {
			t.Fatalf("second short utterance failed: %v", err)
		}
		if asked.Load() != 2 {
			t.Fatalf("provider requests = %d, want 2", asked.Load())
		}

		err := a.HearUtterance(context.Background(), sixtyOneSecPCM, 16000, 1, false)
		if err == nil || !strings.Contains(err.Error(), "ceiling for the microphone") {
			t.Fatalf("expected ceiling refusal for 61s recording, got: %v", err)
		}
		if asked.Load() != 2 {
			t.Fatalf("oversized recording reached provider: requests=%d", asked.Load())
		}
		if state, reason, _ := a.VoiceStatus(); state != "unreachable" || !strings.Contains(reason, "ceiling") {
			t.Fatalf("immediately after oversized refusal status = %q (%q), want unreachable with ceiling reason", state, reason)
		}

		clk.Advance(29 * time.Second)
		if state, reason, _ := a.VoiceStatus(); state != "unreachable" || !strings.Contains(reason, "ceiling") {
			t.Fatalf("at 29s after oversized refusal status = %q (%q), want unreachable", state, reason)
		}
		clk.Advance(1 * time.Second)
		if state, reason, _ := a.VoiceStatus(); state != "cloud" || reason != "" {
			t.Fatalf("status after oversized refusal with remaining monthly budget = %q (%q), want cloud in same month", state, reason)
		}
		if err := a.HearUtterance(context.Background(), oneSecondPCM, 16000, 1, false); err != nil {
			t.Fatalf("shorter recording that fits cap failed in same month: %v", err)
		}
		if asked.Load() != 3 {
			t.Fatalf("provider requests after shorter same-month retry = %d, want 3", asked.Load())
		}
	})

	t.Run("holds_while_cap_applies_and_recovers_on_next_month_utc", func(t *testing.T) {
		clk := withSpeechClock(t, time.Date(2026, 3, 31, 23, 0, 0, 0, time.UTC))
		srv, _, asked := flakySpeechEngine(t, "next month")
		a := speechApp(t, srv.URL)
		a.cfg.Timezone = "UTC"
		a.cfg.Speech.STT.MonthlyMinutes = 1

		if err := a.HearUtterance(context.Background(), oneMinutePCM, 16000, 1, false); err != nil {
			t.Fatalf("first utterance inside 1-minute cap failed: %v", err)
		}
		if asked.Load() != 1 {
			t.Fatalf("provider requests after spending cap = %d, want 1", asked.Load())
		}

		err := a.HearUtterance(context.Background(), oneSecondPCM, 16000, 1, false)
		if err == nil || !strings.Contains(err.Error(), "ceiling for the microphone") {
			t.Fatalf("expected ceiling refusal in March, got: %v", err)
		}
		if asked.Load() != 1 {
			t.Fatalf("refused utterance reached provider: requests=%d", asked.Load())
		}
		if state, reason, _ := a.VoiceStatus(); state != "unreachable" || !strings.Contains(reason, "ceiling") {
			t.Fatalf("status after ceiling refusal = %q (%q), want unreachable with ceiling reason", state, reason)
		}

		clk.Advance(55 * time.Minute)
		if state, reason, _ := a.VoiceStatus(); state != "unreachable" || !strings.Contains(reason, "ceiling") {
			t.Fatalf("status while March cap still applies = %q (%q), want unreachable with ceiling reason", state, reason)
		}
		err = a.HearUtterance(context.Background(), oneSecondPCM, 16000, 1, false)
		if err == nil || !strings.Contains(err.Error(), "ceiling for the microphone") {
			t.Fatalf("expected March cap to keep refusing before rollover, got: %v", err)
		}
		if asked.Load() != 1 {
			t.Fatalf("refused utterance before rollover reached provider: requests=%d", asked.Load())
		}

		clk.Set(time.Date(2026, 4, 1, 0, 0, 1, 0, time.UTC))
		if state, reason, source := a.VoiceStatus(); state != "cloud" || reason != "" || source != "local-speech · whisper-1" {
			t.Fatalf("status at next spend period = %q (%q, %q), want cloud with no Settings save", state, reason, source)
		}
		if err := a.HearUtterance(context.Background(), oneSecondPCM, 16000, 1, false); err != nil {
			t.Fatalf("utterance in next spend period failed: %v", err)
		}
		if asked.Load() != 2 {
			t.Fatalf("provider requests after next-period utterance = %d, want 2", asked.Load())
		}
		if state, reason, _ := a.VoiceStatus(); state != "cloud" || reason != "" {
			t.Fatalf("status after next-period utterance = %q (%q), want cloud", state, reason)
		}
	})

	t.Run("respects_operators_timezone_boundary", func(t *testing.T) {

		clk := withSpeechClock(t, time.Date(2026, 3, 31, 23, 0, 0, 0, time.UTC))
		srv, _, asked := flakySpeechEngine(t, "april in new york")
		a := speechApp(t, srv.URL)
		a.cfg.Timezone = "America/New_York"
		a.cfg.Speech.STT.MonthlyMinutes = 1

		if err := a.HearUtterance(context.Background(), oneMinutePCM, 16000, 1, false); err != nil {
			t.Fatalf("first utterance inside cap failed: %v", err)
		}
		if err := a.HearUtterance(context.Background(), oneSecondPCM, 16000, 1, false); err == nil || !strings.Contains(err.Error(), "ceiling for the microphone") {
			t.Fatalf("expected March ceiling refusal, got: %v", err)
		}
		if asked.Load() != 1 {
			t.Fatalf("provider requests after cap hit = %d, want 1", asked.Load())
		}

		clk.Set(time.Date(2026, 4, 1, 1, 0, 0, 0, time.UTC))
		if state, reason, _ := a.VoiceStatus(); state != "unreachable" || !strings.Contains(reason, "ceiling") {
			t.Fatalf("status before operator midnight = %q (%q), want unreachable while operator month is still March", state, reason)
		}
		if err := a.HearUtterance(context.Background(), oneSecondPCM, 16000, 1, false); err == nil || !strings.Contains(err.Error(), "ceiling for the microphone") {
			t.Fatalf("expected refusal before operator midnight, got: %v", err)
		}
		if asked.Load() != 1 {
			t.Fatalf("refused utterance before operator midnight reached provider: requests=%d", asked.Load())
		}

		clk.Set(time.Date(2026, 4, 1, 4, 0, 1, 0, time.UTC))
		if state, reason, _ := a.VoiceStatus(); state != "cloud" || reason != "" {
			t.Fatalf("status after operator midnight = %q (%q), want cloud with no Settings save", state, reason)
		}
		if err := a.HearUtterance(context.Background(), oneSecondPCM, 16000, 1, false); err != nil {
			t.Fatalf("utterance after operator midnight failed: %v", err)
		}
		if asked.Load() != 2 {
			t.Fatalf("provider requests after operator midnight utterance = %d, want 2", asked.Load())
		}
	})

	t.Run("unreadable_meter_recovers_after_store_returns_without_settings_save", func(t *testing.T) {
		clk := withSpeechClock(t, time.Date(2026, 3, 31, 23, 0, 0, 0, time.UTC))
		srv, _, asked := flakySpeechEngine(t, "meter is back")
		a := speechApp(t, srv.URL)
		a.cfg.Timezone = "UTC"
		a.cfg.Speech.STT.MonthlyMinutes = 1

		if _, err := a.store.DB().Exec(`ALTER TABLE speech_usage RENAME TO speech_usage_gone`); err != nil {
			t.Fatal(err)
		}
		err := a.HearUtterance(context.Background(), oneSecondPCM, 16000, 1, false)
		if err == nil || !strings.Contains(err.Error(), "cannot be read") {
			t.Fatalf("expected unreadable meter refusal, got: %v", err)
		}
		if asked.Load() != 0 {
			t.Fatalf("unreadable meter still called provider: requests=%d", asked.Load())
		}
		if state, reason, _ := a.VoiceStatus(); state != "unreachable" || !strings.Contains(reason, "cannot be read") {
			t.Fatalf("status after unreadable meter = %q (%q), want unreachable with unreadable reason", state, reason)
		}

		if _, err := a.store.DB().Exec(`ALTER TABLE speech_usage_gone RENAME TO speech_usage`); err != nil {
			t.Fatal(err)
		}
		clk.Advance(29 * time.Second)
		if state, reason, _ := a.VoiceStatus(); state != "unreachable" || !strings.Contains(reason, "cannot be read") {
			t.Fatalf("at 29s after unreadable meter status = %q (%q), want unreachable", state, reason)
		}
		clk.Advance(1 * time.Second)
		if state, reason, _ := a.VoiceStatus(); state != "cloud" || reason != "" {
			t.Fatalf("status after meter recovery = %q (%q), want cloud without waiting for next month or Settings save", state, reason)
		}
		if err := a.HearUtterance(context.Background(), oneSecondPCM, 16000, 1, false); err != nil {
			t.Fatalf("utterance after meter recovery failed: %v", err)
		}
		if asked.Load() != 1 {
			t.Fatalf("provider requests after meter recovery = %d, want 1", asked.Load())
		}
	})
}

type armedSpeechTroubleTimers struct {
	mu      sync.Mutex
	delays  []time.Duration
	acts    []func()
	handles []*time.Timer
}

func (c *armedSpeechTroubleTimers) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.acts)
}

func (c *armedSpeechTroubleTimers) snapshot() (delays []time.Duration, acts []func(), handles []*time.Timer) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append(delays, c.delays...),
		append(acts, c.acts...),
		append(handles, c.handles...)
}

func catchSpeechTroubleTimers(t *testing.T) *armedSpeechTroubleTimers {
	t.Helper()
	caught := &armedSpeechTroubleTimers{}
	prev := speechTroubleAfter
	speechTroubleAfter = func(d time.Duration, f func()) *time.Timer {
		tmr := time.NewTimer(time.Hour)
		caught.mu.Lock()
		caught.delays = append(caught.delays, d)
		caught.acts = append(caught.acts, f)
		caught.handles = append(caught.handles, tmr)
		caught.mu.Unlock()
		return tmr
	}
	t.Cleanup(func() {
		speechTroubleAfter = prev
		caught.mu.Lock()
		for _, tmr := range caught.handles {
			tmr.Stop()
		}
		caught.mu.Unlock()
	})
	return caught
}

func openSpeechStatusScreen(t *testing.T, a *App) *websocket.Conn {
	t.Helper()
	h := &dashboard.WSHandler{
		GetStats:        func() (*dashboard.StatsResponse, error) { return &dashboard.StatsResponse{Born: true}, nil },
		VoiceConfigured: a.VoiceConfigured,
		VoiceStatus:     a.VoiceStatus,
		HearUtterance:   a.HearUtterance,
	}
	s := dashboard.New("127.0.0.1", 0, h)
	if _, err := s.Start(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	a.dashboard = s
	return dialWSS(t, s.Origin())
}

func readVoiceStatus(t *testing.T, conn *websocket.Conn, wantState string) *dashboard.StatsResponse {
	t.Helper()
	msg := readUntil(t, conn, func(m *dashboard.ServerMessage) bool {
		return m.Type == "status" && m.Stats != nil && m.Stats.VoiceState == wantState
	})
	return msg.Stats
}

func TestSpeechTroubleExpiryPushesToConnectedScreenWithoutReloadOrProbe(t *testing.T) {
	t.Run("transient_error_expiry_pushes_cloud_to_idle_screen", func(t *testing.T) {
		clk := withSpeechClock(t, time.Date(2026, 3, 31, 23, 50, 0, 0, time.UTC))
		timers := catchSpeechTroubleTimers(t)
		srv, failMsg, asked := flakySpeechEngine(t, "screen restored")
		failMsg.Store("upstream outage screen")
		a := speechApp(t, srv.URL)
		conn := openSpeechStatusScreen(t, a)

		initStats := readVoiceStatus(t, conn, "cloud")
		if initStats.VoiceReason != "" || initStats.VoiceSource != "local-speech · whisper-1" {
			t.Fatalf("initial WS voice status = (%q, %q, %q), want cloud with source",
				initStats.VoiceState, initStats.VoiceReason, initStats.VoiceSource)
		}

		if err := a.HearUtterance(context.Background(), make([]byte, 3200), 16000, 1, false); err == nil {
			t.Fatal("expected HTTP 503 transcription failure")
		}
		if asked.Load() != 1 {
			t.Fatalf("provider requests = %d, want 1", asked.Load())
		}
		unreach := readVoiceStatus(t, conn, "unreachable")
		if !strings.Contains(unreach.VoiceReason, "upstream outage screen") {
			t.Fatalf("pushed unreachable reason = %q, want upstream outage screen", unreach.VoiceReason)
		}
		delays, acts, _ := timers.snapshot()
		if len(delays) != 1 || delays[0] != speechTroubleCooldown {
			t.Fatalf("armed delays = %v, want [%v]", delays, speechTroubleCooldown)
		}

		failMsg.Store("")
		clk.Advance(29 * time.Second)
		acts[0]()
		if state, _, _ := a.VoiceStatus(); state != "unreachable" {
			t.Fatalf("early timer fire at 29s left state = %q, want unreachable", state)
		}
		delays, acts, _ = timers.snapshot()
		if len(delays) != 2 || delays[1] != time.Second {
			t.Fatalf("early timer fire re-arm delays = %v, want [30s, 1s]", delays)
		}
		if asked.Load() != 1 {
			t.Fatalf("speculative provider request sent before 30s: %d", asked.Load())
		}

		clk.Advance(time.Second)
		acts[1]()
		restored := readVoiceStatus(t, conn, "cloud")
		if restored.VoiceReason != "" || restored.VoiceSource != "local-speech · whisper-1" {
			t.Fatalf("pushed restored status = (%q, %q, %q), want cloud with empty reason",
				restored.VoiceState, restored.VoiceReason, restored.VoiceSource)
		}
		if asked.Load() != 1 {
			t.Fatalf("speculative provider request sent on screen restore: %d", asked.Load())
		}

		if err := a.HearUtterance(context.Background(), make([]byte, 3200), 16000, 1, false); err != nil {
			t.Fatalf("next utterance after screen restore failed: %v", err)
		}
		if asked.Load() != 2 {
			t.Fatalf("provider requests after restored utterance = %d, want 2", asked.Load())
		}
	})

	t.Run("exhausted_ceiling_rollover_pushes_cloud_to_idle_screen", func(t *testing.T) {
		clk := withSpeechClock(t, time.Date(2026, 3, 31, 23, 0, 0, 0, time.UTC))
		timers := catchSpeechTroubleTimers(t)
		srv, _, asked := flakySpeechEngine(t, "rollover pushed")
		a := speechApp(t, srv.URL)
		a.cfg.Timezone = "America/New_York"
		a.cfg.Speech.STT.MonthlyMinutes = 1
		conn := openSpeechStatusScreen(t, a)
		readVoiceStatus(t, conn, "cloud")

		oneMinutePCM := make([]byte, 2*16000*60)
		oneSecondPCM := make([]byte, 2*16000)
		if err := a.HearUtterance(context.Background(), oneMinutePCM, 16000, 1, false); err != nil {
			t.Fatalf("spending monthly cap failed: %v", err)
		}
		err := a.HearUtterance(context.Background(), oneSecondPCM, 16000, 1, false)
		if !errors.Is(err, errSpeechCeiling) {
			t.Fatalf("expected errSpeechCeiling on exhausted cap, got: %v", err)
		}
		if asked.Load() != 1 {
			t.Fatalf("refused utterance reached provider: requests=%d", asked.Load())
		}
		unreach := readVoiceStatus(t, conn, "unreachable")
		if !strings.Contains(unreach.VoiceReason, "ceiling") {
			t.Fatalf("pushed ceiling reason = %q, want ceiling", unreach.VoiceReason)
		}
		delays, acts, _ := timers.snapshot()
		if len(delays) != 1 || delays[0] != 5*time.Hour {
			t.Fatalf("exhausted ceiling timer delays = %v, want [5h] (to EDT midnight)", delays)
		}

		clk.Set(time.Date(2026, 4, 1, 1, 0, 0, 0, time.UTC))
		acts[0]()
		if state, _, _ := a.VoiceStatus(); state != "unreachable" {
			t.Fatalf("status before operator midnight = %q, want unreachable", state)
		}
		delays, acts, _ = timers.snapshot()
		if len(delays) != 2 || delays[1] != 3*time.Hour {
			t.Fatalf("re-armed delays before operator midnight = %v, want [5h, 3h]", delays)
		}

		clk.Set(time.Date(2026, 4, 1, 4, 0, 0, 0, time.UTC))
		acts[1]()
		restored := readVoiceStatus(t, conn, "cloud")
		if restored.VoiceReason != "" || restored.VoiceSource != "local-speech · whisper-1" {
			t.Fatalf("pushed rollover status = (%q, %q, %q), want cloud",
				restored.VoiceState, restored.VoiceReason, restored.VoiceSource)
		}
		if asked.Load() != 1 {
			t.Fatalf("speculative provider request sent on rollover: %d", asked.Load())
		}
		if err := a.HearUtterance(context.Background(), oneSecondPCM, 16000, 1, false); err != nil {
			t.Fatalf("utterance after rollover push failed: %v", err)
		}
		if asked.Load() != 2 {
			t.Fatalf("provider requests after rollover utterance = %d, want 2", asked.Load())
		}
	})
}

func TestStaleSpeechTroubleTimerNeverClearsNewerRefusal(t *testing.T) {
	clk := withSpeechClock(t, time.Date(2026, 3, 31, 23, 50, 0, 0, time.UTC))
	timers := catchSpeechTroubleTimers(t)
	var pushes atomic.Int32
	prevPush := pushVoiceStatus
	pushVoiceStatus = func(*App) { pushes.Add(1) }
	t.Cleanup(func() { pushVoiceStatus = prevPush })

	srv, failMsg, _ := flakySpeechEngine(t, "never")
	failMsg.Store("first outage alpha")
	a := speechApp(t, srv.URL)

	if err := a.HearUtterance(context.Background(), make([]byte, 3200), 16000, 1, false); err == nil {
		t.Fatal("expected first 503 failure")
	}
	if pushes.Load() != 1 {
		t.Fatalf("pushes after first failure = %d, want 1", pushes.Load())
	}
	_, acts1, handles1 := timers.snapshot()
	if len(acts1) != 1 {
		t.Fatalf("armed timers after first failure = %d, want 1", len(acts1))
	}

	clk.Advance(10 * time.Second)
	failMsg.Store("second outage beta")
	if err := a.HearUtterance(context.Background(), make([]byte, 3200), 16000, 1, false); err == nil {
		t.Fatal("expected second 503 failure")
	}
	if pushes.Load() != 2 {
		t.Fatalf("pushes after second failure = %d, want 2", pushes.Load())
	}
	if handles1[0].Stop() {
		t.Fatal("second refusal did not stop the first refusal's timer")
	}
	_, acts2, _ := timers.snapshot()
	if len(acts2) != 2 {
		t.Fatalf("armed timers after second failure = %d, want 2", len(acts2))
	}

	clk.Advance(20 * time.Second)
	acts1[0]()
	if pushes.Load() != 2 {
		t.Fatalf("stale callback pushed status: pushes = %d, want 2", pushes.Load())
	}
	if timers.count() != 2 {
		t.Fatalf("stale callback re-armed a timer: count = %d, want 2", timers.count())
	}
	if state, reason, _ := a.VoiceStatus(); state != "unreachable" || !strings.Contains(reason, "second outage beta") || strings.Contains(reason, "first outage alpha") {
		t.Fatalf("stale callback cleared or altered newer refusal: %q (%q)", state, reason)
	}

	clk.Advance(10 * time.Second)
	acts1[0]()
	if pushes.Load() != 2 {
		t.Fatalf("stale callback pushed at second deadline: pushes = %d, want 2", pushes.Load())
	}
	acts2[1]()
	if pushes.Load() != 3 {
		t.Fatalf("current callback did not push status at second deadline: pushes = %d, want 3", pushes.Load())
	}
	if state, reason, _ := a.VoiceStatus(); state != "cloud" || reason != "" {
		t.Fatalf("status after current timer fired = %q (%q), want cloud", state, reason)
	}
}

func TestSpeechTroubleTimerRetiresOnShutdown(t *testing.T) {
	clk := withSpeechClock(t, time.Date(2026, 3, 31, 23, 50, 0, 0, time.UTC))
	timers := catchSpeechTroubleTimers(t)
	var pushes atomic.Int32
	prevPush := pushVoiceStatus
	pushVoiceStatus = func(*App) { pushes.Add(1) }
	t.Cleanup(func() { pushVoiceStatus = prevPush })

	srv, failMsg, _ := flakySpeechEngine(t, "never")
	failMsg.Store("shutdown outage")
	a := speechApp(t, srv.URL)

	if err := a.HearUtterance(context.Background(), make([]byte, 3200), 16000, 1, false); err == nil {
		t.Fatal("expected 503 failure")
	}
	if pushes.Load() != 1 {
		t.Fatalf("pushes after failure = %d, want 1", pushes.Load())
	}
	_, acts, handles := timers.snapshot()
	if len(handles) != 1 {
		t.Fatalf("armed timers = %d, want 1", len(handles))
	}

	stopApp(t, a)
	if handles[0].Stop() {
		t.Fatal("shutdown did not stop the armed speech trouble timer")
	}

	clk.Advance(speechTroubleCooldown)
	acts[0]()
	a.noteSpeechTrouble(a.cfg.Speech.STT, errors.New("late refusal"))
	if pushes.Load() != 1 {
		t.Fatalf("callback fired after shutdown pushed status: pushes = %d, want 1", pushes.Load())
	}
	if timers.count() != 1 {
		t.Fatalf("post-shutdown callback or refusal armed a timer: count = %d, want 1", timers.count())
	}
}

func TestSpeechReserveRefusalsWrapTypedCauses(t *testing.T) {
	withSpeechClock(t, time.Date(2026, 3, 31, 23, 0, 0, 0, time.UTC))
	srv, _, _ := flakySpeechEngine(t, "unused")
	a := speechApp(t, srv.URL)
	a.cfg.Timezone = "UTC"
	a.cfg.Speech.STT.MonthlyMinutes = 1

	err := a.reserveHearing(61 * time.Second)
	if !errors.Is(err, errSpeechCeiling) {
		t.Fatalf("oversized ceiling refusal = %v, want errors.Is(errSpeechCeiling)", err)
	}
	var re *speechReserveError
	if !errors.As(err, &re) || re.exhausted {
		t.Fatalf("oversized ceiling refusal = %#v, want speechReserveError with exhausted=false", err)
	}

	if err := a.reserveHearing(60 * time.Second); err != nil {
		t.Fatalf("reserving full minute failed: %v", err)
	}
	err = a.reserveHearing(time.Second)
	if !errors.Is(err, errSpeechCeiling) {
		t.Fatalf("in-flight ceiling refusal = %v, want errors.Is(errSpeechCeiling)", err)
	}
	if !errors.As(err, &re) || re.exhausted {
		t.Fatalf("in-flight reservation refusal = %#v, want speechReserveError with exhausted=false", err)
	}
	a.settleHearing(60 * time.Second)
	if err := a.reserveHearing(time.Second); err != nil {
		t.Fatalf("reservation after settling in-flight hold failed: %v", err)
	}
	a.settleHearing(time.Second)

	a.meterSpeech("local-speech", "stt", 0, 60*time.Second)
	err = a.reserveHearing(time.Second)
	if !errors.Is(err, errSpeechCeiling) {
		t.Fatalf("exhausted ceiling refusal = %v, want errors.Is(errSpeechCeiling)", err)
	}
	if !errors.As(err, &re) || !re.exhausted {
		t.Fatalf("exhausted ceiling refusal = %#v, want speechReserveError with exhausted=true", err)
	}

	if _, execErr := a.store.DB().Exec(`ALTER TABLE speech_usage RENAME TO speech_usage_gone`); execErr != nil {
		t.Fatal(execErr)
	}
	err = a.reserveHearing(time.Second)
	if !errors.Is(err, errSpeechMeter) {
		t.Fatalf("unreadable meter refusal = %v, want errors.Is(errSpeechMeter)", err)
	}
	if !errors.As(err, &re) || re.exhausted {
		t.Fatalf("unreadable meter refusal = %#v, want speechReserveError with exhausted=false", err)
	}
}

func TestMonthEndCeilingRefusalDoesNotLatchNextMonth(t *testing.T) {

	clk := withSpeechClock(t, time.Date(2026, 12, 1, 4, 0, 0, 0, time.UTC))
	timers := catchSpeechTroubleTimers(t)
	srv, _, asked := flakySpeechEngine(t, "fresh december")
	a := speechApp(t, srv.URL)
	a.cfg.Timezone = "America/New_York"
	a.cfg.Speech.STT.MonthlyMinutes = 1

	oneMinutePCM := make([]byte, 2*16000*60)
	oneSecondPCM := make([]byte, 2*16000)
	if err := a.HearUtterance(context.Background(), oneMinutePCM, 16000, 1, false); err != nil {
		t.Fatalf("spending November cap failed: %v", err)
	}
	if asked.Load() != 1 {
		t.Fatalf("provider requests after November spend = %d, want 1", asked.Load())
	}

	clk.SetSequence(
		time.Date(2026, 12, 1, 4, 59, 59, 0, time.UTC),
		time.Date(2026, 12, 1, 5, 0, 0, 0, time.UTC),
	)
	err := a.HearUtterance(context.Background(), oneSecondPCM, 16000, 1, false)
	if !errors.Is(err, errSpeechCeiling) {
		t.Fatalf("expected November ceiling refusal at 23:59:59 EST, got: %v", err)
	}
	if asked.Load() != 1 {
		t.Fatalf("refused utterance reached provider: requests=%d", asked.Load())
	}
	if state, reason, _ := a.VoiceStatus(); state != "cloud" || reason != "" {
		t.Fatalf("after midnight rollover status = %q (%q), want cloud rather than latching December", state, reason)
	}
	if timers.count() != 0 {
		t.Fatalf("month-end refusal crossing midnight armed %d timer(s), want 0", timers.count())
	}
	if err := a.HearUtterance(context.Background(), oneSecondPCM, 16000, 1, false); err != nil {
		t.Fatalf("first December utterance failed: %v", err)
	}
	if asked.Load() != 2 {
		t.Fatalf("provider requests after December utterance = %d, want 2", asked.Load())
	}
}

func twoProviderSpeechApp(t *testing.T, urlA, urlB string) *App {
	t.Helper()
	a := newVoiceApp(t)
	dir := filepath.Dir(a.cfg.SourcePath)
	blob, err := json.Marshal(map[string]any{
		"providers": []map[string]any{
			{"name": "speech-a", "url": urlA, "default_model": "whisper-a"},
			{"name": "speech-b", "url": urlB, "default_model": "whisper-b"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "providers.json"), blob, 0o600); err != nil {
		t.Fatal(err)
	}
	a.cfg.Speech.STT = STTConfig{Provider: "speech-a", Model: "whisper-a"}
	return a
}

func heldSpeechEngine(t *testing.T, status int, body string) (*httptest.Server, <-chan struct{}, func()) {
	t.Helper()
	arrived := make(chan struct{}, 1)
	release := make(chan struct{})
	var once sync.Once
	let := func() { once.Do(func() { close(release) }) }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case arrived <- struct{}{}:
		default:
		}
		<-release
		if status != http.StatusOK {
			http.Error(w, body, status)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"text": body})
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(let)
	return srv, arrived, let
}

func countVoiceStatusPushes(t *testing.T) *atomic.Int32 {
	t.Helper()
	var pushes atomic.Int32
	prev := pushVoiceStatus
	pushVoiceStatus = func(a *App) {
		pushes.Add(1)
		prev(a)
	}
	t.Cleanup(func() { pushVoiceStatus = prev })
	return &pushes
}

func TestLateCompletionUnderOldSettingsKeepsNewerRefusalAndTimer(t *testing.T) {
	for _, tc := range []struct {
		name    string
		statusA int
		bodyA   string
		wantErr bool
	}{
		{name: "late_success_from_old_settings_preserves_new_refusal_and_timer", statusA: http.StatusOK, bodyA: "old A done", wantErr: false},
		{name: "late_failure_from_old_settings_preserves_new_refusal_and_timer", statusA: http.StatusServiceUnavailable, bodyA: "stale outage A", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clk := withSpeechClock(t, time.Date(2026, 3, 31, 23, 50, 0, 0, time.UTC))
			timers := catchSpeechTroubleTimers(t)
			pushes := countVoiceStatusPushes(t)
			srvA, aArrived, releaseA := heldSpeechEngine(t, tc.statusA, tc.bodyA)
			srvB, failMsgB, _ := flakySpeechEngine(t, "B recovered")
			failMsgB.Store("outage on B")

			a := twoProviderSpeechApp(t, srvA.URL, srvB.URL)
			conn := openSpeechStatusScreen(t, a)
			readVoiceStatus(t, conn, "cloud")

			var errA error
			doneA := make(chan struct{})
			go func() {
				defer close(doneA)
				errA = a.HearUtterance(context.Background(), make([]byte, 3200), 16000, 1, false)
			}()
			defer func() {
				releaseA()
				<-doneA
			}()
			select {
			case <-aArrived:
			case <-time.After(5 * time.Second):
				t.Fatal("provider A request never arrived")
			}

			a.cfgMu.Lock()
			a.cfg.Speech.STT = STTConfig{Provider: "speech-b", Model: "whisper-b"}
			a.cfgMu.Unlock()
			if err := a.HearUtterance(context.Background(), make([]byte, 3200), 16000, 1, false); err == nil {
				t.Fatal("expected HTTP 503 failure under B")
			}
			unreach := readVoiceStatus(t, conn, "unreachable")
			if !strings.Contains(unreach.VoiceReason, "outage on B") {
				t.Fatalf("pushed B reason = %q, want outage on B", unreach.VoiceReason)
			}
			delays, acts, handles := timers.snapshot()
			if len(delays) != 1 || delays[0] != speechTroubleCooldown {
				t.Fatalf("armed timers under B = %v, want [%v]", delays, speechTroubleCooldown)
			}
			beforePushes := pushes.Load()
			a.speechTrouble.mu.Lock()
			genB := a.speechTrouble.gen
			a.speechTrouble.mu.Unlock()

			releaseA()
			<-doneA
			if tc.wantErr && errA == nil {
				t.Fatal("expected A failure")
			}
			if !tc.wantErr && errA != nil {
				t.Fatalf("held A success failed: %v", errA)
			}
			if pushes.Load() != beforePushes {
				t.Fatalf("late A completion pushed status: got %d, want %d", pushes.Load(), beforePushes)
			}
			if state, reason, source := a.VoiceStatus(); state != "unreachable" || !strings.Contains(reason, "outage on B") || source != "speech-b · whisper-b" {
				t.Fatalf("after A completed, B status = (%q, %q, %q), want unreachable naming outage on B", state, reason, source)
			}
			a.speechTrouble.mu.Lock()
			sameGen := a.speechTrouble.gen == genB
			keptTimer := a.speechTrouble.timer == handles[0]
			a.speechTrouble.mu.Unlock()
			if !sameGen || !keptTimer {
				t.Fatalf("late A completion altered B latch: sameGen=%v keptTimer=%v", sameGen, keptTimer)
			}
			if !handles[0].Stop() {
				t.Fatal("late A completion stopped B's active recovery timer")
			}
			handles[0].Reset(time.Hour)

			failMsgB.Store("")
			clk.Advance(speechTroubleCooldown)
			acts[0]()
			if pushes.Load() != beforePushes+1 {
				t.Fatalf("B recovery callback push count = %d, want %d", pushes.Load(), beforePushes+1)
			}
			if handles[0].Stop() {
				t.Fatal("B recovery callback did not stop its timer on expiry")
			}
			restored := readVoiceStatus(t, conn, "cloud")
			if restored.VoiceReason != "" || restored.VoiceSource != "speech-b · whisper-b" {
				t.Fatalf("restored B status = (%q, %q, %q), want cloud for speech-b",
					restored.VoiceState, restored.VoiceReason, restored.VoiceSource)
			}
		})
	}
}

func TestInFlightHearingReservationEnforcesAdmissionWithoutMonthLongLatch(t *testing.T) {
	thirtySecPCM := make([]byte, 2*16000*30)
	oneSecondPCM := make([]byte, 2*16000)

	t.Run("meter_and_settle_atomic_during_observe_admits_remaining_budget", func(t *testing.T) {
		clk := withSpeechClock(t, time.Date(2026, 3, 31, 23, 0, 0, 0, time.UTC))
		timers := catchSpeechTroubleTimers(t)
		inObserve := make(chan struct{}, 1)
		releaseObserve := make(chan struct{})
		var once sync.Once
		letObserve := func() { once.Do(func() { close(releaseObserve) }) }
		defer letObserve()

		prevWake := voiceWake
		voiceWake = func(*App, context.Context, string, string) (string, error) {
			select {
			case inObserve <- struct{}{}:
			default:
			}
			<-releaseObserve
			return "heard", nil
		}
		t.Cleanup(func() { voiceWake = prevWake })

		srv, _, asked := flakySpeechEngine(t, "thirty seconds")
		a := speechApp(t, srv.URL)
		a.cfg.Timezone = "UTC"
		a.cfg.Speech.STT.MonthlyMinutes = 1

		var firstErr error
		doneFirst := make(chan struct{})
		go func() {
			defer close(doneFirst)
			firstErr = a.HearUtterance(context.Background(), thirtySecPCM, 16000, 1, true)
		}()
		defer func() {
			letObserve()
			<-doneFirst
		}()
		select {
		case <-inObserve:
		case <-time.After(5 * time.Second):
			t.Fatal("first utterance never reached observeVoice")
		}

		if err := a.HearUtterance(context.Background(), oneSecondPCM, 16000, 1, false); err != nil {
			t.Fatalf("concurrent 1s utterance while first was in observeVoice failed: %v", err)
		}
		if asked.Load() != 2 {
			t.Fatalf("provider requests after concurrent 1s utterance = %d, want 2", asked.Load())
		}

		err := a.HearUtterance(context.Background(), thirtySecPCM, 16000, 1, false)
		var re *speechReserveError
		if !errors.Is(err, errSpeechCeiling) || !errors.As(err, &re) || re.exhausted {
			t.Fatalf("30s utterance over 29s remaining = %#v, want non-exhausted ceiling refusal", err)
		}
		delays, _, _ := timers.snapshot()
		if len(delays) != 1 || delays[0] != speechTroubleCooldown {
			t.Fatalf("non-exhausted refusal delays = %v, want [%v]", delays, speechTroubleCooldown)
		}

		letObserve()
		<-doneFirst
		if firstErr != nil {
			t.Fatalf("first utterance failed: %v", firstErr)
		}
		clk.Advance(speechTroubleCooldown)
		if state, reason, _ := a.VoiceStatus(); state != "cloud" || reason != "" {
			t.Fatalf("status after 30s cooldown in same month = %q (%q), want cloud", state, reason)
		}
		if err := a.HearUtterance(context.Background(), oneSecondPCM, 16000, 1, false); err != nil {
			t.Fatalf("follow-up 1s utterance in same month failed: %v", err)
		}
		if asked.Load() != 3 {
			t.Fatalf("provider requests after follow-up = %d, want 3", asked.Load())
		}
	})

	t.Run("in_flight_reservation_enforces_admission_and_recovers_on_settlement", func(t *testing.T) {
		clk := withSpeechClock(t, time.Date(2026, 3, 31, 23, 0, 0, 0, time.UTC))
		timers := catchSpeechTroubleTimers(t)

		var reqNum atomic.Int32
		heldArrived := make(chan struct{}, 1)
		releaseHeld := make(chan struct{})
		var once sync.Once
		letHeld := func() { once.Do(func() { close(releaseHeld) }) }

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := reqNum.Add(1)
			if n == 2 {
				select {
				case heldArrived <- struct{}{}:
				default:
				}
				<-releaseHeld
				http.Error(w, "in-flight request failed", http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"text": "ok"})
		}))
		t.Cleanup(srv.Close)
		t.Cleanup(letHeld)

		a := speechApp(t, srv.URL)
		a.cfg.Timezone = "UTC"
		a.cfg.Speech.STT.MonthlyMinutes = 1

		if err := a.HearUtterance(context.Background(), thirtySecPCM, 16000, 1, false); err != nil {
			t.Fatalf("initial 30s utterance failed: %v", err)
		}

		var heldErr error
		doneHeld := make(chan struct{})
		go func() {
			defer close(doneHeld)
			heldErr = a.HearUtterance(context.Background(), thirtySecPCM, 16000, 1, false)
		}()
		defer func() {
			letHeld()
			<-doneHeld
		}()
		select {
		case <-heldArrived:
		case <-time.After(5 * time.Second):
			t.Fatal("held 30s utterance never reached provider")
		}

		err := a.HearUtterance(context.Background(), oneSecondPCM, 16000, 1, false)
		var re *speechReserveError
		if !errors.Is(err, errSpeechCeiling) || !errors.As(err, &re) || re.exhausted {
			t.Fatalf("concurrent 1s during 30s hold = %#v, want non-exhausted ceiling refusal", err)
		}
		if reqNum.Load() != 2 {
			t.Fatalf("refused 1s utterance reached provider: requests=%d, want 2", reqNum.Load())
		}
		delays, _, _ := timers.snapshot()
		if len(delays) != 1 || delays[0] != speechTroubleCooldown {
			t.Fatalf("in-flight refusal delays = %v, want [%v] (not month-long)", delays, speechTroubleCooldown)
		}

		letHeld()
		<-doneHeld
		if heldErr == nil {
			t.Fatal("expected held 30s utterance to fail")
		}
		clk.Advance(speechTroubleCooldown)
		if state, reason, _ := a.VoiceStatus(); state != "cloud" || reason != "" {
			t.Fatalf("status after settlement and 30s cooldown in same month = %q (%q), want cloud", state, reason)
		}
		if err := a.HearUtterance(context.Background(), oneSecondPCM, 16000, 1, false); err != nil {
			t.Fatalf("1s utterance after unspent reservation settled failed: %v", err)
		}
		if reqNum.Load() != 3 {
			t.Fatalf("provider requests after recovery = %d, want 3", reqNum.Load())
		}
	})
}

func TestObsoleteMonthRefusalDoesNotEraseNewerMonthTransientRefusal(t *testing.T) {

	novLate := time.Date(2026, 12, 1, 4, 59, 59, 0, time.UTC)
	decStart := time.Date(2026, 12, 1, 5, 0, 0, 0, time.UTC)

	var clockMu sync.Mutex
	curTime := time.Date(2026, 12, 1, 4, 0, 0, 0, time.UTC)
	armed := false
	step := 0
	novAtNote := make(chan struct{}, 1)
	releaseNov := make(chan struct{})
	var relOnce sync.Once
	letNov := func() { relOnce.Do(func() { close(releaseNov) }) }

	prevNow := voiceNow
	voiceNow = func() time.Time {
		clockMu.Lock()
		if !armed {
			now := curTime
			clockMu.Unlock()
			return now
		}
		step++
		n := step
		if n == 1 {
			clockMu.Unlock()
			return novLate
		}
		if n == 2 {
			curTime = decStart
			clockMu.Unlock()
			select {
			case novAtNote <- struct{}{}:
			default:
			}
			<-releaseNov
			return decStart
		}
		now := curTime
		clockMu.Unlock()
		return now
	}
	t.Cleanup(func() { voiceNow = prevNow })

	timers := catchSpeechTroubleTimers(t)
	pushes := countVoiceStatusPushes(t)
	srv, failMsg, _ := flakySpeechEngine(t, "nov spend")
	a := speechApp(t, srv.URL)
	a.cfg.Timezone = "America/New_York"
	a.cfg.Speech.STT.MonthlyMinutes = 1

	oneMinutePCM := make([]byte, 2*16000*60)
	oneSecondPCM := make([]byte, 2*16000)
	if err := a.HearUtterance(context.Background(), oneMinutePCM, 16000, 1, false); err != nil {
		t.Fatalf("spending November cap failed: %v", err)
	}

	clockMu.Lock()
	armed = true
	clockMu.Unlock()

	var novErr error
	doneNov := make(chan struct{})
	go func() {
		defer close(doneNov)
		novErr = a.HearUtterance(context.Background(), oneSecondPCM, 16000, 1, false)
	}()
	defer func() {
		letNov()
		<-doneNov
	}()
	select {
	case <-novAtNote:
	case <-time.After(5 * time.Second):
		t.Fatal("obsolete November refusal never reached noteSpeechTrouble")
	}

	failMsg.Store("december transient 503")
	if err := a.HearUtterance(context.Background(), oneSecondPCM, 16000, 1, false); err == nil {
		t.Fatal("expected December transient 503 failure")
	}
	if state, reason, _ := a.VoiceStatus(); state != "unreachable" || !strings.Contains(reason, "december transient 503") {
		t.Fatalf("December transient status = %q (%q), want unreachable naming december transient 503", state, reason)
	}
	delays, acts, handles := timers.snapshot()
	if len(delays) != 1 || delays[0] != speechTroubleCooldown {
		t.Fatalf("December armed timers = %v, want [%v]", delays, speechTroubleCooldown)
	}
	beforePushes := pushes.Load()
	a.speechTrouble.mu.Lock()
	decGen := a.speechTrouble.gen
	decTimer := a.speechTrouble.timer
	a.speechTrouble.mu.Unlock()
	if decTimer != handles[0] {
		t.Fatal("December recovery timer not installed")
	}

	letNov()
	<-doneNov
	if !errors.Is(novErr, errSpeechCeiling) {
		t.Fatalf("expected November ceiling refusal, got: %v", novErr)
	}
	if pushes.Load() != beforePushes {
		t.Fatalf("obsolete November note pushed status: got %d, want %d", pushes.Load(), beforePushes)
	}
	if state, reason, _ := a.VoiceStatus(); state != "unreachable" || !strings.Contains(reason, "december transient 503") {
		t.Fatalf("after obsolete November note, status = %q (%q), want unreachable naming december transient 503", state, reason)
	}
	a.speechTrouble.mu.Lock()
	sameGen := a.speechTrouble.gen == decGen
	sameTimer := a.speechTrouble.timer == decTimer
	a.speechTrouble.mu.Unlock()
	if !sameGen || !sameTimer {
		t.Fatalf("obsolete November note altered December latch: sameGen=%v sameTimer=%v", sameGen, sameTimer)
	}
	if !handles[0].Stop() {
		t.Fatal("obsolete November note stopped December's active recovery timer")
	}
	handles[0].Reset(time.Hour)

	failMsg.Store("")
	clockMu.Lock()
	curTime = curTime.Add(speechTroubleCooldown)
	clockMu.Unlock()
	acts[0]()
	if pushes.Load() != beforePushes+1 {
		t.Fatalf("December recovery callback push count = %d, want %d", pushes.Load(), beforePushes+1)
	}
	if handles[0].Stop() {
		t.Fatal("December recovery callback did not stop its timer on expiry")
	}
	if state, reason, _ := a.VoiceStatus(); state != "cloud" || reason != "" {
		t.Fatalf("status after December timer fired = %q (%q), want cloud", state, reason)
	}
}

func TestNoteSpeechTroublePauseAfterConfigCheckPreservesNewerSettingsRefusal(t *testing.T) {
	t0 := time.Date(2026, 3, 31, 23, 50, 0, 0, time.UTC)
	var clockMu sync.Mutex
	curTime := t0
	paused := false
	aAtClock := make(chan struct{}, 1)
	releaseA := make(chan struct{})
	var relOnce sync.Once
	letA := func() { relOnce.Do(func() { close(releaseA) }) }

	prevNow := voiceNow
	voiceNow = func() time.Time {
		clockMu.Lock()
		if !paused {
			paused = true
			clockMu.Unlock()
			select {
			case aAtClock <- struct{}{}:
			default:
			}
			<-releaseA
			return t0
		}
		now := curTime
		clockMu.Unlock()
		return now
	}
	t.Cleanup(func() { voiceNow = prevNow })

	timers := catchSpeechTroubleTimers(t)
	pushes := countVoiceStatusPushes(t)
	srvA, failMsgA, _ := flakySpeechEngine(t, "unused A")
	failMsgA.Store("outage on A")
	srvB, failMsgB, _ := flakySpeechEngine(t, "B ok")
	failMsgB.Store("outage on B")

	a := twoProviderSpeechApp(t, srvA.URL, srvB.URL)

	var errA error
	doneA := make(chan struct{})
	go func() {
		defer close(doneA)
		errA = a.HearUtterance(context.Background(), make([]byte, 3200), 16000, 1, false)
	}()
	defer func() {
		letA()
		<-doneA
	}()
	select {
	case <-aAtClock:
	case <-time.After(5 * time.Second):
		t.Fatal("A refusal never reached voiceNow inside noteSpeechTrouble")
	}

	a.cfgMu.Lock()
	a.cfg.Speech.STT = STTConfig{Provider: "speech-b", Model: "whisper-b"}
	a.cfgMu.Unlock()
	if err := a.HearUtterance(context.Background(), make([]byte, 3200), 16000, 1, false); err == nil {
		t.Fatal("expected HTTP 503 failure under B")
	}
	if state, reason, source := a.VoiceStatus(); state != "unreachable" || !strings.Contains(reason, "outage on B") || source != "speech-b · whisper-b" {
		t.Fatalf("B status before A resumes = (%q, %q, %q), want unreachable naming outage on B", state, reason, source)
	}
	delays, acts, handles := timers.snapshot()
	if len(delays) != 1 || delays[0] != speechTroubleCooldown {
		t.Fatalf("B armed timers = %v, want [%v]", delays, speechTroubleCooldown)
	}
	beforePushes := pushes.Load()
	a.speechTrouble.mu.Lock()
	genB := a.speechTrouble.gen
	timerB := a.speechTrouble.timer
	a.speechTrouble.mu.Unlock()
	if timerB != handles[0] {
		t.Fatal("B recovery timer not installed")
	}

	letA()
	<-doneA
	if errA == nil {
		t.Fatal("expected HTTP 503 failure under A")
	}
	if pushes.Load() != beforePushes {
		t.Fatalf("late A note pushed status: got %d, want %d", pushes.Load(), beforePushes)
	}
	if state, reason, source := a.VoiceStatus(); state != "unreachable" || !strings.Contains(reason, "outage on B") || source != "speech-b · whisper-b" {
		t.Fatalf("after A resumed, B status = (%q, %q, %q), want unreachable naming outage on B", state, reason, source)
	}
	a.speechTrouble.mu.Lock()
	sameGen := a.speechTrouble.gen == genB
	sameTimer := a.speechTrouble.timer == timerB
	a.speechTrouble.mu.Unlock()
	if !sameGen || !sameTimer {
		t.Fatalf("late A note altered B latch: sameGen=%v sameTimer=%v", sameGen, sameTimer)
	}
	if !handles[0].Stop() {
		t.Fatal("late A note stopped B's active recovery timer")
	}
	handles[0].Reset(time.Hour)

	failMsgB.Store("")
	clockMu.Lock()
	curTime = curTime.Add(speechTroubleCooldown)
	clockMu.Unlock()
	acts[0]()
	if pushes.Load() != beforePushes+1 {
		t.Fatalf("B recovery callback push count = %d, want %d", pushes.Load(), beforePushes+1)
	}
	if handles[0].Stop() {
		t.Fatal("B recovery callback did not stop its timer on expiry")
	}
	if state, reason, _ := a.VoiceStatus(); state != "cloud" || reason != "" {
		t.Fatalf("status after B timer fired = %q (%q), want cloud", state, reason)
	}
}

func TestRefusedMixedSpeechSaveKeepsActiveTroubleAndTimer(t *testing.T) {
	t.Run("mixed_save_with_failing_tts_preserves_active_stt_trouble_and_timer", func(t *testing.T) {
		clk := withSpeechClock(t, time.Date(2026, 3, 31, 23, 50, 0, 0, time.UTC))
		timers := catchSpeechTroubleTimers(t)
		pushes := countVoiceStatusPushes(t)
		srvA, failMsgA, _ := flakySpeechEngine(t, "A ok")
		failMsgA.Store("outage on A")
		srvB, _, _ := flakySpeechEngine(t, "B ok")
		badTTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "tts broken", http.StatusServiceUnavailable)
		}))
		t.Cleanup(badTTS.Close)

		a := newVoiceApp(t)
		dir := filepath.Dir(a.cfg.SourcePath)
		blob, err := json.Marshal(map[string]any{
			"providers": []map[string]any{
				{"name": "speech-a", "url": srvA.URL, "default_model": "whisper-a", "api_key": "k-a"},
				{"name": "speech-b", "url": srvB.URL, "default_model": "whisper-b", "api_key": "k-b"},
				{"name": "bad-tts", "url": badTTS.URL, "api_key": "k-tts"},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "providers.json"), blob, 0o600); err != nil {
			t.Fatal(err)
		}
		a.cfg.Speech.STT = STTConfig{Provider: "speech-a", Model: "whisper-a"}

		if err := a.HearUtterance(context.Background(), make([]byte, 3200), 16000, 1, false); err == nil {
			t.Fatal("expected HTTP 503 failure under A")
		}
		if state, reason, _ := a.VoiceStatus(); state != "unreachable" || !strings.Contains(reason, "outage on A") {
			t.Fatalf("status under A = %q (%q), want unreachable naming outage on A", state, reason)
		}
		_, acts, handles := timers.snapshot()
		if len(handles) != 1 {
			t.Fatalf("armed timers = %d, want 1", len(handles))
		}
		beforePushes := pushes.Load()
		a.speechTrouble.mu.Lock()
		genA := a.speechTrouble.gen
		timerA := a.speechTrouble.timer
		a.speechTrouble.mu.Unlock()

		_, err = a.applyConfigChange(map[string]any{
			"speech.stt.provider": "speech-b",
			"speech.stt.model":    "whisper-b",
			"speech.tts.provider": "bad-tts",
			"speech.tts.model":    "tts-1",
			"speech.tts.voice":    "alloy",
		})
		if err == nil || !strings.Contains(err.Error(), "voice replies refused") {
			t.Fatalf("expected refused mixed save on failing TTS, got: %v", err)
		}
		if pushes.Load() != beforePushes {
			t.Fatalf("refused mixed save pushed status: got %d, want %d", pushes.Load(), beforePushes)
		}
		if got := a.configSnapshot().Speech.STT.Provider; got != "speech-a" {
			t.Fatalf("active STT provider changed after refused save: %q", got)
		}
		if state, reason, _ := a.VoiceStatus(); state != "unreachable" || !strings.Contains(reason, "outage on A") {
			t.Fatalf("after refused mixed save, A status = %q (%q), want unreachable naming outage on A", state, reason)
		}
		a.speechTrouble.mu.Lock()
		sameGen := a.speechTrouble.gen == genA
		sameTimer := a.speechTrouble.timer == timerA
		a.speechTrouble.mu.Unlock()
		if !sameGen || !sameTimer {
			t.Fatalf("refused mixed save altered A latch: sameGen=%v sameTimer=%v", sameGen, sameTimer)
		}
		if !handles[0].Stop() {
			t.Fatal("refused mixed save stopped A's active recovery timer")
		}
		handles[0].Reset(time.Hour)

		failMsgA.Store("")
		clk.Advance(speechTroubleCooldown)
		acts[0]()
		if pushes.Load() != beforePushes+1 {
			t.Fatalf("A recovery callback push count = %d, want %d", pushes.Load(), beforePushes+1)
		}
		if handles[0].Stop() {
			t.Fatal("A recovery callback did not stop its timer on expiry")
		}
		if state, reason, _ := a.VoiceStatus(); state != "cloud" || reason != "" {
			t.Fatalf("status after A timer fired = %q (%q), want cloud", state, reason)
		}
	})

	t.Run("same_settings_save_does_not_clear_exhausted_monthly_ceiling", func(t *testing.T) {
		clk := withSpeechClock(t, time.Date(2026, 3, 31, 23, 0, 0, 0, time.UTC))
		timers := catchSpeechTroubleTimers(t)
		pushes := countVoiceStatusPushes(t)
		srv, _, _ := flakySpeechEngine(t, "ok")
		a := speechApp(t, srv.URL)
		a.cfg.Timezone = "UTC"
		a.cfg.Speech.STT.MonthlyMinutes = 1

		oneMinutePCM := make([]byte, 2*16000*60)
		oneSecondPCM := make([]byte, 2*16000)
		if err := a.HearUtterance(context.Background(), oneMinutePCM, 16000, 1, false); err != nil {
			t.Fatalf("spending March cap failed: %v", err)
		}
		if err := a.HearUtterance(context.Background(), oneSecondPCM, 16000, 1, false); !errors.Is(err, errSpeechCeiling) {
			t.Fatalf("expected March ceiling refusal, got: %v", err)
		}
		_, acts, handles := timers.snapshot()
		if len(handles) != 1 {
			t.Fatalf("armed ceiling timers = %d, want 1", len(handles))
		}
		beforePushes := pushes.Load()
		a.speechTrouble.mu.Lock()
		genCap := a.speechTrouble.gen
		timerCap := a.speechTrouble.timer
		a.speechTrouble.mu.Unlock()

		if _, err := a.applyConfigChange(map[string]any{
			"speech.stt.provider": "local-speech",
			"speech.stt.model":    "whisper-1",
		}); err != nil {
			t.Fatalf("same-settings save failed: %v", err)
		}
		if pushes.Load() != beforePushes {
			t.Fatalf("same-settings save under exhausted cap pushed status: got %d, want %d", pushes.Load(), beforePushes)
		}
		if state, reason, _ := a.VoiceStatus(); state != "unreachable" || !strings.Contains(reason, "ceiling") {
			t.Fatalf("after same-settings save under exhausted cap, status = %q (%q), want unreachable with ceiling", state, reason)
		}
		a.speechTrouble.mu.Lock()
		sameGen := a.speechTrouble.gen == genCap
		sameTimer := a.speechTrouble.timer == timerCap
		a.speechTrouble.mu.Unlock()
		if !sameGen || !sameTimer {
			t.Fatalf("same-settings save altered exhausted ceiling latch: sameGen=%v sameTimer=%v", sameGen, sameTimer)
		}
		if !handles[0].Stop() {
			t.Fatal("same-settings save stopped exhausted ceiling's active recovery timer")
		}
		handles[0].Reset(time.Hour)

		clk.Set(time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC))
		acts[0]()
		if pushes.Load() != beforePushes+1 {
			t.Fatalf("April rollover callback push count = %d, want %d", pushes.Load(), beforePushes+1)
		}
		if handles[0].Stop() {
			t.Fatal("April rollover callback did not stop its timer on expiry")
		}
		if state, reason, _ := a.VoiceStatus(); state != "cloud" || reason != "" {
			t.Fatalf("status at April rollover = %q (%q), want cloud", state, reason)
		}
	})
}

func TestPreMidnightSampleRetainedAcrossRolloverDoesNotEraseDecemberLatch(t *testing.T) {
	novLate := time.Date(2026, 12, 1, 4, 59, 59, 0, time.UTC)
	decStart := time.Date(2026, 12, 1, 5, 0, 0, 0, time.UTC)
	janStart := time.Date(2027, 1, 1, 5, 0, 0, 0, time.UTC)
	oneMinutePCM := make([]byte, 2*16000*60)
	oneSecondPCM := make([]byte, 2*16000)

	t.Run("retained_pre_midnight_refusal_does_not_overwrite_december_transient_failure", func(t *testing.T) {
		var clockMu sync.Mutex
		curTime := time.Date(2026, 12, 1, 4, 0, 0, 0, time.UTC)
		armed := false
		step := 0
		novPaused := make(chan struct{}, 1)
		releaseNov := make(chan struct{})
		var relOnce sync.Once
		letNov := func() { relOnce.Do(func() { close(releaseNov) }) }

		prevNow := voiceNow
		voiceNow = func() time.Time {
			clockMu.Lock()
			if !armed {
				now := curTime
				clockMu.Unlock()
				return now
			}
			step++
			n := step
			if n == 1 {
				clockMu.Unlock()
				return novLate
			}
			if n == 2 {
				curTime = decStart
				clockMu.Unlock()
				select {
				case novPaused <- struct{}{}:
				default:
				}
				<-releaseNov
				return novLate
			}
			now := curTime
			clockMu.Unlock()
			return now
		}
		t.Cleanup(func() { voiceNow = prevNow })

		timers := catchSpeechTroubleTimers(t)
		pushes := countVoiceStatusPushes(t)
		srv, failMsg, _ := flakySpeechEngine(t, "nov spend")
		a := speechApp(t, srv.URL)
		a.cfg.Timezone = "America/New_York"
		a.cfg.Speech.STT.MonthlyMinutes = 1

		if err := a.HearUtterance(context.Background(), oneMinutePCM, 16000, 1, false); err != nil {
			t.Fatalf("spending November cap failed: %v", err)
		}

		clockMu.Lock()
		armed = true
		clockMu.Unlock()

		var novErr error
		doneNov := make(chan struct{})
		go func() {
			defer close(doneNov)
			novErr = a.HearUtterance(context.Background(), oneSecondPCM, 16000, 1, false)
		}()
		defer func() {
			letNov()
			<-doneNov
		}()
		select {
		case <-novPaused:
		case <-time.After(5 * time.Second):
			t.Fatal("November refusal never paused at noteSpeechTrouble clock read")
		}

		failMsg.Store("december transient 503")
		if err := a.HearUtterance(context.Background(), oneSecondPCM, 16000, 1, false); err == nil {
			t.Fatal("expected December transient 503 failure")
		}
		if state, reason, _ := a.VoiceStatus(); state != "unreachable" || !strings.Contains(reason, "december transient 503") {
			t.Fatalf("December status = %q (%q), want unreachable naming december transient 503", state, reason)
		}
		delays, acts, handles := timers.snapshot()
		if len(delays) != 1 || delays[0] != speechTroubleCooldown {
			t.Fatalf("December armed timers = %v, want [%v]", delays, speechTroubleCooldown)
		}
		beforePushes := pushes.Load()
		a.speechTrouble.mu.Lock()
		decGen := a.speechTrouble.gen
		decTimer := a.speechTrouble.timer
		a.speechTrouble.mu.Unlock()

		letNov()
		<-doneNov
		if !errors.Is(novErr, errSpeechCeiling) {
			t.Fatalf("expected November ceiling refusal, got: %v", novErr)
		}
		if pushes.Load() != beforePushes {
			t.Fatalf("retained pre-midnight refusal pushed status: got %d, want %d", pushes.Load(), beforePushes)
		}
		if state, reason, _ := a.VoiceStatus(); state != "unreachable" || !strings.Contains(reason, "december transient 503") {
			t.Fatalf("after retained pre-midnight refusal resumed, status = %q (%q), want unreachable naming december transient 503", state, reason)
		}
		a.speechTrouble.mu.Lock()
		sameGen := a.speechTrouble.gen == decGen
		sameTimer := a.speechTrouble.timer == decTimer
		a.speechTrouble.mu.Unlock()
		if !sameGen || !sameTimer {
			t.Fatalf("retained pre-midnight refusal altered December latch: sameGen=%v sameTimer=%v", sameGen, sameTimer)
		}
		if !handles[0].Stop() {
			t.Fatal("retained pre-midnight refusal stopped December's active recovery timer")
		}
		handles[0].Reset(time.Hour)

		failMsg.Store("")
		clockMu.Lock()
		curTime = curTime.Add(speechTroubleCooldown)
		clockMu.Unlock()
		acts[0]()
		if pushes.Load() != beforePushes+1 {
			t.Fatalf("December recovery callback push count = %d, want %d", pushes.Load(), beforePushes+1)
		}
		if handles[0].Stop() {
			t.Fatal("December recovery callback did not stop its timer on expiry")
		}
		if state, reason, _ := a.VoiceStatus(); state != "cloud" || reason != "" {
			t.Fatalf("status after December timer fired = %q (%q), want cloud", state, reason)
		}
	})

	t.Run("retained_pre_midnight_success_does_not_clear_december_ceiling", func(t *testing.T) {
		var clockMu sync.Mutex
		curTime := novLate
		step := 0
		novPaused := make(chan struct{}, 1)
		releaseNov := make(chan struct{})
		var relOnce sync.Once
		letNov := func() { relOnce.Do(func() { close(releaseNov) }) }

		prevNow := voiceNow
		voiceNow = func() time.Time {
			clockMu.Lock()
			step++
			n := step
			if n <= 2 {

				clockMu.Unlock()
				return novLate
			}
			if n == 3 {

				curTime = decStart
				clockMu.Unlock()
				select {
				case novPaused <- struct{}{}:
				default:
				}
				<-releaseNov
				return novLate
			}
			now := curTime
			clockMu.Unlock()
			return now
		}
		t.Cleanup(func() { voiceNow = prevNow })

		timers := catchSpeechTroubleTimers(t)
		pushes := countVoiceStatusPushes(t)
		srv, _, _ := flakySpeechEngine(t, "ok")
		a := speechApp(t, srv.URL)
		a.cfg.Timezone = "America/New_York"
		a.cfg.Speech.STT.MonthlyMinutes = 1

		var novErr error
		doneNov := make(chan struct{})
		go func() {
			defer close(doneNov)
			novErr = a.HearUtterance(context.Background(), oneSecondPCM, 16000, 1, false)
		}()
		defer func() {
			letNov()
			<-doneNov
		}()
		select {
		case <-novPaused:
		case <-time.After(5 * time.Second):
			t.Fatal("November success never paused at clearSpeechTrouble clock read")
		}

		if err := a.HearUtterance(context.Background(), oneMinutePCM, 16000, 1, false); err != nil {
			t.Fatalf("spending December cap failed: %v", err)
		}
		if err := a.HearUtterance(context.Background(), oneSecondPCM, 16000, 1, false); !errors.Is(err, errSpeechCeiling) {
			t.Fatalf("expected December ceiling refusal, got: %v", err)
		}
		if state, reason, _ := a.VoiceStatus(); state != "unreachable" || !strings.Contains(reason, "ceiling") {
			t.Fatalf("December ceiling status = %q (%q), want unreachable with ceiling", state, reason)
		}
		_, acts, handles := timers.snapshot()
		if len(handles) != 1 {
			t.Fatalf("December ceiling armed timers = %d, want 1", len(handles))
		}
		beforePushes := pushes.Load()
		a.speechTrouble.mu.Lock()
		decGen := a.speechTrouble.gen
		decTimer := a.speechTrouble.timer
		a.speechTrouble.mu.Unlock()

		letNov()
		<-doneNov
		if novErr != nil {
			t.Fatalf("November utterance failed: %v", novErr)
		}
		if pushes.Load() != beforePushes {
			t.Fatalf("retained pre-midnight success pushed status: got %d, want %d", pushes.Load(), beforePushes)
		}
		if state, reason, _ := a.VoiceStatus(); state != "unreachable" || !strings.Contains(reason, "ceiling") {
			t.Fatalf("after retained pre-midnight success resumed, status = %q (%q), want unreachable with ceiling", state, reason)
		}
		a.speechTrouble.mu.Lock()
		sameGen := a.speechTrouble.gen == decGen
		sameTimer := a.speechTrouble.timer == decTimer
		a.speechTrouble.mu.Unlock()
		if !sameGen || !sameTimer {
			t.Fatalf("retained pre-midnight success altered December ceiling latch: sameGen=%v sameTimer=%v", sameGen, sameTimer)
		}
		if !handles[0].Stop() {
			t.Fatal("retained pre-midnight success stopped December ceiling's active recovery timer")
		}
		handles[0].Reset(time.Hour)

		clockMu.Lock()
		curTime = janStart
		clockMu.Unlock()
		acts[0]()
		if pushes.Load() != beforePushes+1 {
			t.Fatalf("January rollover callback push count = %d, want %d", pushes.Load(), beforePushes+1)
		}
		if handles[0].Stop() {
			t.Fatal("January rollover callback did not stop its timer on expiry")
		}
		if state, reason, _ := a.VoiceStatus(); state != "cloud" || reason != "" {
			t.Fatalf("status at January rollover = %q (%q), want cloud", state, reason)
		}
	})
}

func TestMixedSaveSameSTTPreservesNewerFailureAcrossTTSAndPublication(t *testing.T) {
	for _, tc := range []struct {
		name            string
		recordNewer     bool
		mutateProviders bool
		wantSaveRefused bool
	}{
		{name: "newer_503_during_tts_and_refused_publication_survives", recordNewer: true, mutateProviders: true, wantSaveRefused: true},
		{name: "newer_503_during_tts_survives_even_when_publication_succeeds", recordNewer: true, mutateProviders: false, wantSaveRefused: false},
		{name: "earlier_503_survives_when_publication_refused_after_checks", recordNewer: false, mutateProviders: true, wantSaveRefused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clk := withSpeechClock(t, time.Date(2026, 3, 31, 23, 50, 0, 0, time.UTC))
			timers := catchSpeechTroubleTimers(t)
			pushes := countVoiceStatusPushes(t)

			srvA, failMsgA, _ := flakySpeechEngine(t, "A ok")
			failMsgA.Store("earlier outage alpha")

			ttsArrived := make(chan struct{}, 1)
			releaseTTS := make(chan struct{})
			var ttsOnce sync.Once
			letTTS := func() { ttsOnce.Do(func() { close(releaseTTS) }) }
			goodTTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.ReadAll(r.Body)
				select {
				case ttsArrived <- struct{}{}:
				default:
				}
				<-releaseTTS
				w.Header().Set("Content-Type", "audio/pcm")
				_, _ = w.Write(samples(40))
			}))
			t.Cleanup(goodTTS.Close)
			t.Cleanup(letTTS)

			a := newVoiceApp(t)
			dir := filepath.Dir(a.cfg.SourcePath)
			provPath := filepath.Join(dir, "providers.json")
			writeProviders := func(extra bool) {
				t.Helper()
				list := []map[string]any{
					{"name": "speech-a", "url": srvA.URL, "default_model": "whisper-a", "api_key": "k-a"},
					{"name": "good-tts", "url": goodTTS.URL, "api_key": "k-tts"},
				}
				if extra {
					list = append(list, map[string]any{"name": "extra-provider", "url": "http://127.0.0.1:9"})
				}
				blob, err := json.Marshal(map[string]any{"providers": list})
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(provPath, blob, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			writeProviders(false)
			a.cfg.Speech.STT = STTConfig{Provider: "speech-a", Model: "whisper-a"}

			if err := a.HearUtterance(context.Background(), make([]byte, 3200), 16000, 1, false); err == nil {
				t.Fatal("expected initial 503 failure on A")
			}
			failMsgA.Store("")

			var saveErr error
			doneSave := make(chan struct{})
			go func() {
				defer close(doneSave)
				_, saveErr = a.applyConfigChange(map[string]any{
					"speech.stt.provider": "speech-a",
					"speech.stt.model":    "whisper-a",
					"speech.tts.provider": "good-tts",
					"speech.tts.model":    "tts-1",
					"speech.tts.voice":    "alloy",
				})
			}()
			defer func() {
				letTTS()
				<-doneSave
			}()
			select {
			case <-ttsArrived:
			case <-time.After(5 * time.Second):
				t.Fatal("TTS probe never started after STT probe succeeded")
			}

			wantReason := "earlier outage alpha"
			wantTimers := 1
			if tc.recordNewer {

				clk.Advance(5 * time.Second)
				failMsgA.Store("newer outage beta")
				if err := a.HearUtterance(context.Background(), make([]byte, 3200), 16000, 1, false); err == nil {
					t.Fatal("expected newer 503 failure on A during TTS probe")
				}
				wantReason = "newer outage beta"
				wantTimers = 2
			}
			if state, reason, _ := a.VoiceStatus(); state != "unreachable" || !strings.Contains(reason, wantReason) {
				t.Fatalf("status before save finishes = %q (%q), want unreachable naming %s", state, reason, wantReason)
			}
			_, acts, handles := timers.snapshot()
			if len(handles) != wantTimers {
				t.Fatalf("armed timers = %d, want %d", len(handles), wantTimers)
			}
			activeHandle, activeAct := handles[wantTimers-1], acts[wantTimers-1]
			beforePushes := pushes.Load()
			a.speechTrouble.mu.Lock()
			activeGen := a.speechTrouble.gen
			activeTimer := a.speechTrouble.timer
			a.speechTrouble.mu.Unlock()
			if activeTimer != activeHandle {
				t.Fatal("active recovery timer not installed")
			}

			if tc.mutateProviders {
				writeProviders(true)
			}
			letTTS()
			<-doneSave
			if tc.wantSaveRefused {
				if saveErr == nil || !strings.Contains(saveErr.Error(), "providers changed") {
					t.Fatalf("expected publication refusal after providers changed, got: %v", saveErr)
				}
			} else if saveErr != nil {
				t.Fatalf("expected save to succeed, got: %v", saveErr)
			}

			if pushes.Load() != beforePushes {
				t.Fatalf("mixed save produced false status push: got %d, want %d", pushes.Load(), beforePushes)
			}
			if state, reason, _ := a.VoiceStatus(); state != "unreachable" || !strings.Contains(reason, wantReason) {
				t.Fatalf("after mixed save, status = %q (%q), want unreachable naming %s", state, reason, wantReason)
			}
			a.speechTrouble.mu.Lock()
			sameGen := a.speechTrouble.gen == activeGen
			sameTimer := a.speechTrouble.timer == activeTimer
			a.speechTrouble.mu.Unlock()
			if !sameGen || !sameTimer {
				t.Fatalf("mixed save altered active latch: sameGen=%v sameTimer=%v", sameGen, sameTimer)
			}
			if !activeHandle.Stop() {
				t.Fatal("mixed save stopped active recovery timer")
			}
			activeHandle.Reset(time.Hour)

			failMsgA.Store("")
			clk.Advance(speechTroubleCooldown)
			activeAct()
			if pushes.Load() != beforePushes+1 {
				t.Fatalf("recovery callback push count = %d, want %d", pushes.Load(), beforePushes+1)
			}
			if activeHandle.Stop() {
				t.Fatal("recovery callback did not stop its timer on expiry")
			}
			if state, reason, _ := a.VoiceStatus(); state != "cloud" || reason != "" {
				t.Fatalf("status after active timer fired = %q (%q), want cloud", state, reason)
			}
		})
	}
}

func TestConcurrentUtteranceSuccessDoesNotClearNewerFailure(t *testing.T) {
	t0 := time.Date(2026, 3, 31, 23, 50, 0, 0, time.UTC)
	var clockMu sync.Mutex
	curTime := t0
	paused := false
	u1AfterTranscribe := make(chan struct{}, 1)
	releaseU1 := make(chan struct{})
	var relOnce sync.Once
	letU1 := func() { relOnce.Do(func() { close(releaseU1) }) }

	prevNow := voiceNow
	voiceNow = func() time.Time {
		clockMu.Lock()
		if !paused {

			paused = true
			clockMu.Unlock()
			select {
			case u1AfterTranscribe <- struct{}{}:
			default:
			}
			<-releaseU1
			clockMu.Lock()
			now := curTime
			clockMu.Unlock()
			return now
		}
		now := curTime
		clockMu.Unlock()
		return now
	}
	t.Cleanup(func() { voiceNow = prevNow })

	timers := catchSpeechTroubleTimers(t)
	pushes := countVoiceStatusPushes(t)
	srv, failMsg, asked := flakySpeechEngine(t, "ok")
	a := speechApp(t, srv.URL)

	var u1Err error
	doneU1 := make(chan struct{})
	go func() {
		defer close(doneU1)
		u1Err = a.HearUtterance(context.Background(), make([]byte, 3200), 16000, 1, false)
	}()
	defer func() {
		letU1()
		<-doneU1
	}()
	select {
	case <-u1AfterTranscribe:
	case <-time.After(5 * time.Second):
		t.Fatal("Utterance 1 never reached metering after provider 200")
	}
	if asked.Load() != 1 {
		t.Fatalf("provider requests after Utterance 1 transcribed = %d, want 1", asked.Load())
	}

	clockMu.Lock()
	curTime = curTime.Add(5 * time.Second)
	clockMu.Unlock()
	failMsg.Store("newer 503 outage")
	if err := a.HearUtterance(context.Background(), make([]byte, 3200), 16000, 1, false); err == nil {
		t.Fatal("expected HTTP 503 failure on Utterance 2")
	}
	if asked.Load() != 2 {
		t.Fatalf("provider requests after Utterance 2 failed = %d, want 2", asked.Load())
	}
	if state, reason, _ := a.VoiceStatus(); state != "unreachable" || !strings.Contains(reason, "newer 503 outage") {
		t.Fatalf("status after Utterance 2 failed = %q (%q), want unreachable naming newer 503 outage", state, reason)
	}
	_, _, handles := timers.snapshot()
	if len(handles) != 1 {
		t.Fatalf("armed timers = %d, want 1", len(handles))
	}
	beforePushes := pushes.Load()
	a.speechTrouble.mu.Lock()
	gen2 := a.speechTrouble.gen
	timer2 := a.speechTrouble.timer
	a.speechTrouble.mu.Unlock()
	if timer2 != handles[0] {
		t.Fatal("Utterance 2 recovery timer not installed")
	}

	clockMu.Lock()
	curTime = curTime.Add(5 * time.Second)
	clockMu.Unlock()
	letU1()
	<-doneU1
	if u1Err != nil {
		t.Fatalf("Utterance 1 failed: %v", u1Err)
	}
	if pushes.Load() != beforePushes {
		t.Fatalf("late Utterance 1 completion pushed status: got %d, want %d", pushes.Load(), beforePushes)
	}
	if state, reason, _ := a.VoiceStatus(); state != "unreachable" || !strings.Contains(reason, "newer 503 outage") {
		t.Fatalf("after Utterance 1 completed, status = %q (%q), want unreachable naming newer 503 outage", state, reason)
	}
	a.speechTrouble.mu.Lock()
	sameGen := a.speechTrouble.gen == gen2
	sameTimer := a.speechTrouble.timer == timer2
	a.speechTrouble.mu.Unlock()
	if !sameGen || !sameTimer {
		t.Fatalf("late Utterance 1 completion altered Utterance 2 latch: sameGen=%v sameTimer=%v", sameGen, sameTimer)
	}
	if !handles[0].Stop() {
		t.Fatal("late Utterance 1 completion stopped Utterance 2's active recovery timer")
	}
	handles[0].Reset(time.Hour)

	failMsg.Store("")
	clockMu.Lock()
	curTime = curTime.Add(2 * time.Second)
	clockMu.Unlock()
	if err := a.HearUtterance(context.Background(), make([]byte, 3200), 16000, 1, false); err != nil {
		t.Fatalf("Utterance 3 recovery failed: %v", err)
	}
	if asked.Load() != 3 {
		t.Fatalf("provider requests after Utterance 3 = %d, want 3", asked.Load())
	}
	if pushes.Load() != beforePushes+1 {
		t.Fatalf("Utterance 3 recovery push count = %d, want %d", pushes.Load(), beforePushes+1)
	}
	if handles[0].Stop() {
		t.Fatal("Utterance 3 recovery did not stop Utterance 2's timer")
	}
	if state, reason, _ := a.VoiceStatus(); state != "cloud" || reason != "" {
		t.Fatalf("status after Utterance 3 recovery = %q (%q), want cloud", state, reason)
	}
}

func TestConcurrentTransientErrorDoesNotDowngradeExhaustedMonthlyCeiling(t *testing.T) {
	t0 := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	clk := withSpeechClock(t, t0)
	timers := catchSpeechTroubleTimers(t)
	pushes := countVoiceStatusPushes(t)

	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var relOnce sync.Once
	let := func() { relOnce.Do(func() { close(release) }) }
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
		http.Error(w, "stale 503 while capped", http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(let)

	a := speechApp(t, srv.URL)
	a.cfg.Timezone = "UTC"
	a.cfg.Speech.STT.MonthlyMinutes = 1

	a.meterSpeech("local-speech", "stt", 0, 59500*time.Millisecond)

	var u1Err error
	doneU1 := make(chan struct{})
	go func() {
		defer close(doneU1)
		u1Err = a.HearUtterance(context.Background(), make([]byte, 16000), 16000, 1, false)
	}()
	defer func() {
		let()
		<-doneU1
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("Utterance 1 never reached the speech endpoint")
	}
	if asked.Load() != 1 {
		t.Fatalf("provider requests after Utterance 1 entered = %d, want 1", asked.Load())
	}

	a.meterSpeech("local-speech", "stt", 0, 500*time.Millisecond)

	clk.Advance(5 * time.Second)
	if err := a.HearUtterance(context.Background(), make([]byte, 3200), 16000, 1, false); err == nil {
		t.Fatal("expected exhausted monthly ceiling refusal on Utterance 2")
	}
	if asked.Load() != 1 {
		t.Fatalf("exhausted ceiling refusal contacted provider: requests = %d, want 1", asked.Load())
	}
	if state, reason, _ := a.VoiceStatus(); state != "unreachable" || !strings.Contains(reason, "ceiling") || !strings.Contains(reason, "1 December") {
		t.Fatalf("status after exhausted ceiling = %q (%q), want unreachable naming ceiling and 1 December", state, reason)
	}
	delays, cbs, handles := timers.snapshot()
	if len(handles) != 1 {
		t.Fatalf("armed timers = %d, want 1", len(handles))
	}
	wantDelay := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).Sub(clk.Now())
	if delays[0] != wantDelay || delays[0] <= speechTroubleCooldown {
		t.Fatalf("month-end timer delay = %v, want %v (> %v)", delays[0], wantDelay, speechTroubleCooldown)
	}
	beforePushes := pushes.Load()
	a.speechTrouble.mu.Lock()
	genExhausted := a.speechTrouble.gen
	timerExhausted := a.speechTrouble.timer
	periodExhausted := a.speechTrouble.period
	a.speechTrouble.mu.Unlock()
	if timerExhausted != handles[0] || periodExhausted != "2026-11" {
		t.Fatalf("exhausted ceiling latch mismatch: timerMatch=%v period=%q", timerExhausted == handles[0], periodExhausted)
	}

	clk.Advance(5 * time.Second)
	let()
	<-doneU1
	if u1Err == nil {
		t.Fatal("expected HTTP 503 failure on Utterance 1")
	}
	if pushes.Load() != beforePushes {
		t.Fatalf("late transient 503 pushed status: got %d, want %d", pushes.Load(), beforePushes)
	}
	if state, reason, _ := a.VoiceStatus(); state != "unreachable" || !strings.Contains(reason, "ceiling") || strings.Contains(reason, "stale 503 while capped") {
		t.Fatalf("after late 503, status = %q (%q), want unreachable naming ceiling without 503 downgrade", state, reason)
	}
	a.speechTrouble.mu.Lock()
	sameGen := a.speechTrouble.gen == genExhausted
	sameTimer := a.speechTrouble.timer == timerExhausted
	samePeriod := a.speechTrouble.period == "2026-11"
	a.speechTrouble.mu.Unlock()
	if !sameGen || !sameTimer || !samePeriod {
		t.Fatalf("late transient 503 altered exhausted ceiling latch: sameGen=%v sameTimer=%v samePeriod=%v", sameGen, sameTimer, samePeriod)
	}
	if !handles[0].Stop() {
		t.Fatal("late transient 503 stopped the active month-end recovery timer")
	}
	handles[0].Reset(time.Hour)

	clk.Advance(speechTroubleCooldown + time.Second)
	if state, reason, _ := a.VoiceStatus(); state != "unreachable" || !strings.Contains(reason, "ceiling") {
		t.Fatalf("status after 31s = %q (%q), want exhausted monthly ceiling still active", state, reason)
	}

	clk.Set(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	cbs[0]()
	if pushes.Load() != beforePushes+1 {
		t.Fatalf("month rollover push count = %d, want %d", pushes.Load(), beforePushes+1)
	}
	if handles[0].Stop() {
		t.Fatal("month rollover callback did not stop the month-end timer")
	}
	if state, reason, _ := a.VoiceStatus(); state != "cloud" || reason != "" {
		t.Fatalf("status after month rollover = %q (%q), want cloud", state, reason)
	}
}
