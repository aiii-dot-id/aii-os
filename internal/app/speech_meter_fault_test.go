package app

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
)

func TestAnUnreadableMonthIsRefusedUnderACeiling(t *testing.T) {
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		_, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "audio/pcm")
		_, _ = w.Write(samples(40))
	}))
	defer srv.Close()
	a := newVoiceApp(t)
	path := filepath.Join(filepath.Dir(a.cfg.SourcePath), "providers.json")
	if err := os.WriteFile(path, []byte(`{"providers":[{"name":"my-voice","url":"`+srv.URL+`","api_key":"vk-1234"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	a.cfg.Speech.TTS = TTSConfig{Provider: "my-voice", Model: "m", Voice: "v", MonthlyCharacters: 1000}

	if _, err := a.store.DB().Exec(`ALTER TABLE speech_usage RENAME TO speech_usage_gone`); err != nil {
		t.Fatal(err)
	}
	if _, err := spoken(t, a, dashboard.SpeakText{Text: "a short reply"}); err == nil || !strings.Contains(err.Error(), "cannot be read") {
		t.Fatalf("an unreadable month was taken as nothing spent: %v", err)
	}
	if n := asked.Load(); n != 0 {
		t.Fatalf("the service was asked %d times under a ceiling that could not be checked", n)
	}
	if err := a.reserveHearing(1); err != nil {
		t.Fatalf("with no listening ceiling the microphone was refused: %v", err)
	}
	a.settleHearing(1)
	a.cfg.Speech.STT.MonthlyMinutes = 10
	if err := a.reserveHearing(1); err == nil || !strings.Contains(err.Error(), "cannot be read") {
		t.Fatalf("an unreadable month was taken as nothing heard: %v", err)
	}

	a.cfg.Speech.TTS.MonthlyCharacters = 0
	if _, err := spoken(t, a, dashboard.SpeakText{Text: "a short reply"}); err != nil {
		t.Fatalf("with no ceiling an unreadable meter stopped the reply: %v", err)
	}
	if n := asked.Load(); n != 1 {
		t.Fatalf("with no ceiling the service was asked %d times, not once", n)
	}
}

func TestASpendTheMeterCouldNotRecordStaysSpent(t *testing.T) {
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		_, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "audio/pcm")
		_, _ = w.Write(samples(40))
	}))
	defer srv.Close()
	a := newVoiceApp(t)
	path := filepath.Join(filepath.Dir(a.cfg.SourcePath), "providers.json")
	if err := os.WriteFile(path, []byte(`{"providers":[{"name":"my-voice","url":"`+srv.URL+`","api_key":"vk-1234"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	a.cfg.Speech.TTS = TTSConfig{Provider: "my-voice", Model: "m", Voice: "v", MonthlyCharacters: 10}
	for _, trig := range []string{
		`CREATE TRIGGER no_speech_insert BEFORE INSERT ON speech_usage BEGIN SELECT RAISE(ABORT, 'the store refuses this write'); END`,
		`CREATE TRIGGER no_speech_update BEFORE UPDATE ON speech_usage BEGIN SELECT RAISE(ABORT, 'the store refuses this write'); END`,
	} {
		if _, err := a.store.DB().Exec(trig); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := spoken(t, a, dashboard.SpeakText{Text: "12345678"}); err != nil {
		t.Fatal(err)
	}
	if chars, _, err := a.speechSpent("tts"); err != nil || chars != 8 {
		t.Fatalf("a spoken reply whose charge was not recorded counts %d characters (%v), not 8", chars, err)
	}

	before := asked.Load()
	if _, err := spoken(t, a, dashboard.SpeakText{Text: "abc"}); err == nil || !strings.Contains(err.Error(), "ceiling for spoken replies") {
		t.Fatalf("the next admission reclaimed a spend the meter could not record: %v", err)
	}
	if asked.Load() != before {
		t.Fatal("a refused reply was still sent to the service")
	}

	for _, trig := range []string{`DROP TRIGGER no_speech_insert`, `DROP TRIGGER no_speech_update`} {
		if _, err := a.store.DB().Exec(trig); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := spoken(t, a, dashboard.SpeakText{Text: "a"}); err != nil {
		t.Fatal(err)
	}
	used, err := a.store.SpeechUsed(a.speechMonth(time.Now()))
	if err != nil || len(used) != 1 || used[0].Characters != 9 || used[0].Requests != 2 {
		t.Fatalf("the owed spend was not recorded with the next write: %+v (%v)", used, err)
	}
	a.speechReserveMu.Lock()
	owed := len(a.speechOwed)
	a.speechReserveMu.Unlock()
	if owed != 0 {
		t.Fatalf("%d owed uses remain after a write succeeded", owed)
	}
}
