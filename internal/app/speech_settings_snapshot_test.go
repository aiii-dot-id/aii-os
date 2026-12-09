package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func twoEndpointSpeechApp(t *testing.T, urlA, urlB string) *App {
	t.Helper()
	a := newVoiceApp(t)
	a.cfg.Timezone = "UTC"
	dir := filepath.Dir(a.cfg.SourcePath)
	providers := map[string]any{
		"providers": []map[string]any{
			{"name": "provider-a", "url": urlA, "default_model": "whisper-a"},
			{"name": "provider-b", "url": urlB, "default_model": "whisper-b"},
		},
	}
	blob, err := json.Marshal(providers)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "providers.json"), blob, 0o600); err != nil {
		t.Fatal(err)
	}
	a.cfg.Speech.STT = STTConfig{Provider: "provider-a", Model: "whisper-a"}
	return a
}

func sttSpendMs(t *testing.T, a *App, month string) (msA, msB int64) {
	t.Helper()
	used, err := a.store.SpeechUsed(month)
	if err != nil {
		t.Fatalf("SpeechUsed(%q): %v", month, err)
	}
	for _, u := range used {
		if u.Direction != "stt" {
			continue
		}
		switch u.Provider {
		case "provider-a":
			msA += u.Ms
		case "provider-b":
			msB += u.Ms
		}
	}
	return msA, msB
}

func setSTTAndResetTrouble(a *App, stt STTConfig) {
	a.cfgMu.Lock()
	a.cfg.Speech.STT = stt
	a.speechTrouble.mu.Lock()
	a.speechTrouble.clearLocked()
	a.speechTrouble.highAt = time.Time{}
	a.speechTrouble.mu.Unlock()
	a.cfgMu.Unlock()
}

func runInterleavedSTTSwitch(t *testing.T, a *App, pcm []byte, startSTT, switchedSTT STTConfig) error {
	t.Helper()
	setSTTAndResetTrouble(a, startSTT)

	captured := make(chan struct{}, 1)
	release := make(chan struct{})
	var relOnce sync.Once
	letGo := func() { relOnce.Do(func() { close(release) }) }

	prev := hearUtteranceAfterSTTSnapshot
	hearUtteranceAfterSTTSnapshot = func() {
		select {
		case captured <- struct{}{}:
		default:
		}
		<-release
	}
	t.Cleanup(func() { hearUtteranceAfterSTTSnapshot = prev })

	var utErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		utErr = a.HearUtterance(context.Background(), pcm, 16000, 1, false)
	}()
	defer func() {
		letGo()
		<-done
		hearUtteranceAfterSTTSnapshot = prev
	}()

	select {
	case <-captured:
	case <-time.After(5 * time.Second):
		t.Fatal("HearUtterance never reached post-snapshot handshake")
	}

	a.cfgMu.Lock()
	a.cfg.Speech.STT = switchedSTT
	a.cfgMu.Unlock()

	letGo()
	<-done
	hearUtteranceAfterSTTSnapshot = prev
	return utErr
}

