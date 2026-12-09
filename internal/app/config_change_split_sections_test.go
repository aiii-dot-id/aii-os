package app

import (
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/install"
	"github.com/aiii-dot-id/aii-os/internal/plugincatalog"
	"github.com/aiii-dot-id/aii-os/internal/publicname"
)

type decodeFlagSnapshot struct {
	llmChanged       bool
	substrateChanged bool
	pluginsChanged   bool
	limitsChanged    bool
	grantsChanged    bool
	catalogChanged   bool
	sttChanged       bool
	ttsChanged       bool
	contactsChanged  bool
	routeChanged     bool
	relayTuned       bool
	prepareChanged   bool
	noticesOn        bool
	cognitionChanged bool
	logsChanged      bool
	allowanceSet     bool
	restart          []string
}

func snapshotDecodeFlags(c *configChange) decodeFlagSnapshot {
	return decodeFlagSnapshot{
		llmChanged:       c.llmChanged,
		substrateChanged: c.substrateChanged,
		pluginsChanged:   c.pluginsChanged,
		limitsChanged:    c.limitsChanged,
		grantsChanged:    c.grantsChanged,
		catalogChanged:   c.catalogChanged,
		sttChanged:       c.sttChanged,
		ttsChanged:       c.ttsChanged,
		contactsChanged:  c.contactsChanged,
		routeChanged:     c.routeChanged,
		relayTuned:       c.relayTuned,
		prepareChanged:   c.prepareChanged,
		noticesOn:        c.noticesOn,
		cognitionChanged: c.cognitionChanged,
		logsChanged:      c.logsChanged,
		allowanceSet:     c.allowance.set,
		restart:          slices.Clone(c.restart),
	}
}

type settings3bRow struct {
	key             string
	section         string
	differVal       any
	unchangedVal    any
	differExpect    decodeFlagSnapshot
	unchangedExpect decodeFlagSnapshot
	extraChanges    map[string]any
}

func newSectionsOracleApp(t *testing.T) (*App, Config, string) {
	t.Helper()
	dataDir := t.TempDir()
	cfg := defaultConfig()

	cfg.Identity.LedgerPath = filepath.Join(dataDir, "ledger.jsonl")
	cfg.Identity.DBPath = filepath.Join(dataDir, "aii.db")
	cfg.Identity.KeyPath = filepath.Join(dataDir, "identity.sec")
	cfg.Identity.DBFormat = "sqlite"
	cfg.LLM.Provider = "orig-provider"
	cfg.LLM.Model = "orig-model"
	cfg.LLM.ProbeTimeoutSeconds = 30
	cfg.LLM.RefusedRetryMaxSeconds = refusedRetryMaxMinSeconds
	cfg.LLM.ModelListTimeoutSeconds = 15
	cfg.LLM.ModelListCacheSeconds = 300
	cfg.LLM.TimeoutSeconds = 90
	cfg.LLM.Retries = 3
	cfg.LLM.RetryBackoffMS = 500
	cfg.Dashboard.Host = "127.0.0.1"
	cfg.Dashboard.TLS = false
	cfg.Dashboard.Port = 8080
	cfg.Dashboard.Expert = false
	cfg.Dashboard.NoticesOffDashboard = false
	cfg.Dashboard.AccessCodeSeconds = dashboard.MinAccessCodeSeconds
	cfg.Dashboard.RefusedPauses = dashboard.MinRefusedPauses
	cfg.Dashboard.StrangerBodySeconds = dashboard.MinStrangerBodySeconds
	cfg.Dashboard.StartWaitSeconds = install.MinStartWaitSeconds
	cfg.Dashboard.PortSearchSpan = install.MinPortSearchSpan
	cfg.Dashboard.UnsignedRequestsPerSecond = dashboard.MinUnsignedRequestsPerSecond
	cfg.Dashboard.UnsignedRequestBurst = dashboard.MinUnsignedRequestBurst
	cfg.Dashboard.RefusalLinesPerMinute = dashboard.MinRefusalLinesPerMinute
	cfg.Dashboard.PageTicketSeconds = dashboard.MinPageTicketSeconds
	cfg.Dashboard.PageTickets = dashboard.MinPageTickets
	cfg.Dashboard.Record.PageRows = dashboard.MinRecordPageRows
	cfg.Dashboard.Record.FirstViewBytes = dashboard.MinRecordFirstViewBytes
	sentKept := dashboard.MinSentKept
	cfg.Dashboard.SentRequests.Kept = &sentKept
	cfg.Dashboard.SentRequests.MaxBytes = dashboard.MinSentMaxBytes
	channelsOn := true
	cfg.Dashboard.Channels = &channelsOn
	cfg.Dashboard.DirectWaitMS = dashboard.MinDirectWaitMS
	cfg.Dashboard.DirectReadyAllowanceMS = dashboard.MinDirectReadyAllowanceMS
	cfg.Dashboard.ChannelSessions = dashboard.MinChannelSessions
	cfg.Dashboard.ChannelQueueBytes = dashboard.MinChannelQueueBytes
	cfg.Dashboard.ChannelStallMS = dashboard.MinChannelStallMS
	cfg.Dashboard.CarriedIdleSeconds = dashboard.MinCarriedIdleSeconds
	cfg.Certificate.RouteMode = publicname.RouteRelay
	cfg.Certificate.RelayEndpoint = "wss://orig.relay.invalid/ws"
	prepOff := false
	cfg.Certificate.Prepare = &prepOff
	origDirectAddrs := []string{"198.51.100.1"}
	cfg.Certificate.DirectAddresses = &origDirectAddrs
	cfg.Logs.Dir = filepath.Join(dataDir, "orig-logs")
	cfg.Logs.MaxBackups = 3
	cfg.Logs.CompressDays = 7
	cfg.Logs.MaxDays = 30
	cfg.Logs.MaxBytes = 2 << 20
	cfg.Logs.MaxTotalBytes = 20 << 20
	maintEnabled := true
	cfg.Maintenance.Enabled = &maintEnabled
	cfg.Maintenance.BackupKeep = 5
	cfg.Maintenance.OnDemandSpacingSeconds = 60
	cfg.Maintenance.RestoreUploadIdleSeconds = 60
	cfg.Plugins.Autoload = "T1"
	cfg.Plugins.CatalogURL = "https://catalog.orig.invalid/index.json"
	cfg.Plugins.CatalogRefreshMinutes = plugincatalog.MinRefreshMinutes
	cfg.Plugins.Runtime.MaxInstalledBytes = 123456789
	cfg.Plugins.Runtime.MaxFileBytes = 12345678
	cfg.Plugins.Runtime.MaxCompressedBytes = 23456789
	cfg.Plugins.Runtime.MaxFiles = 1000
	cfg.Plugins.Runtime.MaxDepth = 20
	cfg.Plugins.Runtime.RootsKept = 3
	cfg.Plugins.Runtime.HardwareQueryMs = hardwareQueryMinMs
	cfg.Speech.STT.MonthlyMinutes = 100
	cfg.Speech.TTS.MonthlyCharacters = 1000
	cfg.Speech.OpenWaitSeconds = 30
	cfg.Speech.HeardHistory.Capacity = 64
	cfg.Speech.HeardHistory.RetentionSeconds = 600
	cfg.Speech.HeardHistory.TextBytes = 1024
	cfg.Speech.HeardHistory.PageRows = 10
	cfg.Speech.STT.Provider = "orig-stt"
	cfg.Speech.STT.Model = "orig-stt-model"
	cfg.Speech.STT.Language = "en"
	cfg.Speech.TTS.Provider = "orig-tts"
	cfg.Speech.TTS.Model = "orig-tts-model"
	cfg.Speech.TTS.Voice = "orig-voice"
	cfg.Speech.Speakers = SpeakerPolicyConfig{
		Mode:         speakerModeIgnore,
		UIDs:         []string{"ada.2"},
		Unidentified: unidentifiedWithhold,
		Revision:     1,
	}
	cfg.Speech.Mode = VoiceModeConfig{
		Listen:   listenMeeting,
		Speak:    speakOff,
		Revision: 1,
	}
	cfg.Memory.MeaningSource = meaningChoiceNone
	cfg.Witness.URL = "https://witness.orig.invalid"
	cfg.Witness.IntervalEvents = 10
	cfg.Witness.AskAgainSeconds = witnessAskAgainMinSeconds
	cfg.Witness.PlatformPubkeyPath = "/orig/platform.pub"
	cfg.Witness.TLSSPKISHA256 = "aaaa"
	cfg.Genesis.ServerURL = "https://genesis.orig.invalid"
	cfg.Genesis.FirewallURL = "https://firewall.orig.invalid"
	cfg.Genesis.FetchAttempts = 2
	cfg.Genesis.FetchTimeoutMs = genesisFetchTimeoutMinMs
	cfg.Genesis.Ring5RetrySeconds = 30
	cfg.Genesis.BootstrapURL = "https://bootstrap.orig.invalid"
	cfg.Prompt.MaxTokens = 20000
	cfg.Prompt.MaxToolResultChars = 20000
	cfg.Prompt.RecentTurns = 5
	cfg.Prompt.PulseIntervalSeconds = 60
	cfg.Timezone = "UTC"
	cfg.Contacts = []Contact{
		{Name: "Alice", Channel: "email", Address: "alice@example.invalid", Wake: false, Operator: true},
	}
	cfg.contactsPresent = true
	cfg.Updates.Automatic = false

	a := New(cfg)
	return a, *cfg, overridesDigest(cfg.Overrides)
}

