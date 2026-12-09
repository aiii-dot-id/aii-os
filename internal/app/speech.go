package app

import (
	"context"
	"errors"
	"fmt"
	"github.com/aiii-dot-id/aii-os/internal/hold"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/speech"
)

func (a *App) resolveSpeech() (*speech.Client, error) {
	return a.resolveSpeechFor(a.configSnapshot().Speech.STT)
}

func (a *App) resolveSpeechFor(sc STTConfig) (*speech.Client, error) {
	if strings.TrimSpace(sc.Provider) == "" {
		return nil, nil
	}
	if a.engineServes(sc.Provider) {
		return nil, nil
	}
	reg, err := a.loadProviders()
	if err != nil {
		return nil, err
	}
	c, _, err := transcriberFor(sc, reg)
	return c, err
}

func transcriberFor(sc STTConfig, reg *providerRegistry) (*speech.Client, *providerEntry, error) {
	entry := entryNamed(reg, sc.Provider)
	if entry == nil {
		return nil, nil, fmt.Errorf("speech.stt.provider %q is not in providers.json (%d providers)", sc.Provider, providerCount(reg))
	}
	svc := entry.Speech.service(speech.STT)
	if svc.Uses(speech.STT, "model") && sc.Model == "" {
		return nil, nil, fmt.Errorf("speech.stt.model is empty — %s needs a transcription model", entry.Name)
	}
	return speech.New(speech.Config{
		Endpoint: entry.URL,
		Model:    sc.Model,
		APIKey:   speechKey(*entry, speech.STT, "", sc.APIKeyEnv),
		Language: sc.Language,
		Timeout:  time.Duration(sc.TimeoutSeconds) * time.Second,
		Service:  svc,
	}), entry, nil
}

func speechKey(e providerEntry, dir speech.Direction, typed, blockEnv string) string {
	if svc := e.Speech.service(dir); svc != nil && svc.Base != "" {
		e.URL = svc.Base
	}
	return providerAPIKey(e, typed, blockEnv)
}

func (a *App) resolveTTS() (*speech.Synthesizer, error) {
	tc := a.configSnapshot().Speech.TTS
	if strings.TrimSpace(tc.Provider) == "" {
		return nil, nil
	}
	if a.engineServes(tc.Provider) {
		return nil, nil
	}
	reg, err := a.loadProviders()
	if err != nil {
		return nil, err
	}
	s, _, err := synthesizerFor(tc, reg)
	return s, err
}

func synthesizerFor(tc TTSConfig, reg *providerRegistry) (*speech.Synthesizer, *providerEntry, error) {
	entry := entryNamed(reg, tc.Provider)
	if entry == nil {
		return nil, nil, fmt.Errorf("speech.tts.provider %q is not in providers.json (%d providers)", tc.Provider, providerCount(reg))
	}
	s, err := synthesizerForEntry(tc, entry, "")
	return s, entry, err
}

func speechEntryNamed(reg *providerRegistry, name string) *providerEntry {
	if e := entryNamed(reg, name); e != nil {
		return e
	}
	for _, s := range embeddedRegistry().Providers {
		if s.Name == name && s.Speech != nil {
			shipped := s
			return &shipped
		}
	}
	return nil
}

func synthesizerForEntry(tc TTSConfig, entry *providerEntry, typedKey string) (*speech.Synthesizer, error) {
	svc := entry.Speech.service(speech.TTS)
	if svc.Uses(speech.TTS, "model") && tc.Model == "" {
		return nil, fmt.Errorf("speech.tts.model is empty — %s needs a model name", entry.Name)
	}
	if svc.Uses(speech.TTS, "voice") && tc.Voice == "" {
		return nil, fmt.Errorf("speech.tts.voice is empty — %s needs a voice", entry.Name)
	}
	maxChars := 0
	if o := entry.Speech.offer(speech.TTS); o != nil {
		maxChars = o.MaxChars
	}
	return speech.NewSynthesizer(speech.SynthConfig{
		Endpoint: entry.URL,
		Model:    tc.Model,
		Voice:    tc.Voice,
		APIKey:   speechKey(*entry, speech.TTS, typedKey, tc.APIKeyEnv),
		MaxChars: maxChars,
		Timeout:  time.Duration(tc.TimeoutSeconds) * time.Second,
		Service:  svc,
	}), nil
}

func providerCount(reg *providerRegistry) int {
	if reg == nil {
		return 0
	}
	return len(reg.Providers)
}

