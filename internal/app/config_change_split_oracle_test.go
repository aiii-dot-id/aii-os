package app

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/install"
	"github.com/aiii-dot-id/aii-os/internal/plugincatalog"
)

type doorOracleRow struct {
	key   string
	value any

	paths map[string]any

	refused string
}

var doorOracleElsewhere = map[string]string{
	"overrides":        "limits_door_test.go: the block saves only beside its digest",
	"overrides_digest": "TestTheOverridesDigestAloneIsRefused, below",

	"witness.request_bytes_max": "witness_produce_test.go: TestTheRequestAllowanceIsSetThroughTheDoorAndAValueThatDoesNotReadRefuses, TestAVerificationSaveSaysWhatLanded; config_change_split_pins_test.go: TestARefusedAllowanceReleasesTheTurnOnceAndPublishesNothing",
}

var doorRestartKeys = map[string]bool{
	"dashboard.carried_idle_seconds": true, "dashboard.host": true, "dashboard.port": true, "dashboard.tls": true,
	"genesis.bootstrap_url": true, "genesis.fetch_attempts": true, "genesis.fetch_timeout_ms": true,
	"genesis.firewall_url": true, "genesis.ring5_retry_seconds": true, "genesis.server_url": true,
	"identity.db_format": true, "logs.compress_days": true, "logs.dir": true, "logs.max_backups": true,
	"logs.max_bytes": true, "logs.max_days": true, "logs.max_total_bytes": true, "prompt.max_tokens": true,
	"prompt.max_tool_result_chars": true, "prompt.pulse_interval_seconds": true, "prompt.recent_turns": true,
	"witness.ask_again_seconds": true, "witness.interval_events": true, "witness.platform_pubkey_path": true,
	"witness.tls_spki_sha256": true, "witness.url": true,
}