func TestHearUtteranceUsesSingleSTTSettingsSnapshot(t *testing.T) {
	t0 := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	month := "2026-11"
	pcm := make([]byte, 3200)
	wantMs := audioDuration(len(pcm), 16000, 1).Milliseconds()
	sttA := STTConfig{Provider: "provider-a", Model: "whisper-a"}
	sttB := STTConfig{Provider: "provider-b", Model: "whisper-b"}

	t.Run("failure_attribution", func(t *testing.T) {
		withSpeechClock(t, t0)
		catchSpeechTroubleTimers(t)
		countVoiceStatusPushes(t)

		srvA, _, hitsA := flakySpeechEngine(t, "")
		srvB, failB, hitsB := flakySpeechEngine(t, "")
		failB.Store("provider-b outage")

		a := twoEndpointSpeechApp(t, srvA.URL, srvB.URL)

		beforeMsA, beforeMsB := sttSpendMs(t, a, month)
		utErr := runInterleavedSTTSwitch(t, a, pcm, sttA, sttB)
		dA, dB := hitsA.Load(), hitsB.Load()
		afterMsA, afterMsB := sttSpendMs(t, a, month)
		dMsA, dMsB := afterMsA-beforeMsA, afterMsB-beforeMsB
		state, reason, source := a.VoiceStatus()
		t.Logf("interleaved A->B failure_attribution: called=(provider-a=%d, provider-b=%d) err=%v status=(%q, %q, %q) spend_ms=(provider-a=%d, provider-b=%d)",
			dA, dB, utErr, state, reason, source, dMsA, dMsB)

		if dB == 1 {
			if utErr == nil {
				t.Fatalf("endpoint provider-b returned 503 but HearUtterance succeeded")
			}
			if state != "unreachable" || !strings.Contains(reason, "provider-b outage") || !strings.HasPrefix(source, "provider-b") {
				t.Fatalf("interleaved A->B called provider-b (hitsA=%d hitsB=%d) and failed (%v) while provider-b is active, but VoiceStatus()=(%q, %q, %q)",
					dA, dB, utErr, state, reason, source)
			}
		}
		if dA != 1 || dB != 0 {
			t.Fatalf("interleaved A->B after snapshot of provider-a contacted (provider-a=%d, provider-b=%d), want (1, 0)", dA, dB)
		}
		if utErr != nil {
			t.Fatalf("interleaved A->B calling healthy provider-a failed: %v", utErr)
		}
		if dMsA != wantMs || dMsB != 0 {
			t.Fatalf("interleaved A->B calling provider-a metered (provider-a=%dms, provider-b=%dms), want (%dms, 0ms)", dMsA, dMsB, wantMs)
		}
		if state != "cloud" || reason != "" || !strings.HasPrefix(source, "provider-b") {
			t.Fatalf("interleaved A->B altered active provider-b status: (%q, %q, %q)", state, reason, source)
		}

		setSTTAndResetTrouble(a, sttB)
		beforeA, beforeB := hitsA.Load(), hitsB.Load()
		beforeMsA, beforeMsB = sttSpendMs(t, a, month)
		dirErr := a.HearUtterance(context.Background(), pcm, 16000, 1, false)
		dA, dB = hitsA.Load()-beforeA, hitsB.Load()-beforeB
		afterMsA, afterMsB = sttSpendMs(t, a, month)
		dMsA, dMsB = afterMsA-beforeMsA, afterMsB-beforeMsB
		state, reason, source = a.VoiceStatus()
		t.Logf("direct B failure_attribution: called=(provider-a=%d, provider-b=%d) err=%v status=(%q, %q, %q) spend_ms=(provider-a=%d, provider-b=%d)",
			dA, dB, dirErr, state, reason, source, dMsA, dMsB)
		if dA != 0 || dB != 1 || dirErr == nil {
			t.Fatalf("direct provider-b failure control: hits=(%d, %d) err=%v, want (0, 1) and non-nil error", dA, dB, dirErr)
		}
		if state != "unreachable" || !strings.Contains(reason, "provider-b outage") || !strings.HasPrefix(source, "provider-b") {
			t.Fatalf("direct provider-b failure left VoiceStatus()=(%q, %q, %q), want unreachable naming provider-b outage", state, reason, source)
		}
		if dMsA != 0 || dMsB != 0 {
			t.Fatalf("direct provider-b failure metered (provider-a=%dms, provider-b=%dms), want (0, 0)", dMsA, dMsB)
		}
	})

	t.Run("metering_attribution", func(t *testing.T) {
		withSpeechClock(t, t0)
		catchSpeechTroubleTimers(t)
		countVoiceStatusPushes(t)

		srvA, _, hitsA := flakySpeechEngine(t, "")
		srvB, _, hitsB := flakySpeechEngine(t, "")

		a := twoEndpointSpeechApp(t, srvA.URL, srvB.URL)

		beforeMsA, beforeMsB := sttSpendMs(t, a, month)
		utErr := runInterleavedSTTSwitch(t, a, pcm, sttA, sttB)
		dA, dB := hitsA.Load(), hitsB.Load()
		afterMsA, afterMsB := sttSpendMs(t, a, month)
		dMsA, dMsB := afterMsA-beforeMsA, afterMsB-beforeMsB
		t.Logf("interleaved A->B metering_attribution: called=(provider-a=%d, provider-b=%d) err=%v spend_ms=(provider-a=%d, provider-b=%d)",
			dA, dB, utErr, dMsA, dMsB)

		if utErr != nil {
			t.Fatalf("interleaved A->B against 200 endpoints failed: %v", utErr)
		}
		if dB == 1 && (dMsB != wantMs || dMsA != 0) {
			t.Fatalf("interleaved A->B called provider-b (hitsA=%d hitsB=%d), but metered spend delta was provider-a=%dms provider-b=%dms (want provider-a=0ms provider-b=%dms)",
				dA, dB, dMsA, dMsB, wantMs)
		}
		if dA != 1 || dB != 0 {
			t.Fatalf("interleaved A->B after snapshot of provider-a contacted (provider-a=%d, provider-b=%d), want (1, 0)", dA, dB)
		}
		if dMsA != wantMs || dMsB != 0 {
			t.Fatalf("interleaved A->B calling provider-a metered (provider-a=%dms, provider-b=%dms), want (%dms, 0ms)", dMsA, dMsB, wantMs)
		}

		setSTTAndResetTrouble(a, sttB)
		beforeA, beforeB := hitsA.Load(), hitsB.Load()
		beforeMsA, beforeMsB = sttSpendMs(t, a, month)
		if err := a.HearUtterance(context.Background(), pcm, 16000, 1, false); err != nil {
			t.Fatalf("direct provider-b metering control failed: %v", err)
		}
		dA, dB = hitsA.Load()-beforeA, hitsB.Load()-beforeB
		afterMsA, afterMsB = sttSpendMs(t, a, month)
		dMsA, dMsB = afterMsA-beforeMsA, afterMsB-beforeMsB
		t.Logf("direct B metering_attribution: called=(provider-a=%d, provider-b=%d) spend_ms=(provider-a=%d, provider-b=%d)",
			dA, dB, dMsA, dMsB)
		if dA != 0 || dB != 1 {
			t.Fatalf("direct provider-b metering control contacted (provider-a=%d, provider-b=%d), want (0, 1)", dA, dB)
		}
		if dMsA != 0 || dMsB != wantMs {
			t.Fatalf("direct provider-b metering control metered (provider-a=%dms, provider-b=%dms), want (0ms, %dms)", dMsA, dMsB, wantMs)
		}
	})

	t.Run("ceiling_attribution", func(t *testing.T) {
		withSpeechClock(t, t0)
		catchSpeechTroubleTimers(t)
		countVoiceStatusPushes(t)

		srvA, _, hitsA := flakySpeechEngine(t, "")
		srvB, _, hitsB := flakySpeechEngine(t, "")

		a := twoEndpointSpeechApp(t, srvA.URL, srvB.URL)
		sttUncappedA := STTConfig{Provider: "provider-a", Model: "whisper-a", MonthlyMinutes: 0}
		sttCappedB := STTConfig{Provider: "provider-b", Model: "whisper-b", MonthlyMinutes: 1}
		a.meterSpeech("provider-b", "stt", 0, 60*time.Second)

		beforeMsA, beforeMsB := sttSpendMs(t, a, month)
		utErr := runInterleavedSTTSwitch(t, a, pcm, sttUncappedA, sttCappedB)
		dA, dB := hitsA.Load(), hitsB.Load()
		afterMsA, afterMsB := sttSpendMs(t, a, month)
		dMsA, dMsB := afterMsA-beforeMsA, afterMsB-beforeMsB
		state, reason, source := a.VoiceStatus()
		t.Logf("interleaved A->B ceiling_attribution: called=(provider-a=%d, provider-b=%d) err=%v status=(%q, %q, %q) spend_ms=(provider-a=%d, provider-b=%d)",
			dA, dB, utErr, state, reason, source, dMsA, dMsB)

		if utErr != nil {
			t.Fatalf("interleaved uncapped provider-a -> capped provider-b refused with %v (VoiceStatus=(%q, %q, %q))", utErr, state, reason, source)
		}
		if dA != 1 || dB != 0 {
			t.Fatalf("interleaved uncapped provider-a contacted (provider-a=%d, provider-b=%d), want (1, 0)", dA, dB)
		}
		if dMsA != wantMs || dMsB != 0 {
			t.Fatalf("interleaved uncapped provider-a metered (provider-a=%dms, provider-b=%dms), want (%dms, 0ms)", dMsA, dMsB, wantMs)
		}
		if state != "cloud" || reason != "" {
			t.Fatalf("interleaved uncapped provider-a altered active provider-b status: (%q, %q, %q)", state, reason, source)
		}

		setSTTAndResetTrouble(a, sttCappedB)
		beforeA, beforeB := hitsA.Load(), hitsB.Load()
		beforeMsA, beforeMsB = sttSpendMs(t, a, month)
		dirErr := a.HearUtterance(context.Background(), pcm, 16000, 1, false)
		dA, dB = hitsA.Load()-beforeA, hitsB.Load()-beforeB
		afterMsA, afterMsB = sttSpendMs(t, a, month)
		dMsA, dMsB = afterMsA-beforeMsA, afterMsB-beforeMsB
		state, reason, source = a.VoiceStatus()
		t.Logf("direct B ceiling_attribution: called=(provider-a=%d, provider-b=%d) err=%v status=(%q, %q, %q) spend_ms=(provider-a=%d, provider-b=%d)",
			dA, dB, dirErr, state, reason, source, dMsA, dMsB)
		if !errors.Is(dirErr, errSpeechCeiling) || dA != 0 || dB != 0 {
			t.Fatalf("direct capped provider-b control: err=%v hits=(%d, %d), want errSpeechCeiling and (0, 0)", dirErr, dA, dB)
		}
		if state != "unreachable" || !strings.Contains(reason, "ceiling") || !strings.HasPrefix(source, "provider-b") {
			t.Fatalf("direct capped provider-b control left VoiceStatus()=(%q, %q, %q), want unreachable naming ceiling on provider-b", state, reason, source)
		}
		if dMsA != 0 || dMsB != 0 {
			t.Fatalf("direct capped provider-b control metered (provider-a=%dms, provider-b=%dms), want (0, 0)", dMsA, dMsB)
		}
	})
}