func settings3bRows(origCfg Config, origDigest string) []settings3bRow {
	n := func(i int) float64 { return float64(i) }
	rst := func(k string) decodeFlagSnapshot { return decodeFlagSnapshot{restart: []string{k}} }
	noFlags := decodeFlagSnapshot{}

	return []settings3bRow{

		{
			key: "overrides", section: "changeOverrides",
			differVal:       map[string]any{"test": map[string]any{"agency": map[string]any{"turn_token_budget": "unlimited"}}},
			unchangedVal:    map[string]any{},
			differExpect:    decodeFlagSnapshot{llmChanged: true, cognitionChanged: true},
			unchangedExpect: decodeFlagSnapshot{llmChanged: true, cognitionChanged: true},
			extraChanges:    map[string]any{"overrides_digest": origDigest},
		},
		{
			key: "overrides_digest", section: "changeOverrides",
			differVal: origDigest, unchangedVal: origDigest,
			differExpect: noFlags, unchangedExpect: noFlags,
		},

		{key: "identity.db_optimize_levels", section: "changeIdentity", differVal: true, unchangedVal: false, differExpect: noFlags, unchangedExpect: noFlags},
		{key: "identity.db_learn_dictionary", section: "changeIdentity", differVal: true, unchangedVal: false, differExpect: noFlags, unchangedExpect: noFlags},
		{key: "identity.db_format", section: "changeIdentity", differVal: "zstd", unchangedVal: "sqlite", differExpect: rst("identity.db_format"), unchangedExpect: rst("identity.db_format")},

		{key: "llm.provider", section: "changeLLM", differVal: "other-provider", unchangedVal: "orig-provider", differExpect: decodeFlagSnapshot{llmChanged: true, substrateChanged: true}, unchangedExpect: noFlags},
		{key: "llm.model", section: "changeLLM", differVal: "other-model", unchangedVal: "orig-model", differExpect: decodeFlagSnapshot{llmChanged: true, substrateChanged: true}, unchangedExpect: noFlags},
		{key: "llm.failover", section: "changeLLM", differVal: []any{map[string]any{"provider": "p2", "model": "m2"}}, unchangedVal: nil, differExpect: noFlags, unchangedExpect: noFlags},
		{key: "llm.probe_timeout_seconds", section: "changeLLM", differVal: n(45), unchangedVal: n(30), differExpect: noFlags, unchangedExpect: noFlags},
		{key: "llm.refused_retry_max_seconds", section: "changeLLM", differVal: n(refusedRetryMaxMinSeconds + 10), unchangedVal: n(refusedRetryMaxMinSeconds), differExpect: noFlags, unchangedExpect: noFlags},
		{key: "llm.model_list_timeout_seconds", section: "changeLLM", differVal: n(25), unchangedVal: n(15), differExpect: noFlags, unchangedExpect: noFlags},
		{key: "llm.model_list_cache_seconds", section: "changeLLM", differVal: n(600), unchangedVal: n(300), differExpect: noFlags, unchangedExpect: noFlags},
		{key: "llm.timeout_seconds", section: "changeLLM", differVal: n(120), unchangedVal: n(90), differExpect: decodeFlagSnapshot{llmChanged: true}, unchangedExpect: noFlags},
		{key: "llm.retries", section: "changeLLM", differVal: n(4), unchangedVal: n(3), differExpect: decodeFlagSnapshot{llmChanged: true}, unchangedExpect: noFlags},
		{key: "llm.retry_backoff_ms", section: "changeLLM", differVal: n(750), unchangedVal: n(500), differExpect: decodeFlagSnapshot{llmChanged: true}, unchangedExpect: noFlags},

		{key: "dashboard.host", section: "changeDashboardBind", differVal: "0.0.0.0", unchangedVal: "127.0.0.1", differExpect: rst("dashboard.host"), unchangedExpect: rst("dashboard.host")},
		{key: "dashboard.tls", section: "changeDashboardBind", differVal: true, unchangedVal: false, differExpect: rst("dashboard.tls"), unchangedExpect: rst("dashboard.tls")},
		{key: "dashboard.expert", section: "changeDashboardBind", differVal: true, unchangedVal: false, differExpect: noFlags, unchangedExpect: noFlags},
		{key: "dashboard.carried_idle_seconds", section: "changeDashboardBind", differVal: n(dashboard.MinCarriedIdleSeconds + 5), unchangedVal: n(dashboard.MinCarriedIdleSeconds), differExpect: rst("dashboard.carried_idle_seconds"), unchangedExpect: rst("dashboard.carried_idle_seconds")},
		{key: "dashboard.notices_off_dashboard", section: "changeDashboardBind", differVal: true, unchangedVal: false, differExpect: decodeFlagSnapshot{noticesOn: true}, unchangedExpect: noFlags},
		{key: "dashboard.port", section: "changeDashboardBind", differVal: n(8090), unchangedVal: n(8080), differExpect: rst("dashboard.port"), unchangedExpect: rst("dashboard.port")},

		{key: "dashboard.access_code_seconds", section: "changeDashboardLimits", differVal: n(dashboard.MinAccessCodeSeconds + 10), unchangedVal: n(dashboard.MinAccessCodeSeconds), differExpect: noFlags, unchangedExpect: noFlags},
		{key: "dashboard.refused_pauses", section: "changeDashboardLimits", differVal: n(dashboard.MinRefusedPauses + 1), unchangedVal: n(dashboard.MinRefusedPauses), differExpect: noFlags, unchangedExpect: noFlags},
		{key: "dashboard.stranger_body_seconds", section: "changeDashboardLimits", differVal: n(dashboard.MinStrangerBodySeconds + 1), unchangedVal: n(dashboard.MinStrangerBodySeconds), differExpect: noFlags, unchangedExpect: noFlags},
		{key: "dashboard.start_wait_seconds", section: "changeDashboardLimits", differVal: n(install.MinStartWaitSeconds + 1), unchangedVal: n(install.MinStartWaitSeconds), differExpect: noFlags, unchangedExpect: noFlags},
		{key: "dashboard.port_search_span", section: "changeDashboardLimits", differVal: n(install.MinPortSearchSpan + 1), unchangedVal: n(install.MinPortSearchSpan), differExpect: noFlags, unchangedExpect: noFlags},
		{key: "dashboard.unsigned_requests_per_second", section: "changeDashboardLimits", differVal: n(dashboard.MinUnsignedRequestsPerSecond + 1), unchangedVal: n(dashboard.MinUnsignedRequestsPerSecond), differExpect: noFlags, unchangedExpect: noFlags},
		{key: "dashboard.unsigned_request_burst", section: "changeDashboardLimits", differVal: n(dashboard.MinUnsignedRequestBurst + 1), unchangedVal: n(dashboard.MinUnsignedRequestBurst), differExpect: noFlags, unchangedExpect: noFlags},
		{key: "dashboard.refusal_lines_per_minute", section: "changeDashboardLimits", differVal: n(dashboard.MinRefusalLinesPerMinute + 1), unchangedVal: n(dashboard.MinRefusalLinesPerMinute), differExpect: noFlags, unchangedExpect: noFlags},
		{key: "dashboard.page_ticket_seconds", section: "changeDashboardLimits", differVal: n(dashboard.MinPageTicketSeconds + 1), unchangedVal: n(dashboard.MinPageTicketSeconds), differExpect: noFlags, unchangedExpect: noFlags},
		{key: "dashboard.page_tickets", section: "changeDashboardLimits", differVal: n(dashboard.MinPageTickets + 1), unchangedVal: n(dashboard.MinPageTickets), differExpect: noFlags, unchangedExpect: noFlags},

		{key: "dashboard.record.page_rows", section: "changeDashboardPages", differVal: n(dashboard.MinRecordPageRows + 1), unchangedVal: n(dashboard.MinRecordPageRows), differExpect: noFlags, unchangedExpect: noFlags},
		{key: "dashboard.record.first_view_bytes", section: "changeDashboardPages", differVal: n(dashboard.MinRecordFirstViewBytes + 1024), unchangedVal: n(dashboard.MinRecordFirstViewBytes), differExpect: noFlags, unchangedExpect: noFlags},
		{key: "dashboard.sent_requests.kept", section: "changeDashboardPages", differVal: n(dashboard.MaxSentKept), unchangedVal: n(dashboard.MinSentKept), differExpect: noFlags, unchangedExpect: noFlags},
		{key: "dashboard.sent_requests.max_bytes", section: "changeDashboardPages", differVal: n(dashboard.MinSentMaxBytes + 1024), unchangedVal: n(dashboard.MinSentMaxBytes), differExpect: noFlags, unchangedExpect: noFlags},
		{key: "dashboard.channels", section: "changeDashboardPages", differVal: false, unchangedVal: true, differExpect: noFlags, unchangedExpect: noFlags},
		{key: "dashboard.direct_wait_ms", section: "changeDashboardPages", differVal: n(dashboard.MinDirectWaitMS + 10), unchangedVal: n(dashboard.MinDirectWaitMS), differExpect: noFlags, unchangedExpect: noFlags},
		{key: "dashboard.direct_ready_allowance_ms", section: "changeDashboardPages", differVal: n(dashboard.MinDirectReadyAllowanceMS + 10), unchangedVal: n(dashboard.MinDirectReadyAllowanceMS), differExpect: noFlags, unchangedExpect: noFlags},
		{key: "dashboard.channel_sessions", section: "changeDashboardPages", differVal: n(dashboard.MinChannelSessions + 1), unchangedVal: n(dashboard.MinChannelSessions), differExpect: noFlags, unchangedExpect: noFlags},
		{key: "dashboard.channel_queue_bytes", section: "changeDashboardPages", differVal: n(dashboard.MinChannelQueueBytes + 1024), unchangedVal: n(dashboard.MinChannelQueueBytes), differExpect: noFlags, unchangedExpect: noFlags},
		{key: "dashboard.channel_stall_ms", section: "changeDashboardPages", differVal: n(dashboard.MinChannelStallMS + 100), unchangedVal: n(dashboard.MinChannelStallMS), differExpect: noFlags, unchangedExpect: noFlags},
		{key: "dashboard.ice_servers", section: "changeDashboardPages", differVal: []any{map[string]any{"urls": []any{"stun:stun.example.invalid:3478"}}}, unchangedVal: nil, differExpect: noFlags, unchangedExpect: noFlags},

		{key: "tools.shell_windows_utf8", section: "changeTools", differVal: false, unchangedVal: nil, differExpect: noFlags, unchangedExpect: noFlags},

		{key: "agency.prefer_local_for_roles", section: "changeAgency", differVal: true, unchangedVal: false, differExpect: noFlags, unchangedExpect: noFlags},

		{key: "certificate.route_mode", section: "changeCertificate", differVal: publicname.RouteDirect, unchangedVal: publicname.RouteRelay, differExpect: decodeFlagSnapshot{routeChanged: true}, unchangedExpect: noFlags},
		{key: "certificate.relay_endpoint", section: "changeCertificate", differVal: "wss://other.relay.invalid/ws", unchangedVal: "wss://orig.relay.invalid/ws", differExpect: decodeFlagSnapshot{routeChanged: true}, unchangedExpect: noFlags},
		{key: "certificate.prepare", section: "changeCertificate", differVal: true, unchangedVal: false, differExpect: decodeFlagSnapshot{prepareChanged: true}, unchangedExpect: decodeFlagSnapshot{prepareChanged: true}},
		{key: "certificate.prepare_certificate", section: "changeCertificate", differVal: true, unchangedVal: false, differExpect: decodeFlagSnapshot{prepareChanged: true}, unchangedExpect: decodeFlagSnapshot{prepareChanged: true}},
		{key: "certificate.relay_ping_seconds", section: "changeCertificate", differVal: n(30), unchangedVal: n(0), differExpect: decodeFlagSnapshot{relayTuned: true}, unchangedExpect: decodeFlagSnapshot{relayTuned: true}},
		{key: "certificate.relay_backoff_base_ms", section: "changeCertificate", differVal: n(2000), unchangedVal: n(0), differExpect: decodeFlagSnapshot{relayTuned: true}, unchangedExpect: decodeFlagSnapshot{relayTuned: true}},
		{key: "certificate.relay_backoff_max_ms", section: "changeCertificate", differVal: n(60000), unchangedVal: n(0), differExpect: decodeFlagSnapshot{relayTuned: true}, unchangedExpect: decodeFlagSnapshot{relayTuned: true}},
		{key: "certificate.relay_answer_seconds", section: "changeCertificate", differVal: n(15), unchangedVal: n(0), differExpect: decodeFlagSnapshot{relayTuned: true}, unchangedExpect: decodeFlagSnapshot{relayTuned: true}},
		{key: "certificate.relay_carried_max", section: "changeCertificate", differVal: n(16), unchangedVal: n(0), differExpect: decodeFlagSnapshot{relayTuned: true}, unchangedExpect: decodeFlagSnapshot{relayTuned: true}},
		{key: "certificate.relay_attaches_per_second", section: "changeCertificate", differVal: n(2), unchangedVal: n(0), differExpect: decodeFlagSnapshot{relayTuned: true}, unchangedExpect: decodeFlagSnapshot{relayTuned: true}},
		{key: "certificate.relay_attach_burst", section: "changeCertificate", differVal: n(5), unchangedVal: n(0), differExpect: decodeFlagSnapshot{relayTuned: true}, unchangedExpect: decodeFlagSnapshot{relayTuned: true}},
		{key: "certificate.direct_addresses", section: "changeCertificate", differVal: []any{"198.51.100.2"}, unchangedVal: []any{"198.51.100.1"}, differExpect: decodeFlagSnapshot{routeChanged: true}, unchangedExpect: noFlags},

		{key: "logs.dir", section: "changeLogs", differVal: filepath.Join(filepath.Dir(origCfg.Logs.Dir), "other-logs"), unchangedVal: origCfg.Logs.Dir, differExpect: rst("logs.dir"), unchangedExpect: rst("logs.dir")},
		{key: "logs.max_backups", section: "changeLogs", differVal: n(5), unchangedVal: n(3), differExpect: rst("logs.max_backups"), unchangedExpect: rst("logs.max_backups")},
		{key: "logs.compress_days", section: "changeLogs", differVal: n(14), unchangedVal: n(7), differExpect: rst("logs.compress_days"), unchangedExpect: rst("logs.compress_days")},
		{key: "logs.max_days", section: "changeLogs", differVal: n(60), unchangedVal: n(30), differExpect: rst("logs.max_days"), unchangedExpect: rst("logs.max_days")},
		{key: "logs.max_bytes", section: "changeLogs", differVal: n(4 << 20), unchangedVal: n(2 << 20), differExpect: decodeFlagSnapshot{logsChanged: true, restart: []string{"logs.max_bytes"}}, unchangedExpect: decodeFlagSnapshot{logsChanged: true, restart: []string{"logs.max_bytes"}}},
		{key: "logs.max_total_bytes", section: "changeLogs", differVal: n(40 << 20), unchangedVal: n(20 << 20), differExpect: decodeFlagSnapshot{logsChanged: true, restart: []string{"logs.max_total_bytes"}}, unchangedExpect: decodeFlagSnapshot{logsChanged: true, restart: []string{"logs.max_total_bytes"}}},

		{key: "maintenance.enabled", section: "changeMaintenance", differVal: false, unchangedVal: true, differExpect: noFlags, unchangedExpect: noFlags},
		{key: "maintenance.backup_keep", section: "changeMaintenance", differVal: n(10), unchangedVal: n(5), differExpect: noFlags, unchangedExpect: noFlags},
		{key: "maintenance.on_demand_spacing_seconds", section: "changeMaintenance", differVal: n(120), unchangedVal: n(60), differExpect: noFlags, unchangedExpect: noFlags},
		{key: "maintenance.restore_upload_idle_seconds", section: "changeMaintenance", differVal: n(120), unchangedVal: n(60), differExpect: noFlags, unchangedExpect: noFlags},

		{key: "plugins.autoload", section: "changePluginsCatalog", differVal: "T2", unchangedVal: "T1", differExpect: decodeFlagSnapshot{pluginsChanged: true}, unchangedExpect: noFlags},
		{key: "plugins.catalog_url", section: "changePluginsCatalog", differVal: "https://catalog.other.invalid/index.json", unchangedVal: "https://catalog.orig.invalid/index.json", differExpect: decodeFlagSnapshot{catalogChanged: true}, unchangedExpect: noFlags},
		{key: "plugins.catalog_refresh_minutes", section: "changePluginsCatalog", differVal: n(plugincatalog.MinRefreshMinutes + 10), unchangedVal: n(plugincatalog.MinRefreshMinutes), differExpect: decodeFlagSnapshot{catalogChanged: true}, unchangedExpect: noFlags},

		{key: "plugins.runtime.max_installed_bytes", section: "changePluginsRuntime", differVal: n(200000000), unchangedVal: n(123456789), differExpect: decodeFlagSnapshot{limitsChanged: true}, unchangedExpect: decodeFlagSnapshot{limitsChanged: true}},
		{key: "plugins.runtime.max_file_bytes", section: "changePluginsRuntime", differVal: n(20000000), unchangedVal: n(12345678), differExpect: decodeFlagSnapshot{limitsChanged: true}, unchangedExpect: decodeFlagSnapshot{limitsChanged: true}},
		{key: "plugins.runtime.max_compressed_bytes", section: "changePluginsRuntime", differVal: n(30000000), unchangedVal: n(23456789), differExpect: decodeFlagSnapshot{limitsChanged: true}, unchangedExpect: decodeFlagSnapshot{limitsChanged: true}},
		{key: "plugins.runtime.max_files", section: "changePluginsRuntime", differVal: n(2000), unchangedVal: n(1000), differExpect: decodeFlagSnapshot{limitsChanged: true}, unchangedExpect: decodeFlagSnapshot{limitsChanged: true}},
		{key: "plugins.runtime.max_depth", section: "changePluginsRuntime", differVal: n(25), unchangedVal: n(20), differExpect: decodeFlagSnapshot{limitsChanged: true}, unchangedExpect: decodeFlagSnapshot{limitsChanged: true}},
		{key: "plugins.runtime.roots_kept", section: "changePluginsRuntime", differVal: n(4), unchangedVal: n(3), differExpect: decodeFlagSnapshot{limitsChanged: true}, unchangedExpect: decodeFlagSnapshot{limitsChanged: true}},
		{key: "plugins.runtime.hardware_query_ms", section: "changePluginsRuntime", differVal: n(hardwareQueryMinMs + 500), unchangedVal: n(hardwareQueryMinMs), differExpect: decodeFlagSnapshot{limitsChanged: true}, unchangedExpect: decodeFlagSnapshot{limitsChanged: true}},

		{key: "speech.stt.monthly_minutes", section: "changeSpeech", differVal: n(200), unchangedVal: n(100), differExpect: noFlags, unchangedExpect: noFlags},
		{key: "speech.tts.monthly_characters", section: "changeSpeech", differVal: n(2000), unchangedVal: n(1000), differExpect: noFlags, unchangedExpect: noFlags},
		{key: "speech.open_wait_seconds", section: "changeSpeech", differVal: n(45), unchangedVal: n(30), differExpect: noFlags, unchangedExpect: noFlags},
		{key: "speech.heard_history.capacity", section: "changeSpeech", differVal: n(128), unchangedVal: n(64), differExpect: noFlags, unchangedExpect: noFlags},
		{key: "speech.heard_history.retention_seconds", section: "changeSpeech", differVal: n(1200), unchangedVal: n(600), differExpect: noFlags, unchangedExpect: noFlags},
		{key: "speech.heard_history.text_bytes", section: "changeSpeech", differVal: n(2048), unchangedVal: n(1024), differExpect: noFlags, unchangedExpect: noFlags},
		{key: "speech.heard_history.page_rows", section: "changeSpeech", differVal: n(20), unchangedVal: n(10), differExpect: noFlags, unchangedExpect: noFlags},
		{key: "speech.stt.provider", section: "changeSpeech", differVal: "other-stt", unchangedVal: "orig-stt", differExpect: decodeFlagSnapshot{sttChanged: true}, unchangedExpect: decodeFlagSnapshot{sttChanged: true}},
		{key: "speech.stt.model", section: "changeSpeech", differVal: "other-stt-model", unchangedVal: "orig-stt-model", differExpect: decodeFlagSnapshot{sttChanged: true}, unchangedExpect: decodeFlagSnapshot{sttChanged: true}},
		{key: "speech.stt.language", section: "changeSpeech", differVal: "fr", unchangedVal: "en", differExpect: decodeFlagSnapshot{sttChanged: true}, unchangedExpect: decodeFlagSnapshot{sttChanged: true}},
		{key: "speech.tts.provider", section: "changeSpeech", differVal: "other-tts", unchangedVal: "orig-tts", differExpect: decodeFlagSnapshot{ttsChanged: true}, unchangedExpect: decodeFlagSnapshot{ttsChanged: true}},
		{key: "speech.tts.model", section: "changeSpeech", differVal: "other-tts-model", unchangedVal: "orig-tts-model", differExpect: decodeFlagSnapshot{ttsChanged: true}, unchangedExpect: decodeFlagSnapshot{ttsChanged: true}},
		{key: "speech.tts.voice", section: "changeSpeech", differVal: "other-voice", unchangedVal: "orig-voice", differExpect: decodeFlagSnapshot{ttsChanged: true}, unchangedExpect: decodeFlagSnapshot{ttsChanged: true}},

		{key: meaningSourceKey, section: "changeMemory", differVal: "", unchangedVal: meaningChoiceNone, differExpect: noFlags, unchangedExpect: noFlags},

		{key: "speech.operator_speakers", section: "changeSpeechVoices", differVal: []any{"11111111-2222-4333-8444-555555555555"}, unchangedVal: nil, differExpect: noFlags, unchangedExpect: noFlags},
		{
			key: "speech.speakers", section: "changeSpeechVoices",
			differVal:       map[string]any{"mode": "only", "uids": []any{"bob.1"}},
			unchangedVal:    outcomeIgnoreAda(),
			differExpect:    noFlags,
			unchangedExpect: noFlags,
		},
		{
			key: "speech.mode", section: "changeSpeechVoices",
			differVal:       map[string]any{"listen": "interactive", "speak": "on"},
			unchangedVal:    outcomeMeetingOff(),
			differExpect:    noFlags,
			unchangedExpect: noFlags,
		},

		{key: "witness.request_bytes_max", section: "changeWitness", differVal: n(262144), unchangedVal: nil, differExpect: decodeFlagSnapshot{allowanceSet: true}, unchangedExpect: decodeFlagSnapshot{allowanceSet: true}},
		{key: "witness.url", section: "changeWitness", differVal: "https://witness.other.invalid", unchangedVal: "https://witness.orig.invalid", differExpect: rst("witness.url"), unchangedExpect: rst("witness.url")},
		{key: "witness.interval_events", section: "changeWitness", differVal: n(20), unchangedVal: n(10), differExpect: rst("witness.interval_events"), unchangedExpect: rst("witness.interval_events")},
		{key: "witness.ask_again_seconds", section: "changeWitness", differVal: n(witnessAskAgainMinSeconds + 10), unchangedVal: n(witnessAskAgainMinSeconds), differExpect: rst("witness.ask_again_seconds"), unchangedExpect: rst("witness.ask_again_seconds")},
		{key: "witness.platform_pubkey_path", section: "changeWitness", differVal: "/other/platform.pub", unchangedVal: "/orig/platform.pub", differExpect: rst("witness.platform_pubkey_path"), unchangedExpect: rst("witness.platform_pubkey_path")},
		{key: "witness.tls_spki_sha256", section: "changeWitness", differVal: "bbbb", unchangedVal: "aaaa", differExpect: rst("witness.tls_spki_sha256"), unchangedExpect: rst("witness.tls_spki_sha256")},

		{key: "genesis.server_url", section: "changeGenesis", differVal: "https://genesis.other.invalid", unchangedVal: "https://genesis.orig.invalid", differExpect: rst("genesis.server_url"), unchangedExpect: rst("genesis.server_url")},
		{key: "genesis.firewall_url", section: "changeGenesis", differVal: "https://firewall.other.invalid", unchangedVal: "https://firewall.orig.invalid", differExpect: rst("genesis.firewall_url"), unchangedExpect: rst("genesis.firewall_url")},
		{key: "genesis.fetch_attempts", section: "changeGenesis", differVal: n(3), unchangedVal: n(2), differExpect: rst("genesis.fetch_attempts"), unchangedExpect: rst("genesis.fetch_attempts")},
		{key: "genesis.fetch_timeout_ms", section: "changeGenesis", differVal: n(genesisFetchTimeoutMinMs + 500), unchangedVal: n(genesisFetchTimeoutMinMs), differExpect: rst("genesis.fetch_timeout_ms"), unchangedExpect: rst("genesis.fetch_timeout_ms")},
		{key: "genesis.ring5_retry_seconds", section: "changeGenesis", differVal: n(60), unchangedVal: n(30), differExpect: rst("genesis.ring5_retry_seconds"), unchangedExpect: rst("genesis.ring5_retry_seconds")},
		{key: "genesis.bootstrap_url", section: "changeGenesis", differVal: "https://bootstrap.other.invalid", unchangedVal: "https://bootstrap.orig.invalid", differExpect: rst("genesis.bootstrap_url"), unchangedExpect: rst("genesis.bootstrap_url")},

		{key: "prompt.max_tokens", section: "changePrompt", differVal: n(30000), unchangedVal: n(20000), differExpect: rst("prompt.max_tokens"), unchangedExpect: rst("prompt.max_tokens")},
		{key: "prompt.max_tool_result_chars", section: "changePrompt", differVal: n(30000), unchangedVal: n(20000), differExpect: rst("prompt.max_tool_result_chars"), unchangedExpect: rst("prompt.max_tool_result_chars")},
		{key: "prompt.recent_turns", section: "changePrompt", differVal: n(8), unchangedVal: n(5), differExpect: rst("prompt.recent_turns"), unchangedExpect: rst("prompt.recent_turns")},
		{key: "prompt.pulse_interval_seconds", section: "changePrompt", differVal: n(90), unchangedVal: n(60), differExpect: rst("prompt.pulse_interval_seconds"), unchangedExpect: rst("prompt.pulse_interval_seconds")},

		{key: "timezone", section: "changeTimezone", differVal: "America/New_York", unchangedVal: "UTC", differExpect: decodeFlagSnapshot{cognitionChanged: true}, unchangedExpect: decodeFlagSnapshot{cognitionChanged: true}},

		{
			key: "contacts", section: "changeContacts",
			differVal: []any{
				map[string]any{"name": "Alice", "channel": "email", "address": "alice@example.invalid", "wake": false, "operator": true},
				map[string]any{"name": "Bob", "channel": "email", "address": "bob@example.invalid", "wake": true, "operator": false},
			},
			unchangedVal: []any{
				map[string]any{"name": "Alice", "channel": "email", "address": "alice@example.invalid", "wake": false, "operator": true},
			},
			differExpect:    decodeFlagSnapshot{contactsChanged: true},
			unchangedExpect: decodeFlagSnapshot{contactsChanged: true},
		},

		{key: "updates.automatic", section: "changeUpdates", differVal: true, unchangedVal: false, differExpect: noFlags, unchangedExpect: noFlags},
	}
}