func entryNamed(reg *providerRegistry, name string) *providerEntry {
	if reg == nil {
		return nil
	}
	for i := range reg.Providers {
		if reg.Providers[i].Name == name {
			return &reg.Providers[i]
		}
	}
	return nil
}

var checkSilence = make([]byte, 16000)

func (a *App) engineServes(provider string) bool {
	if strings.TrimSpace(provider) == "" {
		return false
	}
	return a.speechEngineFor(provider) != nil
}

func (a *App) engineInstalled(provider string) bool {
	if a.engineServes(provider) {
		return true
	}
	id := strings.TrimSpace(provider)
	if id == "" {
		return false
	}
	for _, v := range a.pluginFacility().Snapshot().Instances {
		if v.ID == id && v.Wanted && v.Family == "voice_interface" {
			return true
		}
	}
	return false
}

type speechProbeResult struct {
	checked bool
	gen     uint64
}

func (a *App) checkSpeech(cfg *Config, reg *providerRegistry, input, output bool) error {
	_, err := a.probeSpeech(cfg, reg, input, output)
	return err
}

func (a *App) probeSpeech(cfg *Config, reg *providerRegistry, input, output bool) (speechProbeResult, error) {
	ctx := a.lifetime()
	var probe speechProbeResult
	if input && strings.TrimSpace(cfg.Speech.STT.Provider) != "" && !a.engineInstalled(cfg.Speech.STT.Provider) {
		c, entry, err := transcriberFor(cfg.Speech.STT, reg)
		if err != nil {
			return probe, fmt.Errorf("voice input refused: %w", err)
		}
		genBefore := a.speechTrouble.generation()
		cctx, cancel := context.WithTimeout(ctx, checkTimeout(cfg.Speech.STT.TimeoutSeconds, cfg.LLM.ProbeTimeoutSeconds))
		_, err = c.Transcribe(cctx, checkSilence, 16000, 1)
		cancel()
		if err != nil {
			return probe, fmt.Errorf("voice input refused: %s", checkRefusal(cfg.Speech.STT.Provider, "did not transcribe a moment of silence",
				speechKey(*entry, speech.STT, "", cfg.Speech.STT.APIKeyEnv) == "", err))
		}

		a.meterSpeech(cfg.Speech.STT.Provider, "stt", 0, audioDuration(len(checkSilence), 16000, 1))
		probe = speechProbeResult{checked: true, gen: genBefore}
	}
	if output && strings.TrimSpace(cfg.Speech.TTS.Provider) != "" && !a.engineInstalled(cfg.Speech.TTS.Provider) {
		s, entry, err := synthesizerFor(cfg.Speech.TTS, reg)
		if err != nil {
			return speechProbeResult{}, fmt.Errorf("voice replies refused: %w", err)
		}
		cctx, cancel := context.WithTimeout(ctx, checkTimeout(cfg.Speech.TTS.TimeoutSeconds, cfg.LLM.ProbeTimeoutSeconds))

		err = s.Synthesize(cctx, "Ready.", func(speech.Audio) error { return nil })
		cancel()
		if err != nil {
			return speechProbeResult{}, fmt.Errorf("voice replies refused: %s", checkRefusal(cfg.Speech.TTS.Provider, "did not speak one word",
				speechKey(*entry, speech.TTS, "", cfg.Speech.TTS.APIKeyEnv) == "", err))
		}
		a.meterSpeech(cfg.Speech.TTS.Provider, "tts", len("Ready."), 0)
	}
	return probe, nil
}

func audioDuration(bytes, rate, channels int) time.Duration {
	if rate <= 0 || channels <= 0 {
		return 0
	}
	return time.Duration(float64(bytes) / float64(2*rate*channels) * float64(time.Second))
}

func checkRefusal(service, failed string, keyless bool, err error) string {
	var r *speech.Refusal
	if keyless && errors.As(err, &r) && (r.Status == http.StatusUnauthorized || r.Status == http.StatusForbidden) {
		return fmt.Sprintf("no API key is stored for %s — enter one in Settings → Speech (%s said: %s)", service, service, r.Said)
	}
	return fmt.Sprintf("%s %s: %v", service, failed, err)
}

func keyed(e providerEntry) bool {
	return e.APIKey != "" || (e.APIKeyEnv != "" && os.Getenv(e.APIKeyEnv) != "")
}