func doorOracleRows(t *testing.T) []doorOracleRow {
	t.Helper()
	oracleLogsDir := filepath.Join(t.TempDir(), "oracle-logs")
	platformPub := filepath.Join(t.TempDir(), "platform.pub")
	n := func(i int) float64 { return float64(i) }
	none := map[string]any{}
	return []doorOracleRow{
		{key: "identity.db_optimize_levels", value: true},
		{key: "identity.db_learn_dictionary", value: true},
		{key: "identity.db_format", value: "sqlite"},

		{key: "llm.provider", value: "elsewhere", refused: "substrate refused"},
		{key: "llm.model", value: "another-model", refused: "substrate refused"},
		{key: "llm.failover", value: nil, paths: none},
		{key: "llm.probe_timeout_seconds", value: n(31)},
		{key: "llm.refused_retry_max_seconds", value: n(refusedRetryMaxMinSeconds)},
		{key: "llm.model_list_timeout_seconds", value: n(20)},
		{key: "llm.model_list_cache_seconds", value: n(600)},
		{key: "llm.timeout_seconds", value: n(121), refused: "substrate refused"},
		{key: "llm.retries", value: n(2), refused: "substrate refused"},
		{key: "llm.retry_backoff_ms", value: n(700), refused: "substrate refused"},

		{key: "dashboard.host", value: "0.0.0.0", paths: map[string]any{"dashboard.host": "0.0.0.0", "dashboard.tls": true}},
		{key: "dashboard.tls", value: true},
		{key: "dashboard.expert", value: true},
		{key: "dashboard.access_code_seconds", value: n(dashboard.MinAccessCodeSeconds)},
		{key: "dashboard.refused_pauses", value: n(dashboard.MinRefusedPauses)},
		{key: "dashboard.stranger_body_seconds", value: n(dashboard.MinStrangerBodySeconds)},
		{key: "dashboard.start_wait_seconds", value: n(install.MinStartWaitSeconds)},
		{key: "dashboard.port_search_span", value: n(install.MinPortSearchSpan)},
		{key: "dashboard.unsigned_requests_per_second", value: n(dashboard.MinUnsignedRequestsPerSecond)},
		{key: "dashboard.unsigned_request_burst", value: n(dashboard.MinUnsignedRequestBurst)},
		{key: "dashboard.refusal_lines_per_minute", value: n(dashboard.MinRefusalLinesPerMinute)},
		{key: "dashboard.page_ticket_seconds", value: n(dashboard.MinPageTicketSeconds)},
		{key: "dashboard.page_tickets", value: n(dashboard.MinPageTickets)},
		{key: "dashboard.record.page_rows", value: n(dashboard.MinRecordPageRows)},
		{key: "dashboard.record.first_view_bytes", value: n(dashboard.MinRecordFirstViewBytes)},
		{key: "dashboard.sent_requests.kept", value: n(dashboard.MaxSentKept)},
		{key: "dashboard.sent_requests.max_bytes", value: n(dashboard.MinSentMaxBytes)},
		{key: "dashboard.channels", value: false},
		{key: "dashboard.direct_wait_ms", value: n(dashboard.MinDirectWaitMS)},
		{key: "dashboard.direct_ready_allowance_ms", value: n(dashboard.MinDirectReadyAllowanceMS)},
		{key: "dashboard.channel_sessions", value: n(dashboard.MinChannelSessions)},
		{key: "dashboard.channel_queue_bytes", value: n(dashboard.MinChannelQueueBytes)},
		{key: "dashboard.channel_stall_ms", value: n(dashboard.MinChannelStallMS)},
		{key: "dashboard.ice_servers", value: []any{}},
		{key: "dashboard.carried_idle_seconds", value: n(dashboard.MinCarriedIdleSeconds)},
		{key: "tools.shell_windows_utf8", value: false},
		{key: "dashboard.notices_off_dashboard", value: false, paths: none},
		{key: "agency.prefer_local_for_roles", value: true},
		{key: "dashboard.port", value: n(8123)},

		{key: "certificate.route_mode", value: "disabled"},
		{key: "certificate.relay_endpoint", value: "wss://relay.invalid"},
		{key: "certificate.prepare", value: false},
		{key: "certificate.prepare_certificate", value: true},
		{key: "certificate.relay_ping_seconds", value: n(10)},
		{key: "certificate.relay_backoff_base_ms", value: n(100)},
		{key: "certificate.relay_backoff_max_ms", value: n(2000)},
		{key: "certificate.relay_answer_seconds", value: n(2)},
		{key: "certificate.relay_carried_max", value: n(1)},
		{key: "certificate.relay_attaches_per_second", value: n(1)},
		{key: "certificate.relay_attach_burst", value: n(1)},
		{key: "certificate.direct_addresses", value: []any{}},

		{key: "logs.dir", value: oracleLogsDir},
		{key: "maintenance.enabled", value: false},
		{key: "maintenance.backup_keep", value: n(7)},
		{key: "maintenance.on_demand_spacing_seconds", value: n(900)},
		{key: "maintenance.restore_upload_idle_seconds", value: n(300)},
		{key: "logs.max_backups", value: n(5)},
		{key: "logs.compress_days", value: n(3)},
		{key: "logs.max_days", value: n(10)},
		{key: "logs.max_bytes", value: n(2 << 20)},
		{key: "logs.max_total_bytes", value: n(20 << 20)},

		{key: "plugins.autoload", value: "T2"},
		{key: "plugins.catalog_url", value: "https://catalog.invalid/catalog"},
		{key: "plugins.catalog_refresh_minutes", value: n(plugincatalog.MinRefreshMinutes)},
		{key: "plugins.runtime.max_installed_bytes", value: n(123456789)},
		{key: "plugins.runtime.max_file_bytes", value: n(12345678)},
		{key: "plugins.runtime.max_compressed_bytes", value: n(23456789)},
		{key: "plugins.runtime.max_files", value: n(1000)},
		{key: "plugins.runtime.max_depth", value: n(20)},
		{key: "plugins.runtime.roots_kept", value: n(3)},
		{key: "plugins.runtime.hardware_query_ms", value: n(hardwareQueryMinMs)},

		{key: "speech.stt.monthly_minutes", value: n(100)},
		{key: "speech.tts.monthly_characters", value: n(1000)},
		{key: "speech.open_wait_seconds", value: n(30)},
		{key: "speech.heard_history.capacity", value: n(64)},
		{key: "speech.heard_history.retention_seconds", value: n(600)},
		{key: "speech.heard_history.text_bytes", value: n(1024)},
		{key: "speech.heard_history.page_rows", value: n(10)},
		{key: meaningSourceKey, value: meaningChoiceNone},
		{key: "speech.operator_speakers", value: []any{}, paths: none},
		{key: "speech.speakers", value: outcomeIgnoreAda(), paths: map[string]any{
			"speech.speakers.mode":         "ignore",
			"speech.speakers.uids":         []any{"ada.2"},
			"speech.speakers.unidentified": "withhold",
			"speech.speakers.revision":     n(1),
		}},
		{key: "speech.mode", value: outcomeMeetingOff(), paths: map[string]any{
			"speech.mode.listen":   "meeting",
			"speech.mode.speak":    "off",
			"speech.mode.revision": n(1),
		}},
		{key: "speech.stt.provider", value: "elsewhere", refused: "is not in providers.json"},
		{key: "speech.stt.model", value: "a-model"},
		{key: "speech.stt.language", value: "en"},
		{key: "speech.tts.provider", value: "elsewhere", refused: "is not in providers.json"},
		{key: "speech.tts.model", value: "a-model"},
		{key: "speech.tts.voice", value: "a-voice"},

		{key: "witness.url", value: "https://witness.invalid", paths: map[string]any{"witness_server.url": "https://witness.invalid"}},
		{key: "witness.interval_events", value: n(10), paths: map[string]any{"witness_server.interval_events": n(10)}},
		{key: "witness.ask_again_seconds", value: n(witnessAskAgainMinSeconds), paths: map[string]any{"witness_server.ask_again_seconds": n(witnessAskAgainMinSeconds)}},
		{key: "witness.platform_pubkey_path", value: platformPub, paths: map[string]any{"witness_server.platform_pubkey_path": platformPub}},
		{key: "witness.tls_spki_sha256", value: "abc", paths: map[string]any{"witness_server.tls_spki_sha256": "abc"}},

		{key: "genesis.server_url", value: "https://genesis.invalid"},
		{key: "genesis.firewall_url", value: "https://firewall.invalid"},
		{key: "genesis.fetch_attempts", value: n(2)},
		{key: "genesis.fetch_timeout_ms", value: n(genesisFetchTimeoutMinMs)},
		{key: "genesis.ring5_retry_seconds", value: n(30)},
		{key: "genesis.bootstrap_url", value: "https://bootstrap.invalid"},

		{key: "prompt.max_tokens", value: n(20000)},
		{key: "prompt.max_tool_result_chars", value: n(20000)},
		{key: "prompt.recent_turns", value: n(5)},
		{key: "prompt.pulse_interval_seconds", value: n(60)},
		{key: "timezone", value: "UTC"},
		{key: "contacts", value: []any{}},
		{key: "updates.automatic", value: true},
	}
}