func TestEachSettingsKeyAsksForWhatItsCaseAskedFor(t *testing.T) {
	a, origCfg, origDigest := newSectionsOracleApp(t)
	rows := settings3bRows(origCfg, origDigest)
	if len(rows) != 112 {
		t.Fatalf("settings3bRows has %d entries, want exact 112", len(rows))
	}
	seen := map[string]bool{}
	for _, r := range rows {
		if seen[r.key] {
			t.Fatalf("duplicate key %q in settings3bRows", r.key)
		}
		seen[r.key] = true
		t.Run(r.key, func(t *testing.T) {
			if r.key == "overrides_digest" {

				c := a.newConfigChange(map[string]any{"overrides": map[string]any{}, "overrides_digest": origDigest}, nil)
				handled, err := c.changeOverrides("overrides_digest", origDigest)
				if !handled || err != nil {
					t.Fatalf("changeOverrides(overrides_digest): handled=%v err=%v", handled, err)
				}
				if got := snapshotDecodeFlags(c); !reflect.DeepEqual(got, r.differExpect) {
					t.Errorf("overrides_digest flags = %+v, want %+v", got, r.differExpect)
				}
				if !reflect.DeepEqual(c.cfg, &c.orig) {
					t.Errorf("overrides_digest mutated Config")
				}
				return
			}
			if r.key == "witness.request_bytes_max" {

				cSet := a.newConfigChange(map[string]any{r.key: r.differVal}, nil)
				if err := cSet.decode(); err != nil {
					t.Fatalf("witness.request_bytes_max (set_value): decode error: %v", err)
				}
				if got := snapshotDecodeFlags(cSet); !reflect.DeepEqual(got, r.differExpect) {
					t.Errorf("witness.request_bytes_max (set_value): flags = %+v, want %+v", got, r.differExpect)
				}
				if !cSet.allowance.set || cSet.allowance.value == nil || *cSet.allowance.value != 262144 {
					t.Errorf("witness.request_bytes_max (set_value): allowance = %+v, want set=true value=262144", cSet.allowance)
				}
				if !reflect.DeepEqual(cSet.cfg, &cSet.orig) {
					t.Errorf("witness.request_bytes_max (set_value): decode unexpectedly mutated Config")
				}

				cClear := a.newConfigChange(map[string]any{r.key: nil}, nil)
				if err := cClear.decode(); err != nil {
					t.Fatalf("witness.request_bytes_max (clear_null): decode error: %v", err)
				}
				if got := snapshotDecodeFlags(cClear); !reflect.DeepEqual(got, r.unchangedExpect) {
					t.Errorf("witness.request_bytes_max (clear_null): flags = %+v, want %+v", got, r.unchangedExpect)
				}
				if !cClear.allowance.set || cClear.allowance.value != nil {
					t.Errorf("witness.request_bytes_max (clear_null): allowance = %+v, want set=true value=nil", cClear.allowance)
				}
				if !reflect.DeepEqual(cClear.cfg, &cClear.orig) {
					t.Errorf("witness.request_bytes_max (clear_null): decode unexpectedly mutated Config")
				}
				return
			}
			for _, arm := range []struct {
				name string
				val  any
				want decodeFlagSnapshot
			}{
				{"differ", r.differVal, r.differExpect},
				{"unchanged", r.unchangedVal, r.unchangedExpect},
			} {
				changes := map[string]any{r.key: arm.val}
				for ek, ev := range r.extraChanges {
					changes[ek] = ev
				}
				c := a.newConfigChange(changes, nil)
				if err := c.decode(); err != nil {
					t.Fatalf("%s (%s=%#v): decode error: %v", r.key, arm.name, arm.val, err)
				}
				got := snapshotDecodeFlags(c)
				if !reflect.DeepEqual(got, arm.want) {
					t.Errorf("%s (%s): flags = %+v, want %+v", r.key, arm.name, got, arm.want)
				}
				switch r.key {
				case "speech.speakers":
					origNoRev := c.orig.Speech.Speakers
					gotNoRev := c.cfg.Speech.Speakers
					if origNoRev.Mode != speakerModeIgnore || !slices.Equal(origNoRev.UIDs, []string{"ada.2"}) || origNoRev.Unidentified != unidentifiedWithhold || origNoRev.Revision != 1 {
						t.Fatalf("speech.speakers (%s): unexpected starting baseline %+v", arm.name, origNoRev)
					}
					if gotNoRev.Revision != origNoRev.Revision+1 {
						t.Errorf("speech.speakers (%s): revision = %d, want %d", arm.name, gotNoRev.Revision, origNoRev.Revision+1)
					}
					origNoRev.Revision, gotNoRev.Revision = 0, 0
					if arm.name == "differ" && reflect.DeepEqual(gotNoRev, origNoRev) {
						t.Errorf("speech.speakers (differ): policy fields did not change from %+v", origNoRev)
					}
					if arm.name == "unchanged" && !reflect.DeepEqual(gotNoRev, origNoRev) {
						t.Errorf("speech.speakers (unchanged): policy fields = %+v, want %+v", gotNoRev, origNoRev)
					}
				case "speech.mode":
					origNoRev := c.orig.Speech.Mode
					gotNoRev := c.cfg.Speech.Mode
					if origNoRev.Listen != listenMeeting || origNoRev.Speak != speakOff || origNoRev.Revision != 1 {
						t.Fatalf("speech.mode (%s): unexpected starting baseline %+v", arm.name, origNoRev)
					}
					if gotNoRev.Revision != origNoRev.Revision+1 {
						t.Errorf("speech.mode (%s): revision = %d, want %d", arm.name, gotNoRev.Revision, origNoRev.Revision+1)
					}
					origNoRev.Revision, gotNoRev.Revision = 0, 0
					if arm.name == "differ" && reflect.DeepEqual(gotNoRev, origNoRev) {
						t.Errorf("speech.mode (differ): mode fields did not change from %+v", origNoRev)
					}
					if arm.name == "unchanged" && !reflect.DeepEqual(gotNoRev, origNoRev) {
						t.Errorf("speech.mode (unchanged): mode fields = %+v, want %+v", gotNoRev, origNoRev)
					}
				default:
					if r.key == "contacts" {
						wantOrig := []Contact{
							{Name: "Alice", Channel: "email", Address: "alice@example.invalid", Wake: false, Operator: true},
						}
						if !reflect.DeepEqual(c.orig.Contacts, wantOrig) {
							t.Fatalf("contacts (%s): unexpected starting baseline %+v", arm.name, c.orig.Contacts)
						}
						if arm.name == "differ" {
							wantDiffer := []Contact{
								{Name: "Alice", Channel: "email", Address: "alice@example.invalid", Wake: false, Operator: true},
								{Name: "Bob", Channel: "email", Address: "bob@example.invalid", Wake: true, Operator: false},
							}
							if !reflect.DeepEqual(c.cfg.Contacts, wantDiffer) {
								t.Errorf("contacts (differ): got %+v, want exact %+v", c.cfg.Contacts, wantDiffer)
							}
						}
						if arm.name == "unchanged" && !reflect.DeepEqual(c.cfg.Contacts, wantOrig) {
							t.Errorf("contacts (unchanged): got %+v, want exact %+v", c.cfg.Contacts, wantOrig)
						}
					}
					if arm.name == "differ" && reflect.DeepEqual(c.cfg, &c.orig) {
						t.Errorf("%s (differ): decoded Config still equals seeded baseline; differVal did not change Config", r.key)
					}
					if arm.name == "unchanged" && !reflect.DeepEqual(c.cfg, &c.orig) {
						t.Errorf("%s (unchanged): decoded Config changed from seeded baseline; unchangedVal does not match orig", r.key)
					}
				}
			}
		})
	}

	t.Run("contacts/clear_to_empty", func(t *testing.T) {
		appCopy, _, _ := newSectionsOracleApp(t)
		c := appCopy.newConfigChange(map[string]any{"contacts": []any{}}, nil)
		if len(c.orig.Contacts) != 1 {
			t.Fatalf("unexpected starting contacts %+v", c.orig.Contacts)
		}
		if err := c.decode(); err != nil {
			t.Fatalf("contacts (clear_to_empty): decode error: %v", err)
		}
		if len(c.cfg.Contacts) != 0 {
			t.Errorf("contacts (clear_to_empty): got %+v, want empty list", c.cfg.Contacts)
		}
		want := decodeFlagSnapshot{contactsChanged: true}
		if got := snapshotDecodeFlags(c); !reflect.DeepEqual(got, want) {
			t.Errorf("contacts (clear_to_empty): flags = %+v, want %+v", got, want)
		}
	})

	t.Run("dashboard.notices_off_dashboard/all_four_transitions", func(t *testing.T) {
		for _, origVal := range []bool{false, true} {
			for _, nextVal := range []bool{false, true} {
				appCopy, _, _ := newSectionsOracleApp(t)
				appCopy.cfg.Dashboard.NoticesOffDashboard = origVal
				c := appCopy.newConfigChange(map[string]any{"dashboard.notices_off_dashboard": nextVal}, nil)
				if err := c.decode(); err != nil {
					t.Fatalf("orig=%v next=%v: decode error: %v", origVal, nextVal, err)
				}
				want := decodeFlagSnapshot{noticesOn: nextVal}
				if got := snapshotDecodeFlags(c); !reflect.DeepEqual(got, want) {
					t.Errorf("orig=%v next=%v: flags = %+v, want %+v", origVal, nextVal, got, want)
				}
			}
		}
	})
}

