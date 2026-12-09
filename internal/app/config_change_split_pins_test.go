package app

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

var settingsDoorKeys = []string{
	"agency.prefer_local_for_roles",
	"certificate.direct_addresses",
	"certificate.prepare",
	"certificate.prepare_certificate",
	"certificate.relay_answer_seconds",
	"certificate.relay_attach_burst",
	"certificate.relay_attaches_per_second",
	"certificate.relay_backoff_base_ms",
	"certificate.relay_backoff_max_ms",
	"certificate.relay_carried_max",
	"certificate.relay_endpoint",
	"certificate.relay_ping_seconds",
	"certificate.route_mode",
	"contacts",
	"dashboard.access_code_seconds",
	"dashboard.carried_idle_seconds",
	"dashboard.channel_queue_bytes",
	"dashboard.channels",
	"dashboard.channel_sessions",
	"dashboard.channel_stall_ms",
	"dashboard.direct_ready_allowance_ms",
	"dashboard.direct_wait_ms",
	"dashboard.expert",
	"dashboard.host",
	"dashboard.ice_servers",
	"dashboard.notices_off_dashboard",
	"dashboard.page_tickets",
	"dashboard.page_ticket_seconds",
	"dashboard.port",
	"dashboard.port_search_span",
	"dashboard.record.first_view_bytes",
	"dashboard.record.page_rows",
	"dashboard.refusal_lines_per_minute",
	"dashboard.refused_pauses",
	"dashboard.sent_requests.kept",
	"dashboard.sent_requests.max_bytes",
	"dashboard.start_wait_seconds",
	"dashboard.stranger_body_seconds",
	"dashboard.tls",
	"dashboard.unsigned_request_burst",
	"dashboard.unsigned_requests_per_second",
	"genesis.bootstrap_url",
	"genesis.fetch_attempts",
	"genesis.fetch_timeout_ms",
	"genesis.firewall_url",
	"genesis.ring5_retry_seconds",
	"genesis.server_url",
	"identity.db_format",
	"identity.db_learn_dictionary",
	"identity.db_optimize_levels",
	"llm.failover",
	"llm.model",
	"llm.model_list_cache_seconds",
	"llm.model_list_timeout_seconds",
	"llm.probe_timeout_seconds",
	"llm.provider",
	"llm.refused_retry_max_seconds",
	"llm.retries",
	"llm.retry_backoff_ms",
	"llm.timeout_seconds",
	"logs.compress_days",
	"logs.dir",
	"logs.max_backups",
	"logs.max_bytes",
	"logs.max_days",
	"logs.max_total_bytes",
	"maintenance.backup_keep",
	"maintenance.enabled",
	"maintenance.on_demand_spacing_seconds",
	"maintenance.restore_upload_idle_seconds",
	"memory.meaning_source",
	"overrides",
	"overrides_digest",
	"plugins.autoload",
	"plugins.catalog_refresh_minutes",
	"plugins.catalog_url",
	"plugins.runtime.hardware_query_ms",
	"plugins.runtime.max_compressed_bytes",
	"plugins.runtime.max_depth",
	"plugins.runtime.max_file_bytes",
	"plugins.runtime.max_files",
	"plugins.runtime.max_installed_bytes",
	"plugins.runtime.roots_kept",
	"prompt.max_tokens",
	"prompt.max_tool_result_chars",
	"prompt.pulse_interval_seconds",
	"prompt.recent_turns",
	"speech.heard_history.capacity",
	"speech.heard_history.page_rows",
	"speech.heard_history.retention_seconds",
	"speech.heard_history.text_bytes",
	"speech.mode",
	"speech.open_wait_seconds",
	"speech.operator_speakers",
	"speech.speakers",
	"speech.stt.language",
	"speech.stt.model",
	"speech.stt.monthly_minutes",
	"speech.stt.provider",
	"speech.tts.model",
	"speech.tts.monthly_characters",
	"speech.tts.provider",
	"speech.tts.voice",
	"timezone",
	"tools.shell_windows_utf8",
	"updates.automatic",
	"witness.ask_again_seconds",
	"witness.interval_events",
	"witness.platform_pubkey_path",
	"witness.request_bytes_max",
	"witness.tls_spki_sha256",
	"witness.url",
}

