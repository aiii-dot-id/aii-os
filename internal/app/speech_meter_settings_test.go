package app

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

func meterApp(t *testing.T, ceiling int) (*App, func()) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "audio/pcm")
		_, _ = w.Write(samples(40))
	}))
	t.Cleanup(srv.Close)
	a := newVoiceApp(t)
	path := filepath.Join(filepath.Dir(a.cfg.SourcePath), "providers.json")
	if err := os.WriteFile(path, []byte(`{"providers":[{"name":"my-voice","url":"`+srv.URL+`","api_key":"vk-1234"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	a.cfg.Speech.TTS = TTSConfig{Provider: "my-voice", Model: "m", Voice: "v", MonthlyCharacters: ceiling}
	for _, q := range []string{
		`CREATE TRIGGER no_speech_insert BEFORE INSERT ON speech_usage BEGIN SELECT RAISE(ABORT, 'the store refuses this write'); END`,
		`CREATE TRIGGER no_speech_update BEFORE UPDATE ON speech_usage BEGIN SELECT RAISE(ABORT, 'the store refuses this write'); END`,
	} {
		if _, err := a.store.DB().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	heal := func() {
		for _, q := range []string{`DROP TRIGGER no_speech_insert`, `DROP TRIGGER no_speech_update`} {
			if _, err := a.store.DB().Exec(q); err != nil {
				t.Fatal(err)
			}
		}
	}
	return a, heal
}

func TestSettingsShowsTheSpendAdmissionCounts(t *testing.T) {
	a, _ := meterApp(t, 10)
	if _, err := spoken(t, a, dashboard.SpeakText{Text: "12345678"}); err != nil {
		t.Fatal(err)
	}
	chars := 0
	for _, u := range a.configState().Speech.Spent {
		if u.Direction == "tts" {
			chars += u.Characters
		}
	}
	if chars != 8 {
		t.Fatalf("Settings shows %d characters spent where admission counts 8: the page would offer the whole ceiling", chars)
	}
}

func TestSettingsSaysWhenTheMonthCannotBeRead(t *testing.T) {
	a, _ := meterApp(t, 10)
	if _, err := a.store.DB().Exec(`ALTER TABLE speech_usage RENAME TO speech_usage_gone`); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(a.configState().Speech)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"spent_unreadable":true`) {
		t.Fatalf("Settings shows an unreadable month as nothing spent: %s", raw)
	}
}

func TestAFailingMeterIsLoggedOncePerChargeAndHealsWhole(t *testing.T) {
	log := logsink.CaptureForTest(t)
	a, heal := meterApp(t, 0)
	texts := []string{"a", "bb", "ccc", "dddd", "eeeee"}
	for _, s := range texts {
		if _, err := spoken(t, a, dashboard.SpeakText{Text: s}); err != nil {
			t.Fatal(err)
		}
	}
	if n := strings.Count(log.String(), "the speech meter could not record"); n != len(texts) {
		t.Fatalf("%d failed charges were logged %d times: each is to be logged once", len(texts), n)
	}
	heal()
	if _, err := spoken(t, a, dashboard.SpeakText{Text: "f"}); err != nil {
		t.Fatal(err)
	}
	used, err := a.store.SpeechUsed(a.speechMonth(time.Now()))
	if err != nil || len(used) != 1 || used[0].Characters != 16 || used[0].Requests != 6 {
		t.Fatalf("the owed spend was not recorded whole when the store healed: %+v (%v)", used, err)
	}
}

func TestSettingsCountsAChargeOnceWhileTheMeterFlushes(t *testing.T) {
	a, heal := meterApp(t, 10)
	if _, err := spoken(t, a, dashboard.SpeakText{Text: "12345678"}); err != nil {
		t.Fatal(err)
	}
	heal()
	flushed := make(chan struct{})
	speechSpendBetweenReads = func() {
		speechSpendBetweenReads = nil
		go func() { a.meterSpeech("my-voice", "tts", 0, 0); close(flushed) }()
		select {
		case <-flushed:
		case <-time.After(300 * time.Millisecond):
		}
	}
	t.Cleanup(func() { speechSpendBetweenReads = nil })
	spent, _ := a.speechSpend()
	<-flushed
	chars := 0
	for _, u := range spent {
		if u.Direction == "tts" {
			chars += u.Characters
		}
	}
	if chars != 8 {
		t.Fatalf("Settings counted %d characters while the meter flushed 8: a charge was counted in neither read, or in both", chars)
	}
	if used, err := a.store.SpeechUsed(a.speechMonth(time.Now())); err != nil || len(used) != 1 || used[0].Characters != 8 {
		t.Fatalf("the flush did not record the 8 owed characters: %+v (%v)", used, err)
	}
}