func speechState(c Config, reg *providerRegistry, regErr error, engines []dashboard.SpeechService) dashboard.SpeechConfigState {
	sc, tc := c.Speech.STT, c.Speech.TTS
	st := dashboard.SpeechConfigState{
		STT:             dashboard.SpeechInputState{Provider: sc.Provider, Model: sc.Model, Language: sc.Language, MonthlyMinutes: sc.MonthlyMinutes},
		TTS:             dashboard.SpeechOutputState{Provider: tc.Provider, Model: tc.Model, Voice: tc.Voice, MonthlyCharacters: tc.MonthlyCharacters},
		OpenWaitSeconds: int(c.Speech.openWait() / time.Second),
	}
	heard := c.Speech.HeardHistory.limits()
	st.HeardHistory = dashboard.HeardHistoryState{Capacity: heard.Capacity, RetentionSeconds: int(heard.Retention / time.Second), TextBytes: heard.TextBytes, PageRows: heard.PageRows}

	st.Services = append([]dashboard.SpeechService(nil), engines...)

	st.Services = append(st.Services, speechServices(reg)...)

	sttPlugin, sttServes, sttDefault := speechEngineServes(sc.Provider, engines)
	if sttServes {
		st.STT.Provider, st.STT.Plugin, st.STT.Default = sttPlugin, true, sttDefault
	}
	ttsPlugin, ttsServes, ttsDefault := speechEngineServes(tc.Provider, engines)
	if ttsServes {
		st.TTS.Provider, st.TTS.Plugin, st.TTS.Default = ttsPlugin, true, ttsDefault
	}
	if sttServes && ttsServes {
		return st
	}

	inputSet := !sttServes && strings.TrimSpace(sc.Provider) != ""
	outputSet := !ttsServes && strings.TrimSpace(tc.Provider) != ""
	if regErr != nil {
		if inputSet {
			st.STT.Error = regErr.Error()
		}
		if outputSet {
			st.TTS.Error = regErr.Error()
		}
		return st
	}
	if inputSet {
		if cl, entry, err := transcriberFor(sc, reg); err != nil {
			st.STT.Error = err.Error()
		} else {
			st.STT.Endpoint = cl.Endpoint()
			st.STT.APIKeyMasked = maskKey(speechKey(*entry, speech.STT, "", sc.APIKeyEnv))
		}
	}
	if outputSet {
		if s, entry, err := synthesizerFor(tc, reg); err != nil {
			st.TTS.Error = err.Error()
		} else {
			st.TTS.Endpoint = s.Endpoint()
			st.TTS.APIKeyMasked = maskKey(speechKey(*entry, speech.TTS, "", tc.APIKeyEnv))
		}
	}
	return st
}

func speechServices(reg *providerRegistry) []dashboard.SpeechService {
	if reg == nil {
		return nil
	}
	var out []dashboard.SpeechService
	shipped := map[string]bool{}
	for _, e := range embeddedRegistry().Providers {
		if e.Speech == nil {
			continue
		}
		shipped[e.Name] = true
		svc := dashboard.SpeechService{Name: e.Name, Endpoint: e.URL, APIKeyEnv: e.APIKeyEnv, Speech: speechInfo(e), Chats: chatProvider(e)}
		if own := entryNamed(reg, e.Name); own != nil {
			svc.Added, svc.HasKey, svc.Endpoint = true, keyed(*own), own.URL
			if own.APIKeyEnv != "" {
				svc.APIKeyEnv = own.APIKeyEnv
			}
			if own.Speech != nil {
				svc.Speech = speechInfo(*own)
			}
		}
		out = append(out, svc)
	}
	for _, e := range reg.Providers {
		if e.Speech == nil || shipped[e.Name] {
			continue
		}
		out = append(out, dashboard.SpeechService{Name: e.Name, Endpoint: e.URL, APIKeyEnv: e.APIKeyEnv, Speech: speechInfo(e),
			Added: true, HasKey: keyed(e), Chats: chatProvider(e), Custom: !chatProvider(e)})
	}
	return out
}

func (a *App) VoiceStatus() (state, reason, source string) {
	if why, inSafe := a.SafeMode(); inSafe {
		return "safe", why, ""
	}
	sc := a.configSnapshot().Speech.STT
	chosen := strings.TrimSpace(sc.Provider)

	if id := activeVoicePlugin(a, sc.Provider); id != "" {
		return "plugin", "", id
	}
	if chosen == "" {
		return "setup", "", ""
	}
	c, err := a.resolveSpeechFor(sc)
	if err != nil {
		return "unreachable", err.Error(), sc.Provider
	}
	if c == nil {
		return "setup", "", ""
	}
	source = sc.Provider
	if c.Model() != "" {
		source += " · " + c.Model()
	}
	now := voiceNow()
	if why := a.speechTrouble.currentAt(sc, now, a.speechMonth(now)); why != "" {
		return "unreachable", why, source
	}
	return "cloud", "", source
}