func doorFlatten(t *testing.T, c Config) map[string]string {
	t.Helper()
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	var tree map[string]any
	if err := json.Unmarshal(raw, &tree); err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	var walk func(prefix string, v any)
	walk = func(prefix string, v any) {
		if m, ok := v.(map[string]any); ok && len(m) > 0 {
			for k, sub := range m {
				p := k
				if prefix != "" {
					p = prefix + "." + k
				}
				walk(p, sub)
			}
			return
		}
		b, _ := json.Marshal(v)
		out[prefix] = string(b)
	}
	walk("", tree)
	return out
}

func doorChanged(before, after map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range after {
		if before[k] != v {
			out[k] = v
		}
	}
	for k := range before {
		if _, ok := after[k]; !ok && !doorHasChild(after, k) {
			out[k] = "<absent>"
		}
	}
	return out
}

func doorHasChild(m map[string]string, k string) bool {
	for p := range m {
		if strings.HasPrefix(p, k+".") {
			return true
		}
	}
	return false
}

func doorWrongKind(v any) (any, bool) {
	switch v.(type) {
	case string:
		return float64(1), true
	case float64, bool:
		return "not this kind", true
	case []any, nil:
		return "not a list", true
	case map[string]any:
		return "not an object", true
	}
	return nil, false
}