func TestNoSettingsDoorKeyIsTakenByAnEarlierHandler(t *testing.T) {
	if len(settingsDoorKeys) != 112 {
		t.Fatalf("rig: the inventory holds %d keys, want 112", len(settingsDoorKeys))
	}
	seen := make(map[string]bool, len(settingsDoorKeys))
	never := func(string, any) (int, error) {
		t.Fatal("the rhythm's table read a value for a key it does not hold")
		return 0, nil
	}
	for _, key := range settingsDoorKeys {
		if seen[key] {
			t.Fatalf("rig: duplicate key %s in settingsDoorKeys", key)
		}
		seen[key] = true
		if strings.HasPrefix(key, "plugins.settings.") || strings.HasPrefix(key, "plugins.grants.") {
			t.Errorf("%s is taken by a plugin prefix before the switch", key)
		}
		var c Config
		if handled, err := applyCognitionChange(&c, key, nil, never); handled {
			t.Errorf("%s is taken by the rhythm's table before the switch (err %v)", key, err)
		}
	}
}

func TestTheSettingsDoorsFieldChecksRefuseInTheirOrder(t *testing.T) {
	failing := map[string]map[string]any{
		"route":     {"certificate.route_mode": "no-such-route"},
		"logs":      {"logs.max_bytes": float64(8 << 20), "logs.max_total_bytes": float64(2 << 20)},
		"cognition": {"agency.rhythm_seconds": float64(600), "cognition.consolidate_spacing_seconds": float64(300)},
		"relay":     {"certificate.relay_backoff_base_ms": float64(60000), "certificate.relay_backoff_max_ms": float64(1000)},
		"notices":   {"dashboard.notices_off_dashboard": true},
		"failover": {"llm.failover": []any{
			map[string]any{"provider": "p", "model": "m"},
			map[string]any{"provider": "p", "model": "m"},
		}},
	}

	names := map[string]string{
		"route":     "certificate.route_mode",
		"logs":      "logs.max_total_bytes must be",
		"cognition": "is not longer than agency.rhythm_seconds",
		"relay":     "the first wait cannot be longer than the longest",
		"notices":   "dashboard.notices_off_dashboard: mark a contact line",
		"failover":  "named twice",
	}
	order := []string{"route", "logs", "cognition", "relay", "notices", "failover"}
	refusal := map[string]string{}
	for _, check := range order {
		a := newDefaultedDoorApp(t)
		_, err := a.applyConfigChangeWith(failing[check], func(*Config) (bool, error) {
			t.Fatalf("%s: a change that fails its check reached the save step", check)
			return false, nil
		})
		if err == nil {
			t.Fatalf("rig: the %s change alone was not refused", check)
		}
		refusal[check] = err.Error()
		if !strings.Contains(refusal[check], names[check]) {
			t.Fatalf("rig: the %s change alone was refused by something else: %q", check, refusal[check])
		}
	}
	for i := 0; i+1 < len(order); i++ {
		first, second := order[i], order[i+1]
		both := map[string]any{}
		for k, v := range failing[first] {
			both[k] = v
		}
		for k, v := range failing[second] {
			both[k] = v
		}
		a := newDefaultedDoorApp(t)
		_, err := a.applyConfigChangeWith(both, func(*Config) (bool, error) {
			t.Fatalf("%s with %s reached the save step", first, second)
			return false, nil
		})
		if err == nil || err.Error() != refusal[first] {
			t.Errorf("a change failing %s and %s was refused with %v, want the %s refusal %q", first, second, err, first, refusal[first])
		}
	}
}

func newDefaultedDoorApp(t *testing.T) *App {
	t.Helper()
	a := newVoiceApp(t)
	a.cfgMu.Lock()
	applyDefaults(a.cfg)
	a.cfgMu.Unlock()
	return a
}

func TestARefusedTurnLeavesTheSettingsDoorBeforeItsCommit(t *testing.T) {
	a := newSwapDoorApp(t)
	a.bgCtx = nil
	steps := countDoorSteps(t)
	before := a.configSnapshot()
	_, err := a.applyConfigChangeWith(map[string]any{"llm.timeout_seconds": float64(7)}, func(*Config) (bool, error) {
		t.Fatal("a change whose turn could not be held reached the save step")
		return false, nil
	})
	want := "substrate change refused: application lifecycle is unavailable"
	if err == nil || err.Error() != want {
		t.Fatalf("refused with %v, want %q", err, want)
	}
	if *steps != 0 {
		t.Errorf("the published seam was reached %d time(s) on a refused turn", *steps)
	}
	if after := a.configSnapshot(); after.LLM.TimeoutSeconds != before.LLM.TimeoutSeconds {
		t.Errorf("the live timeout moved from %d to %d on a refused turn", before.LLM.TimeoutSeconds, after.LLM.TimeoutSeconds)
	}
}