func defaultActiveVoicePlugin(a *App, provider string) string {
	if p := a.speechEngineFor(provider); p != nil {
		return p.ID
	}
	return ""
}

func defaultPushVoiceStatus(a *App) {
	if a.dashboard != nil {
		a.dashboard.BroadcastStatus()
	}
}

const speechTroubleCooldown = 30 * time.Second

type speechTrouble struct {
	mu      sync.Mutex
	under   STTConfig
	reason  string
	period  string
	highAt  time.Time
	until   time.Time
	gen     uint64
	timer   *time.Timer
	stopped bool
}

func (t *speechTrouble) advanceHighAtLocked(at time.Time) {
	if !at.IsZero() && (t.highAt.IsZero() || at.After(t.highAt)) {
		t.highAt = at
	}
}

func (t *speechTrouble) expiredLocked(now time.Time, month string) bool {
	if t.reason == "" {
		return false
	}
	if t.period != "" {
		return month != t.period
	}
	return !t.until.IsZero() && !now.Before(t.until)
}

func (t *speechTrouble) stopTimerLocked() {
	if t.timer != nil {
		t.timer.Stop()
		t.timer = nil
	}
}

func (t *speechTrouble) clearLocked() {
	t.stopTimerLocked()
	t.gen++
	t.reason = ""
	t.period = ""
	t.until = time.Time{}
}

func (t *speechTrouble) note(under STTConfig, err error) {
	now := voiceNow()
	t.set(under, err.Error(), "", "", now, now.Add(speechTroubleCooldown), 0, nil)
}

func (t *speechTrouble) set(under STTConfig, reason, period, curMonth string, at, until time.Time, delay time.Duration, onExpire func(uint64)) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.highAt.IsZero() && at.Before(t.highAt) {
		return false
	}
	if t.reason != "" && t.under == under && t.period != "" && period == "" && curMonth == t.period {
		return false
	}
	t.stopTimerLocked()
	t.gen++
	t.under = under
	t.reason = reason
	t.period = period
	t.advanceHighAtLocked(at)
	t.until = until
	if onExpire != nil && delay > 0 && !t.stopped {
		gen := t.gen
		t.timer = speechTroubleAfter(delay, func() { onExpire(gen) })
	}
	return true
}

func (t *speechTrouble) clearPeriod(under STTConfig, at time.Time, period string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.reason == "" || t.under != under || t.period != period {
		return false
	}
	if !t.highAt.IsZero() && at.Before(t.highAt) {
		return false
	}
	t.clearLocked()
	t.advanceHighAtLocked(at)
	return true
}

func (t *speechTrouble) generation() uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.gen
}

func (t *speechTrouble) clearForGen(under STTConfig, gen uint64, at time.Time, month string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.reason == "" || t.under != under || t.gen != gen {
		return false
	}
	if !t.highAt.IsZero() && at.Before(t.highAt) {
		return false
	}
	if t.period != "" && month == t.period {
		return false
	}
	t.clearLocked()
	t.advanceHighAtLocked(at)
	return true
}

func (t *speechTrouble) stop() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.stopped = true
	t.stopTimerLocked()
	t.gen++
}

func (t *speechTrouble) currentAt(under STTConfig, now time.Time, month string) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.reason == "" || t.under != under || t.expiredLocked(now, month) {
		return ""
	}
	return t.reason
}

func (t *speechTrouble) expire(gen uint64, now time.Time, month string, nextReset time.Time, onExpire func(uint64)) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.stopped || t.gen != gen || t.reason == "" {
		return false
	}
	if t.expiredLocked(now, month) {
		t.clearLocked()
		t.advanceHighAtLocked(now)
		return true
	}
	var rem time.Duration
	if t.period != "" {
		rem = nextReset.Sub(now)
	} else {
		rem = t.until.Sub(now)
	}
	if rem > 0 && onExpire != nil {
		t.stopTimerLocked()
		t.timer = speechTroubleAfter(rem, func() { onExpire(gen) })
	}
	return false
}

func (a *App) clearSpeechTroubleLocked(sc STTConfig, gen uint64) bool {
	if a.cfg == nil || a.cfg.Speech.STT != sc {
		return false
	}
	now := voiceNow()
	month := now.In(speechZoneFor(a.cfg.Timezone)).Format("2006-01")
	return a.speechTrouble.clearForGen(sc, gen, now, month)
}