func assertRestartRequired(t *testing.T, label string, got []string, key string) {
	t.Helper()
	if doorRestartKeys[key] {
		want := []string{key}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: RestartRequired = %v, want %v", label, got, want)
		}
		return
	}
	if len(got) != 0 {
		t.Errorf("%s: RestartRequired = %v, want empty", label, got)
	}
}

func TestEverySettingsKeyLandsWhereItLandedBeforeTheSplit(t *testing.T) {
	rows := doorOracleRows(t)
	covered := map[string]bool{}
	for _, r := range rows {
		if covered[r.key] {
			t.Fatalf("rig: %s has two rows", r.key)
		}
		covered[r.key] = true
	}
	for k := range doorOracleElsewhere {
		covered[k] = true
	}
	for _, k := range settingsDoorKeys {
		if !covered[k] {
			t.Errorf("rig: the switch key %s has no row", k)
		}
		delete(covered, k)
	}
	for k := range covered {
		t.Errorf("rig: the row %s names no switch key", k)
	}

	for _, r := range rows {
		t.Run(r.key, func(t *testing.T) {
			a := newDefaultedDoorApp(t)
			if r.refused != "" {
				a.cfgMu.Lock()
				a.cfg.Speech.Speakers.UIDs = []string{"seeded.uid"}
				a.cfgMu.Unlock()
			}
			before := doorFlatten(t, a.configSnapshot())
			var saved *Config
			saves := 0
			st, err := a.applyConfigChangeWith(map[string]any{r.key: r.value}, func(c *Config) (bool, error) {
				saves++
				cp := *c
				saved = &cp
				return true, nil
			})

			checkWrongKind := func() {
				wrong, ok := doorWrongKind(r.value)
				if !ok {
					t.Fatalf("rig: no wrong-kind input for %s (%T)", r.key, r.value)
				}
				b := newDefaultedDoorApp(t)
				b.cfgMu.Lock()
				b.cfg.Speech.Speakers.UIDs = []string{"seeded.uid"}
				b.cfgMu.Unlock()
				beforeWrong := doorFlatten(t, b.configSnapshot())
				wrongSaves := 0
				wst, werr := b.applyConfigChangeWith(map[string]any{r.key: wrong}, func(*Config) (bool, error) {
					wrongSaves++
					return false, nil
				})
				if werr == nil || !strings.Contains(werr.Error(), r.key) {
					t.Errorf("%s = %#v (the wrong kind): want a refusal naming the key, got %v", r.key, wrong, werr)
				}
				if wst != nil {
					t.Errorf("%s = %#v (the wrong kind): returned state %+v, want nil", r.key, wrong, wst)
				}
				if wrongSaves != 0 {
					t.Errorf("%s = %#v (the wrong kind): save step ran %d time(s), want 0", r.key, wrong, wrongSaves)
				}
				if diff := doorChanged(beforeWrong, doorFlatten(t, b.configSnapshot())); len(diff) > 0 {
					t.Errorf("%s = %#v (the wrong kind): active config changed on refusal: %v", r.key, wrong, diff)
				}
			}

			if r.refused != "" {
				if err == nil || !strings.Contains(err.Error(), r.refused) {
					t.Fatalf("%s = %v: want a refusal with %q, got %v", r.key, r.value, r.refused, err)
				}
				if st != nil {
					t.Errorf("%s = %v: refused change returned state %+v, want nil", r.key, r.value, st)
				}
				if saves != 0 {
					t.Errorf("%s = %v: refused change reached save step %d time(s), want 0", r.key, r.value, saves)
				}
				if diff := doorChanged(before, doorFlatten(t, a.configSnapshot())); len(diff) > 0 {
					t.Errorf("%s = %v: active config changed on refusal: %v", r.key, r.value, diff)
				}
				checkWrongKind()
				return
			}
			if err != nil {
				t.Fatalf("%s = %v was refused: %v", r.key, r.value, err)
			}
			if saves != 1 || saved == nil {
				t.Fatalf("%s: save step ran %d time(s), want 1", r.key, saves)
			}
			afterFirst := doorFlatten(t, *saved)
			got := doorChanged(before, afterFirst)
			want := r.paths
			if want == nil {
				want = map[string]any{r.key: r.value}
			}
			for p, v := range want {
				wantJSON, _ := json.Marshal(v)
				if got[p] != string(wantJSON) {
					t.Errorf("%s: %s is %s after the save, want %s", r.key, p, got[p], wantJSON)
				}
				delete(got, p)
			}
			if len(got) > 0 {
				extra := make([]string, 0, len(got))
				for p, v := range got {
					extra = append(extra, fmt.Sprintf("%s=%s", p, v))
				}
				sort.Strings(extra)
				t.Errorf("%s: the save also changed %v", r.key, extra)
			}
			assertRestartRequired(t, r.key, st.RestartRequired, r.key)
			if st.LLM.Answered {
				t.Errorf("%s: st.LLM.Answered = true on a non-probed save, want false", r.key)
			}

			var saved2 *Config
			st2, err := a.applyConfigChangeWith(map[string]any{r.key: r.value}, func(c *Config) (bool, error) {
				cp := *c
				saved2 = &cp
				return true, nil
			})
			if err != nil {
				t.Fatalf("%s (unchanged) = %v was refused: %v", r.key, r.value, err)
			}
			if saved2 == nil {
				t.Fatalf("%s (unchanged): the save step was not reached", r.key)
			}
			got2 := doorChanged(afterFirst, doorFlatten(t, *saved2))
			switch r.key {
			case "speech.mode":
				wantMode := VoiceModeConfig{Listen: "meeting", Speak: "off", Revision: 2}
				if saved2.Speech.Mode != wantMode {
					t.Errorf("%s (unchanged): saved Speech.Mode = %+v, want %+v", r.key, saved2.Speech.Mode, wantMode)
				}
				delete(got2, "speech.mode.revision")
			case "speech.speakers":
				wantPol := SpeakerPolicyConfig{Mode: "ignore", UIDs: []string{"ada.2"}, Unidentified: "withhold", Revision: 2}
				if !reflect.DeepEqual(saved2.Speech.Speakers, wantPol) {
					t.Errorf("%s (unchanged): saved Speech.Speakers = %+v, want %+v", r.key, saved2.Speech.Speakers, wantPol)
				}
				delete(got2, "speech.speakers.revision")
			}
			if len(got2) > 0 {
				extra := make([]string, 0, len(got2))
				for p, v := range got2 {
					extra = append(extra, fmt.Sprintf("%s=%s", p, v))
				}
				sort.Strings(extra)
				t.Errorf("%s (unchanged): the second save changed %v", r.key, extra)
			}
			assertRestartRequired(t, r.key+" (unchanged)", st2.RestartRequired, r.key)
			if st2.LLM.Answered {
				t.Errorf("%s (unchanged): st.LLM.Answered = true, want false", r.key)
			}

			checkWrongKind()
		})
	}
}