func TestEverySettingsKeyIsTakenByExactlyOneSection(t *testing.T) {
	a, origCfg, origDigest := newSectionsOracleApp(t)
	rows := settings3bRows(origCfg, origDigest)
	if len(rows) != 112 {
		t.Fatalf("settings3bRows has %d entries, want exact 112", len(rows))
	}

	sections := []struct {
		name string
		call func(*configChange, string, any) (bool, error)
	}{
		{"changeOverrides", (*configChange).changeOverrides},
		{"changeIdentity", (*configChange).changeIdentity},
		{"changeLLM", (*configChange).changeLLM},
		{"changeDashboardBind", (*configChange).changeDashboardBind},
		{"changeDashboardLimits", (*configChange).changeDashboardLimits},
		{"changeDashboardPages", (*configChange).changeDashboardPages},
		{"changeTools", (*configChange).changeTools},
		{"changeAgency", (*configChange).changeAgency},
		{"changeCertificate", (*configChange).changeCertificate},
		{"changeLogs", (*configChange).changeLogs},
		{"changeMaintenance", (*configChange).changeMaintenance},
		{"changePluginsCatalog", (*configChange).changePluginsCatalog},
		{"changePluginsRuntime", (*configChange).changePluginsRuntime},
		{"changeSpeech", (*configChange).changeSpeech},
		{"changeSpeechVoices", (*configChange).changeSpeechVoices},
		{"changeMemory", (*configChange).changeMemory},
		{"changeWitness", (*configChange).changeWitness},
		{"changeGenesis", (*configChange).changeGenesis},
		{"changePrompt", (*configChange).changePrompt},
		{"changeTimezone", (*configChange).changeTimezone},
		{"changeContacts", (*configChange).changeContacts},
		{"changeUpdates", (*configChange).changeUpdates},
	}
	if len(sections) != 22 {
		t.Fatalf("expected 22 section methods, got %d", len(sections))
	}

	for _, r := range rows {
		var matched []string
		for _, sec := range sections {
			changes := map[string]any{r.key: r.differVal}
			for ek, ev := range r.extraChanges {
				changes[ek] = ev
			}
			if r.key == "overrides_digest" {
				changes["overrides"] = map[string]any{}
			}
			c := a.newConfigChange(changes, nil)
			handled, err := sec.call(c, r.key, r.differVal)
			if handled {
				matched = append(matched, sec.name)
				if err != nil {
					t.Errorf("%s in %s: unexpected error %v", r.key, sec.name, err)
				}
			} else if err != nil {
				t.Errorf("%s in %s: unhandled key returned non-nil error %v", r.key, sec.name, err)
			}
		}
		if len(matched) != 1 || matched[0] != r.section {
			t.Errorf("key %q claimed by %v, want exactly [%s]", r.key, matched, r.section)
		}
	}

	for _, nonSectionKey := range []string{"substrate.forbidden", "plugins.settings.demo", "plugins.grants.demo"} {
		for _, sec := range sections {
			c := a.newConfigChange(map[string]any{nonSectionKey: "x"}, nil)
			if handled, err := sec.call(c, nonSectionKey, "x"); handled || err != nil {
				t.Errorf("non-section key %q in %s: handled=%v err=%v, want false, nil", nonSectionKey, sec.name, handled, err)
			}
		}
	}
}