func (a *App) clearSpeechTroubleForGen(sc STTConfig, gen uint64) bool {
	now := voiceNow()
	a.cfgMu.RLock()
	defer a.cfgMu.RUnlock()
	if a.cfg == nil || a.cfg.Speech.STT != sc {
		return false
	}
	month := now.In(speechZoneFor(a.cfg.Timezone)).Format("2006-01")
	return a.speechTrouble.clearForGen(sc, gen, now, month)
}

func (a *App) noteSpeechTrouble(sc STTConfig, err error) bool {
	now := voiceNow()
	var re *speechReserveError
	exhausted := errors.As(err, &re) && re.exhausted

	a.cfgMu.RLock()
	defer a.cfgMu.RUnlock()
	if a.cfg == nil || a.cfg.Speech.STT != sc {
		return false
	}
	curMonth := now.In(speechZoneFor(a.cfg.Timezone)).Format("2006-01")
	if exhausted {
		if curMonth != re.period {
			return a.speechTrouble.clearPeriod(sc, now, re.period)
		}
		delay := re.resets.Sub(now)
		if delay <= 0 {
			return a.speechTrouble.clearPeriod(sc, now, re.period)
		}
		return a.speechTrouble.set(sc, err.Error(), re.period, curMonth, now, re.resets, delay, a.expireSpeechTrouble)
	}
	until := now.Add(speechTroubleCooldown)
	return a.speechTrouble.set(sc, err.Error(), "", curMonth, now, until, speechTroubleCooldown, a.expireSpeechTrouble)
}

func (a *App) expireSpeechTrouble(gen uint64) {
	a.bgMu.Lock()
	if a.stopping {
		a.bgMu.Unlock()
		return
	}
	a.bgWG.Add(1)
	a.bgMu.Unlock()
	defer a.bgWG.Done()

	now := voiceNow()
	month, resets := a.speechPeriod(now)
	if a.speechTrouble.expire(gen, now, month, resets, a.expireSpeechTrouble) {
		pushVoiceStatus(a)
	}
}

func (a *App) VoiceConfigured() bool {

	if _, inSafe := a.SafeMode(); inSafe {
		return false
	}
	c, err := a.resolveSpeech()
	return err == nil && c != nil
}

func (a *App) HearUtterance(ctx context.Context, pcm []byte, sampleRate, channels int, answer bool) error {

	if h, held := a.Hold(); held && h.Waiting {
		return fmt.Errorf("nothing heard is recorded %s (%s)", hold.While, h.Reason)
	} else if held {
		return fmt.Errorf("this identity is in SAFE; nothing heard is recorded while it holds (%s)", h.Reason)
	}
	sc := a.configSnapshot().Speech.STT
	if hearUtteranceAfterSTTSnapshot != nil {
		hearUtteranceAfterSTTSnapshot()
	}
	client, err := a.resolveSpeechFor(sc)
	if err != nil {
		return err
	}
	if client == nil {
		return fmt.Errorf("no speech endpoint is configured — set speech.stt.provider and speech.stt.model")
	}

	heard := audioDuration(len(pcm), sampleRate, channels)
	if err := a.reserveHearingFor(sc.MonthlyMinutes, heard); err != nil {
		if a.noteSpeechTrouble(sc, err) {
			pushVoiceStatus(a)
		}
		return err
	}
	settled := false
	defer func() {
		if !settled {
			a.settleHearing(heard)
		}
	}()
	genBefore := a.speechTrouble.generation()
	res, err := client.Transcribe(ctx, pcm, sampleRate, channels)
	if err != nil {

		if a.noteSpeechTrouble(sc, err) {
			pushVoiceStatus(a)
		}
		return err
	}
	a.meterAndSettleHearing(sc.Provider, heard)
	settled = true
	if a.clearSpeechTroubleForGen(sc, genBefore) {
		pushVoiceStatus(a)
	}
	if strings.TrimSpace(res.Text) == "" {

		logsink.Info("voice.decision", "%d bytes of audio transcribed to nothing", len(pcm))
		return nil
	}

	if answer {

		a.fanVoiceEvent(dashboard.VoiceEvent{Type: "transcript_final", Final: true, Operator: true, Text: strings.TrimSpace(res.Text)})
	}

	listen, _, _ := a.voiceMode()
	return a.observeVoice(ctx, heardUtterance{

		Source:   "speech endpoint " + client.Model(),
		Text:     res.Text,
		Answer:   answer && listen != listenMeeting,
		Operator: true,
	})
}