func TestUnchangedC11TransportSettingDoesNotRequireTurn(t *testing.T) {
	a := newSwapDoorAppWithLLM(t, LLMConfig{
		TimeoutSeconds: 3,
		Retries:        2,
		RetryBackoffMS: 700,
	})
	a.bgCtx = nil

	unchangedCases := []struct {
		name    string
		changes map[string]any
	}{
		{"timeout_seconds", map[string]any{"llm.timeout_seconds": float64(3)}},
		{"retries", map[string]any{"llm.retries": float64(2)}},
		{"retry_backoff_ms", map[string]any{"llm.retry_backoff_ms": float64(700)}},
		{"all_three", map[string]any{
			"llm.timeout_seconds":  float64(3),
			"llm.retries":          float64(2),
			"llm.retry_backoff_ms": float64(700),
		}},
	}
	for _, tc := range unchangedCases {
		t.Run("unchanged_"+tc.name, func(t *testing.T) {
			saves := 0
			st, err := a.applyConfigChangeWith(tc.changes, func(*Config) (bool, error) {
				saves++
				return true, nil
			})
			if err != nil {
				t.Fatalf("unchanged %s refused (llmChanged set unconditionally?): %v", tc.name, err)
			}
			if saves != 1 {
				t.Errorf("unchanged %s: save step ran %d time(s), want 1", tc.name, saves)
			}
			if st == nil {
				t.Fatalf("unchanged %s: nil state returned", tc.name)
			}
			if len(st.RestartRequired) != 0 {
				t.Errorf("unchanged %s: unexpected restart required %v", tc.name, st.RestartRequired)
			}
			if st.LLM.Answered {
				t.Errorf("unchanged %s: st.LLM.Answered = true, want false", tc.name)
			}
		})
	}

	differingCases := []struct {
		name    string
		changes map[string]any
	}{
		{"timeout_seconds", map[string]any{"llm.timeout_seconds": float64(7)}},
		{"retries", map[string]any{"llm.retries": float64(4)}},
		{"retry_backoff_ms", map[string]any{"llm.retry_backoff_ms": float64(800)}},
	}
	wantRefusal := "substrate change refused: application lifecycle is unavailable"
	for _, tc := range differingCases {
		t.Run("differing_"+tc.name, func(t *testing.T) {
			_, err := a.applyConfigChangeWith(tc.changes, func(*Config) (bool, error) {
				t.Fatalf("differing %s reached save step without a lifecycle", tc.name)
				return false, nil
			})
			if err == nil || err.Error() != wantRefusal {
				t.Fatalf("differing %s: got %v, want %q", tc.name, err, wantRefusal)
			}
		})
	}

	t.Run("nil_clears_explicit_timeout", func(t *testing.T) {
		b := newSwapDoorAppWithLLM(t, LLMConfig{TimeoutSeconds: 3, Retries: 2, RetryBackoffMS: 700})
		var saved *Config
		if _, err := b.applyConfigChangeWith(map[string]any{"llm.timeout_seconds": nil}, func(c *Config) (bool, error) {
			cp := *c
			saved = &cp
			return true, nil
		}); err != nil {
			t.Fatalf("llm.timeout_seconds = nil refused: %v", err)
		}
		if saved == nil || saved.LLM.TimeoutSeconds != 0 {
			t.Errorf("llm.timeout_seconds = nil saved %+v, want TimeoutSeconds 0", saved)
		}
	})
}

func newSwapDoorApp(t *testing.T) *App {
	t.Helper()
	return newSwapDoorAppWithLLM(t, LLMConfig{TimeoutSeconds: 3, Retries: -1})
}