func TestAnUnknownSettingsKeyGetsTheSwitchsRefusal(t *testing.T) {
	a := newDefaultedDoorApp(t)
	_, err := a.applyConfigChangeWith(map[string]any{"no.such.setting": true}, func(*Config) (bool, error) {
		t.Fatal("an unknown key reached the save step")
		return false, nil
	})
	want := "no.such.setting is not an operator-settable field (substrate-owned or unknown — rejected)"
	if err == nil || err.Error() != want {
		t.Fatalf("an unknown key was refused with %v, want %q", err, want)
	}
}

func TestTheOverridesDigestAloneIsRefused(t *testing.T) {
	a := newDefaultedDoorApp(t)
	_, err := a.applyConfigChangeWith(map[string]any{"overrides_digest": "sha256:0"}, func(*Config) (bool, error) {
		t.Fatal("the digest alone reached the save step")
		return false, nil
	})
	want := "overrides_digest: it is sent with a save of the overrides block, and alone changes nothing"
	if err == nil || err.Error() != want {
		t.Fatalf("the digest alone was refused with %v, want %q", err, want)
	}
}

func TestTheShellWindowsUTF8SwitchTakesNull(t *testing.T) {
	a := newDefaultedDoorApp(t)
	f := false
	a.cfgMu.Lock()
	a.cfg.Tools.ShellWindowsUTF8 = &f
	a.cfgMu.Unlock()
	if _, err := a.applyConfigChangeWith(map[string]any{"tools.shell_windows_utf8": nil}, func(c *Config) (bool, error) {
		if c.Tools.ShellWindowsUTF8 != nil {
			t.Errorf("null left the switch at %v, want it cleared", *c.Tools.ShellWindowsUTF8)
		}
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := a.configSnapshot().Tools.ShellWindowsUTF8; !reflect.DeepEqual(got, (*bool)(nil)) {
		t.Errorf("live switch is %v after null, want cleared", got)
	}
}

func TestNilDefaultsAreAcceptedThroughTheSettingsDoor(t *testing.T) {
	cases := []struct {
		key      string
		nonNil   any
		checkNil func(*testing.T, Config)
	}{
		{
			key:    "llm.refused_retry_max_seconds",
			nonNil: float64(refusedRetryMaxMinSeconds),
			checkNil: func(t *testing.T, c Config) {
				if c.LLM.RefusedRetryMaxSeconds != 0 {
					t.Errorf("RefusedRetryMaxSeconds = %d, want 0", c.LLM.RefusedRetryMaxSeconds)
				}
			},
		},
		{
			key:    "llm.model_list_timeout_seconds",
			nonNil: float64(20),
			checkNil: func(t *testing.T, c Config) {
				if c.LLM.ModelListTimeoutSeconds != 0 {
					t.Errorf("ModelListTimeoutSeconds = %d, want 0", c.LLM.ModelListTimeoutSeconds)
				}
			},
		},
		{
			key:    "llm.model_list_cache_seconds",
			nonNil: float64(600),
			checkNil: func(t *testing.T, c Config) {
				if c.LLM.ModelListCacheSeconds != 0 {
					t.Errorf("ModelListCacheSeconds = %d, want 0", c.LLM.ModelListCacheSeconds)
				}
			},
		},
		{
			key:    "dashboard.ice_servers",
			nonNil: []any{},
			checkNil: func(t *testing.T, c Config) {
				if c.Dashboard.ICEServers != nil {
					t.Errorf("ICEServers = %v, want nil", c.Dashboard.ICEServers)
				}
			},
		},
		{
			key:    "certificate.direct_addresses",
			nonNil: []any{},
			checkNil: func(t *testing.T, c Config) {
				if c.Certificate.DirectAddresses != nil {
					t.Errorf("DirectAddresses = %v, want nil", c.Certificate.DirectAddresses)
				}
			},
		},
		{
			key:    "logs.max_bytes",
			nonNil: float64(2 << 20),
			checkNil: func(t *testing.T, c Config) {
				if c.Logs.MaxBytes != 0 {
					t.Errorf("Logs.MaxBytes = %d, want 0", c.Logs.MaxBytes)
				}
			},
		},
		{
			key:    "logs.max_total_bytes",
			nonNil: float64(20 << 20),
			checkNil: func(t *testing.T, c Config) {
				if c.Logs.MaxTotalBytes != 0 {
					t.Errorf("Logs.MaxTotalBytes = %d, want 0", c.Logs.MaxTotalBytes)
				}
			},
		},
		{
			key:    "plugins.runtime.max_installed_bytes",
			nonNil: float64(123456789),
			checkNil: func(t *testing.T, c Config) {
				if c.Plugins.Runtime.MaxInstalledBytes != 0 {
					t.Errorf("MaxInstalledBytes = %d, want 0", c.Plugins.Runtime.MaxInstalledBytes)
				}
			},
		},
		{
			key:    "plugins.runtime.hardware_query_ms",
			nonNil: float64(hardwareQueryMinMs),
			checkNil: func(t *testing.T, c Config) {
				if c.Plugins.Runtime.HardwareQueryMs != 0 {
					t.Errorf("HardwareQueryMs = %d, want 0", c.Plugins.Runtime.HardwareQueryMs)
				}
			},
		},
		{
			key:    "speech.stt.monthly_minutes",
			nonNil: float64(100),
			checkNil: func(t *testing.T, c Config) {
				if c.Speech.STT.MonthlyMinutes != 0 {
					t.Errorf("STT.MonthlyMinutes = %d, want 0", c.Speech.STT.MonthlyMinutes)
				}
			},
		},
		{
			key:    "speech.tts.monthly_characters",
			nonNil: float64(1000),
			checkNil: func(t *testing.T, c Config) {
				if c.Speech.TTS.MonthlyCharacters != 0 {
					t.Errorf("TTS.MonthlyCharacters = %d, want 0", c.Speech.TTS.MonthlyCharacters)
				}
			},
		},
		{
			key:    "speech.open_wait_seconds",
			nonNil: float64(30),
			checkNil: func(t *testing.T, c Config) {
				if c.Speech.OpenWaitSeconds != 0 {
					t.Errorf("OpenWaitSeconds = %d, want 0", c.Speech.OpenWaitSeconds)
				}
			},
		},
		{
			key:    "speech.heard_history.capacity",
			nonNil: float64(64),
			checkNil: func(t *testing.T, c Config) {
				if c.Speech.HeardHistory.Capacity != 0 {
					t.Errorf("HeardHistory.Capacity = %d, want 0", c.Speech.HeardHistory.Capacity)
				}
			},
		},
		{
			key:    "genesis.fetch_attempts",
			nonNil: float64(2),
			checkNil: func(t *testing.T, c Config) {
				if c.Genesis.FetchAttempts != 0 {
					t.Errorf("Genesis.FetchAttempts = %d, want 0", c.Genesis.FetchAttempts)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.key, func(t *testing.T) {
			a := newDefaultedDoorApp(t)
			if _, err := a.applyConfigChangeWith(map[string]any{tc.key: tc.nonNil}, func(*Config) (bool, error) {
				return true, nil
			}); err != nil {
				t.Fatalf("rig: %s = %v failed: %v", tc.key, tc.nonNil, err)
			}
			var saved *Config
			st, err := a.applyConfigChangeWith(map[string]any{tc.key: nil}, func(c *Config) (bool, error) {
				cp := *c
				saved = &cp
				return true, nil
			})
			if err != nil {
				t.Fatalf("%s = nil refused: %v", tc.key, err)
			}
			if saved == nil {
				t.Fatalf("%s = nil did not reach save step", tc.key)
			}
			tc.checkNil(t, *saved)
			assertRestartRequired(t, tc.key+" = nil", st.RestartRequired, tc.key)
		})
	}
}