func newSwapDoorAppWithLLM(t *testing.T, llmCfg LLMConfig) *App {
	t.Helper()
	dir := t.TempDir()
	entry := providerEntry{Name: "Door Pin", APIType: "openai", URL: "http://door.invalid", APIKey: "fixture", DefaultModel: "m1", Default: true, ContextLength: 64000, MaxOutputTokens: 512}
	writeTestProviders(t, dir, entry)
	cfg := defaultConfig()
	llmCfg.Provider = entry.Name
	llmCfg.Model = entry.DefaultModel
	cfg.LLM = llmCfg
	cfg.SourcePath = filepath.Join(dir, "config.json")
	if _, err := saveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadConfig(cfg.SourcePath)
	if err != nil {
		t.Fatal(err)
	}
	a := New(loaded)
	t.Cleanup(a.bgCancel)
	cc, _, err := a.resolveLLM()
	if err != nil {
		t.Fatal(err)
	}
	a.llmSwap = newSwappableLLM(a.newLLMClient(cc, 32000))
	return a
}

func countDoorSteps(t *testing.T) *int {
	t.Helper()
	steps := new(int)
	was := doorStep
	doorStep = func(string) { *steps++ }
	t.Cleanup(func() { doorStep = was })
	return steps
}

func TestARefusedAllowanceReleasesTheTurnOnceAndPublishesNothing(t *testing.T) {
	a := newSwapDoorApp(t)
	a.store = newAdmissionStore(t, t.TempDir())
	if _, err := a.store.DB().Exec(`CREATE TRIGGER refuse_allowance BEFORE INSERT ON runtime_meta WHEN NEW.key = 'witness.request_bytes_max'
		BEGIN SELECT RAISE(ABORT, 'the test refuses the allowance'); END`); err != nil {
		t.Fatal(err)
	}
	var doorReleases atomic.Int32
	a.turnAfterHandoff = func() { doorReleases.Add(1) }
	steps := countDoorSteps(t)
	before := doorFlatten(t, a.configSnapshot())
	saved := 0
	done := make(chan error, 1)
	go func() {
		_, err := a.applyConfigChangeWith(map[string]any{"llm.timeout_seconds": float64(7), "witness.request_bytes_max": float64(200000)}, func(*Config) (bool, error) {
			saved++
			return true, nil
		})
		done <- err
	}()
	var err error
	select {
	case err = <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the door did not return: a turn given back twice blocks on its token")
	}
	if err == nil || !strings.HasPrefix(err.Error(), "witness.request_bytes_max: ") || !strings.HasSuffix(err.Error(), "; nothing in this change was saved") {
		t.Fatalf("refused with %v, want the allowance's own refusal", err)
	}
	if saved != 0 {
		t.Errorf("the save step ran %d time(s) with the allowance refused", saved)
	}
	if *steps != 0 {
		t.Errorf("the published seam was reached %d time(s) with the allowance refused", *steps)
	}
	if diff := doorChanged(before, doorFlatten(t, a.configSnapshot())); len(diff) > 0 {
		t.Errorf("the configuration in force moved with the allowance refused: %v", diff)
	}
	if got := doorReleases.Load(); got != 1 {
		t.Fatalf("turnAfterHandoff fired %d time(s) during the refused allowance, want 1 (door must acquire and release the turn once)", got)
	}
	a.turnAfterHandoff = nil
	if n := len(a.turnGate); n != 1 {
		t.Fatalf("the turn's token is held %d time(s) after the refusal, want it given back once", 1-n)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := a.acquireTurn(ctx); err != nil {
		t.Fatalf("the turn could not be taken after the refusal: %v", err)
	}
	a.releaseTurn()
}

func TestACanceledTurnRefusesBeforeWritingAllowance(t *testing.T) {
	a := newSwapDoorApp(t)
	a.store = newAdmissionStore(t, t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	a.bgCtx = ctx

	var doorReleases atomic.Int32
	a.turnAfterHandoff = func() { doorReleases.Add(1) }
	steps := countDoorSteps(t)
	before := doorFlatten(t, a.configSnapshot())
	saved := 0

	st, err := a.applyConfigChangeWith(map[string]any{
		"llm.timeout_seconds":       float64(7),
		"witness.request_bytes_max": float64(200000),
	}, func(*Config) (bool, error) {
		saved++
		return true, nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled lifecycle returned %v, want context.Canceled", err)
	}
	if st != nil {
		t.Errorf("canceled lifecycle returned state %+v, want nil", st)
	}
	if saved != 0 {
		t.Errorf("save step ran %d time(s) on canceled turn, want 0", saved)
	}
	if *steps != 0 {
		t.Errorf("published seam ran %d time(s) on canceled turn, want 0", *steps)
	}
	if got := doorReleases.Load(); got != 0 {
		t.Errorf("turnAfterHandoff fired %d time(s) on canceled turn, want 0", got)
	}
	if diff := doorChanged(before, doorFlatten(t, a.configSnapshot())); len(diff) > 0 {
		t.Errorf("live config moved on canceled turn: %v", diff)
	}
	var rows int
	if qerr := a.store.DB().QueryRow(`SELECT COUNT(*) FROM runtime_meta WHERE key = 'witness.request_bytes_max'`).Scan(&rows); qerr != nil {
		t.Fatalf("query runtime_meta: %v", qerr)
	}
	if rows != 0 {
		t.Errorf("runtime_meta gained %d row(s) for witness.request_bytes_max despite canceled turn", rows)
	}
	if got := a.configState().Witness.RequestBytesMax; got != 0 {
		t.Errorf("configState Witness.RequestBytesMax = %d, want 0", got)
	}
}

func TestFailoverGenerationAdvancesBeforePublishedDoorStep(t *testing.T) {
	t.Run("transport_change_with_turn", func(t *testing.T) {
		a := newSwapDoorApp(t)
		a.failover.mu.Lock()
		a.failover.inUse = &failoverRuntime{}
		beforeGen := a.failover.gen
		a.failover.mu.Unlock()

		steps := 0
		var seenGen uint64
		var seenInUse *failoverRuntime
		was := doorStep
		doorStep = func(step string) {
			if step == "published" {
				steps++
				a.failover.mu.Lock()
				seenGen = a.failover.gen
				seenInUse = a.failover.inUse
				a.failover.mu.Unlock()
			}
		}
		t.Cleanup(func() { doorStep = was })

		st, err := a.applyConfigChangeWith(map[string]any{"llm.timeout_seconds": float64(7)}, func(*Config) (bool, error) {
			return true, nil
		})
		if err != nil {
			t.Fatalf("llm.timeout_seconds change refused: %v", err)
		}
		if steps != 1 {
			t.Fatalf("published seam ran %d time(s), want 1", steps)
		}
		if seenGen != beforeGen+1 {
			t.Errorf("at doorStep(\"published\"), failover.gen = %d, want %d (failoverMoved must precede published seam)", seenGen, beforeGen+1)
		}
		if seenInUse != nil {
			t.Errorf("at doorStep(\"published\"), failover.inUse was not reset on transport change")
		}
		if st == nil || st.LLM.Answered {
			t.Errorf("unexpected state after transport-only change: %+v", st)
		}
		if got := a.configSnapshot().LLM.TimeoutSeconds; got != 7 {
			t.Errorf("live timeout = %d, want 7", got)
		}
	})

	t.Run("non_turn_llm_field_change", func(t *testing.T) {
		a := newSwapDoorApp(t)
		a.failover.mu.Lock()
		beforeGen := a.failover.gen
		a.failover.mu.Unlock()

		steps := 0
		var seenGen uint64
		was := doorStep
		doorStep = func(step string) {
			if step == "published" {
				steps++
				a.failover.mu.Lock()
				seenGen = a.failover.gen
				a.failover.mu.Unlock()
			}
		}
		t.Cleanup(func() { doorStep = was })

		st, err := a.applyConfigChangeWith(map[string]any{"llm.probe_timeout_seconds": float64(31)}, func(*Config) (bool, error) {
			return true, nil
		})
		if err != nil {
			t.Fatalf("llm.probe_timeout_seconds change refused: %v", err)
		}
		if steps != 1 {
			t.Fatalf("published seam ran %d time(s), want 1", steps)
		}
		if seenGen != beforeGen+1 {
			t.Errorf("at doorStep(\"published\"), failover.gen = %d, want %d (failoverMoved must precede published seam)", seenGen, beforeGen+1)
		}
		if st == nil || st.LLM.Answered {
			t.Errorf("unexpected state after probe-timeout change: %+v", st)
		}
		if got := a.configSnapshot().LLM.ProbeTimeoutSeconds; got != 31 {
			t.Errorf("live probe timeout = %d, want 31", got)
		}
	})
}
