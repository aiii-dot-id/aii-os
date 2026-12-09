package app

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/install"
	"github.com/aiii-dot-id/aii-os/internal/plugincatalog"
	"github.com/aiii-dot-id/aii-os/internal/publicname"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func (c *configChange) dispatchSection(key string, v any) (bool, error) {
	prefix, _, _ := strings.Cut(key, ".")
	switch prefix {
	case "overrides", "overrides_digest":
		return c.changeOverrides(key, v)
	case "identity":
		return c.changeIdentity(key, v)
	case "llm":
		return c.changeLLM(key, v)
	case "dashboard":
		if ok, err := c.changeDashboardBind(key, v); ok || err != nil {
			return ok, err
		}
		if ok, err := c.changeDashboardLimits(key, v); ok || err != nil {
			return ok, err
		}
		return c.changeDashboardPages(key, v)
	case "tools":
		return c.changeTools(key, v)
	case "agency":
		return c.changeAgency(key, v)
	case "certificate":
		return c.changeCertificate(key, v)
	case "logs":
		return c.changeLogs(key, v)
	case "maintenance":
		return c.changeMaintenance(key, v)
	case "plugins":
		if ok, err := c.changePluginsCatalog(key, v); ok || err != nil {
			return ok, err
		}
		return c.changePluginsRuntime(key, v)
	case "speech":
		if ok, err := c.changeSpeech(key, v); ok || err != nil {
			return ok, err
		}
		return c.changeSpeechVoices(key, v)
	case "memory":
		return c.changeMemory(key, v)
	case "witness":
		return c.changeWitness(key, v)
	case "genesis":
		return c.changeGenesis(key, v)
	case "prompt":
		return c.changePrompt(key, v)
	case "timezone":
		return c.changeTimezone(key, v)
	case "contacts":
		return c.changeContacts(key, v)
	case "updates":
		return c.changeUpdates(key, v)
	default:
		return false, nil
	}
}

func (c *configChange) changeOverrides(key string, v any) (bool, error) {
	cfg := c.cfg
	switch key {
	case "overrides":

		o, err := doorOverrides(v, c.changes["overrides_digest"], c.orig.Overrides)
		if err != nil {
			return true, err
		}
		cfg.Overrides = o

		c.llmChanged, c.cognitionChanged = true, true
	case "overrides_digest":
		if _, with := c.changes["overrides"]; !with {
			return true, fmt.Errorf("overrides_digest: it is sent with a save of the overrides block, and alone changes nothing")
		}
	default:
		return false, nil
	}
	return true, nil
}

func (c *configChange) changeIdentity(key string, v any) (bool, error) {
	cfg := c.cfg
	switch key {
	case "identity.db_optimize_levels", "identity.db_learn_dictionary":
		enabled, ok := v.(bool)
		if !ok {
			return true, fmt.Errorf("%s: want a boolean", key)
		}
		if key == "identity.db_optimize_levels" {
			cfg.Identity.DBOptimizeLevels = enabled
		} else {
			cfg.Identity.DBLearnDictionary = enabled
		}
	case "identity.db_format":
		format, err := changeString(key, v)
		if err != nil {
			return true, err
		}
		if !store.ValidDatabaseFormat(format) {
			return true, fmt.Errorf("identity.db_format must be empty, sqlite, or zstd")
		}
		cfg.Identity.DBFormat = format
		c.restart = append(c.restart, key)
	default:
		return false, nil
	}
	return true, nil
}

func (c *configChange) changeLLM(key string, v any) (bool, error) {
	cfg := c.cfg
	switch key {

	case "llm.provider":
		s, err := changeString(key, v)
		if err != nil {
			return true, err
		}

		if s != cfg.LLM.Provider {
			cfg.LLM.Provider = s
			c.substrateChanged = true
			c.llmChanged = true
		}
	case "llm.model":
		s, err := changeString(key, v)
		if err != nil {
			return true, err
		}

		if s != cfg.LLM.Model {
			cfg.LLM.Model = s
			c.substrateChanged = true
			c.llmChanged = true
		}
	case "llm.failover":

		list, err := doorFailover(v)
		if err != nil {
			return true, err
		}
		cfg.LLM.Failover = list
	case "llm.probe_timeout_seconds":
		n, err := changeInteger(key, v)
		if err != nil {
			return true, err
		}
		if n <= 0 {
			return true, fmt.Errorf("llm.probe_timeout_seconds: must be positive")
		}
		cfg.LLM.ProbeTimeoutSeconds = n
	case "llm.refused_retry_max_seconds":

		n := 0
		if v != nil {
			got, err := changeInteger(key, v)
			if err != nil {
				return true, err
			}
			n = got
		}
		if err := validRefusedRetryMax(n); err != nil {
			return true, err
		}
		cfg.LLM.RefusedRetryMaxSeconds = n
	case "llm.model_list_timeout_seconds", "llm.model_list_cache_seconds":

		if _, err := tableNumber(cfg, key, v, changeInteger); err != nil {
			return true, err
		}
	case "llm.timeout_seconds", "llm.retries", "llm.retry_backoff_ms":

		changed, err := tableNumber(cfg, key, v, changeInteger)
		if err != nil {
			return true, err
		}
		c.llmChanged = c.llmChanged || changed
	default:
		return false, nil
	}
	return true, nil
}

func (c *configChange) changeDashboardBind(key string, v any) (bool, error) {
	cfg := c.cfg
	switch key {
	case "dashboard.host":
		s, err := changeString(key, v)
		if err != nil {
			return true, err
		}
		if s == "" {
			return true, fmt.Errorf("dashboard.host: empty (use 127.0.0.1 for loopback-only)")
		}
		cfg.Dashboard.Host = s
		if !dashboard.IsLoopback(s) {
			cfg.Dashboard.TLS = true
		}
		c.restart = append(c.restart, key)
	case "dashboard.tls":
		b, ok := v.(bool)
		if !ok {
			return true, fmt.Errorf("dashboard.tls: want a boolean")
		}
		if !b && !dashboard.IsLoopback(cfg.Dashboard.Host) {
			return true, fmt.Errorf("dashboard.tls: a bind on %s serves TLS — plain HTTP across a network publishes the conversation; bind loopback for plain HTTP", cfg.Dashboard.Host)
		}
		cfg.Dashboard.TLS = b
		c.restart = append(c.restart, key)

	case "dashboard.expert":
		b, ok := v.(bool)
		if !ok {
			return true, fmt.Errorf("dashboard.expert: want a boolean")
		}
		cfg.Dashboard.Expert = b
	case "dashboard.carried_idle_seconds":

		n, err := changeInteger(key, v)
		if err != nil {
			return true, err
		}
		if n != 0 && (n < dashboard.MinCarriedIdleSeconds || n > dashboard.MaxCarriedIdleSeconds) {
			return true, fmt.Errorf("dashboard.carried_idle_seconds: 0 takes the default (%d); otherwise %d to %d", dashboard.DefaultCarriedIdleSeconds, dashboard.MinCarriedIdleSeconds, dashboard.MaxCarriedIdleSeconds)
		}
		cfg.Dashboard.CarriedIdleSeconds = n
		c.restart = append(c.restart, key)
	case "dashboard.notices_off_dashboard":
		b, ok := v.(bool)
		if !ok {
			return true, fmt.Errorf("dashboard.notices_off_dashboard: want a boolean")
		}
		cfg.Dashboard.NoticesOffDashboard, c.noticesOn = b, b
	case "dashboard.port":
		n, err := changeInteger(key, v)
		if err != nil {
			return true, err
		}
		if err := validDashboardPort(n); err != nil {
			return true, err
		}
		cfg.Dashboard.Port = n
		c.restart = append(c.restart, key)
	default:
		return false, nil
	}
	return true, nil
}

func (c *configChange) changeDashboardLimits(key string, v any) (bool, error) {
	cfg := c.cfg
	switch key {
	case "dashboard.access_code_seconds":

		n, err := changeInteger(key, v)
		if err != nil {
			return true, err
		}
		if n != 0 && (n < dashboard.MinAccessCodeSeconds || n > dashboard.MaxAccessCodeSeconds) {
			return true, fmt.Errorf("dashboard.access_code_seconds: 0 takes the default (%d); otherwise %d to %d", dashboard.DefaultAccessCodeSeconds, dashboard.MinAccessCodeSeconds, dashboard.MaxAccessCodeSeconds)
		}
		cfg.Dashboard.AccessCodeSeconds = n
	case "dashboard.refused_pauses":

		n, err := changeInteger(key, v)
		if err != nil {
			return true, err
		}
		if n != 0 && (n < dashboard.MinRefusedPauses || n > dashboard.MaxRefusedPauses) {
			return true, fmt.Errorf("dashboard.refused_pauses: 0 takes the default (%d); otherwise %d to %d", dashboard.DefaultRefusedPauses, dashboard.MinRefusedPauses, dashboard.MaxRefusedPauses)
		}
		cfg.Dashboard.RefusedPauses = n
	case "dashboard.stranger_body_seconds":

		n, err := changeInteger(key, v)
		if err != nil {
			return true, err
		}
		if n != 0 && (n < dashboard.MinStrangerBodySeconds || n > dashboard.MaxStrangerBodySeconds) {
			return true, fmt.Errorf("dashboard.stranger_body_seconds: 0 takes the default (%d); otherwise %d to %d", dashboard.DefaultStrangerBodySeconds, dashboard.MinStrangerBodySeconds, dashboard.MaxStrangerBodySeconds)
		}
		cfg.Dashboard.StrangerBodySeconds = n
	case "dashboard.start_wait_seconds", "dashboard.port_search_span":

		n, err := changeInteger(key, v)
		if err != nil {
			return true, err
		}
		unset, least, most := install.DefaultStartWaitSeconds, install.MinStartWaitSeconds, install.MaxStartWaitSeconds
		if key == "dashboard.port_search_span" {
			unset, least, most = install.DefaultPortSearchSpan, install.MinPortSearchSpan, install.MaxPortSearchSpan
		}
		if n != 0 && (n < least || n > most) {
			return true, fmt.Errorf("%s: 0 takes the default (%d); otherwise %d to %d", key, unset, least, most)
		}
		if key == "dashboard.port_search_span" {
			cfg.Dashboard.PortSearchSpan = n
		} else {
			cfg.Dashboard.StartWaitSeconds = n
		}
	case "dashboard.unsigned_requests_per_second", "dashboard.unsigned_request_burst":

		n, err := changeInteger(key, v)
		if err != nil {
			return true, err
		}
		unset, least, most := dashboard.DefaultUnsignedRequestsPerSecond, dashboard.MinUnsignedRequestsPerSecond, dashboard.MaxUnsignedRequestsPerSecond
		if key == "dashboard.unsigned_request_burst" {
			unset, least, most = dashboard.DefaultUnsignedRequestBurst, dashboard.MinUnsignedRequestBurst, dashboard.MaxUnsignedRequestBurst
		}
		if n != 0 && (n < least || n > most) {
			return true, fmt.Errorf("%s: 0 takes the default (%d); otherwise %d to %d", key, unset, least, most)
		}
		if key == "dashboard.unsigned_request_burst" {
			cfg.Dashboard.UnsignedRequestBurst = n
		} else {
			cfg.Dashboard.UnsignedRequestsPerSecond = n
		}
	case "dashboard.refusal_lines_per_minute":

		n, err := changeInteger(key, v)
		if err != nil {
			return true, err
		}
		if n != 0 && (n < dashboard.MinRefusalLinesPerMinute || n > dashboard.MaxRefusalLinesPerMinute) {
			return true, fmt.Errorf("%s: 0 takes the default (%d); otherwise %d to %d", key, dashboard.DefaultRefusalLinesPerMinute, dashboard.MinRefusalLinesPerMinute, dashboard.MaxRefusalLinesPerMinute)
		}
		cfg.Dashboard.RefusalLinesPerMinute = n
	case "dashboard.page_ticket_seconds", "dashboard.page_tickets":

		n, err := changeInteger(key, v)
		if err != nil {
			return true, err
		}
		unset, least, most := dashboard.DefaultPageTicketSeconds, dashboard.MinPageTicketSeconds, dashboard.MaxPageTicketSeconds
		if key == "dashboard.page_tickets" {
			unset, least, most = dashboard.DefaultPageTickets, dashboard.MinPageTickets, dashboard.MaxPageTickets
		}
		if n != 0 && (n < least || n > most) {
			return true, fmt.Errorf("%s: 0 takes the default (%d); otherwise %d to %d", key, unset, least, most)
		}
		if key == "dashboard.page_tickets" {
			cfg.Dashboard.PageTickets = n
		} else {
			cfg.Dashboard.PageTicketSeconds = n
		}
	default:
		return false, nil
	}
	return true, nil
}

func (c *configChange) changeDashboardPages(key string, v any) (bool, error) {
	cfg := c.cfg
	switch key {
	case "dashboard.record.page_rows", "dashboard.record.first_view_bytes":

		n, err := changeInteger(key, v)
		if err != nil {
			return true, err
		}
		unset, least, most := dashboard.DefaultRecordPageRows, dashboard.MinRecordPageRows, dashboard.MaxRecordPageRows
		if key == "dashboard.record.first_view_bytes" {
			unset, least, most = dashboard.DefaultRecordFirstViewBytes, dashboard.MinRecordFirstViewBytes, dashboard.MaxRecordFirstViewBytes
		}
		if n != 0 && (n < least || n > most) {
			return true, fmt.Errorf("%s: 0 takes the default (%d); otherwise %d to %d", key, unset, least, most)
		}
		if key == "dashboard.record.first_view_bytes" {
			cfg.Dashboard.Record.FirstViewBytes = n
		} else {
			cfg.Dashboard.Record.PageRows = n
		}
	case "dashboard.sent_requests.kept":

		n, err := changeInteger(key, v)
		if err != nil {
			return true, err
		}
		if n < dashboard.MinSentKept || n > dashboard.MaxSentKept {
			return true, fmt.Errorf("%s: %d to %d (0 keeps none)", key, dashboard.MinSentKept, dashboard.MaxSentKept)
		}
		cfg.Dashboard.SentRequests.Kept = &n
	case "dashboard.sent_requests.max_bytes":
		n, err := changeInteger(key, v)
		if err != nil {
			return true, err
		}
		if n != 0 && (n < dashboard.MinSentMaxBytes || n > dashboard.MaxSentMaxBytes) {
			return true, fmt.Errorf("%s: 0 takes the default (%d); otherwise %d to %d", key, dashboard.DefaultSentMaxBytes, dashboard.MinSentMaxBytes, dashboard.MaxSentMaxBytes)
		}
		cfg.Dashboard.SentRequests.MaxBytes = n

	case "dashboard.channels":
		b, ok := v.(bool)
		if !ok {
			return true, fmt.Errorf("dashboard.channels: want a boolean")
		}
		cfg.Dashboard.Channels = &b
	case "dashboard.direct_wait_ms", "dashboard.direct_ready_allowance_ms", "dashboard.channel_sessions", "dashboard.channel_queue_bytes", "dashboard.channel_stall_ms":
		n, err := changeInteger(key, v)
		if err != nil {
			return true, err
		}
		bounds := map[string][3]int{
			"dashboard.direct_wait_ms":            {dashboard.DefaultDirectWaitMS, dashboard.MinDirectWaitMS, dashboard.MaxDirectWaitMS},
			"dashboard.direct_ready_allowance_ms": {dashboard.DefaultDirectReadyAllowanceMS, dashboard.MinDirectReadyAllowanceMS, dashboard.MaxReadyAllowanceMS},
			"dashboard.channel_sessions":          {dashboard.DefaultChannelSessions, dashboard.MinChannelSessions, dashboard.MaxChannelSessions},
			"dashboard.channel_queue_bytes":       {dashboard.DefaultChannelQueueBytes, dashboard.MinChannelQueueBytes, dashboard.MaxChannelQueueBytes},
			"dashboard.channel_stall_ms":          {dashboard.DefaultChannelStallMS, dashboard.MinChannelStallMS, dashboard.MaxChannelStallMS},
		}[key]
		if n != 0 && (n < bounds[1] || n > bounds[2]) {
			return true, fmt.Errorf("%s: 0 takes the default (%d); otherwise %d to %d", key, bounds[0], bounds[1], bounds[2])
		}
		switch key {
		case "dashboard.direct_wait_ms":
			cfg.Dashboard.DirectWaitMS = n
		case "dashboard.direct_ready_allowance_ms":
			cfg.Dashboard.DirectReadyAllowanceMS = n
		case "dashboard.channel_sessions":
			cfg.Dashboard.ChannelSessions = n
		case "dashboard.channel_queue_bytes":
			cfg.Dashboard.ChannelQueueBytes = n
		default:
			cfg.Dashboard.ChannelStallMS = n
		}
	case "dashboard.ice_servers":

		var list *[]dashboard.ICEServer
		if v != nil {
			raw, err := json.Marshal(v)
			if err != nil {
				return true, fmt.Errorf("dashboard.ice_servers: %w", err)
			}
			var servers []dashboard.ICEServer
			if err := json.Unmarshal(raw, &servers); err != nil {
				return true, fmt.Errorf("dashboard.ice_servers: want a list of servers, each with urls, or null to follow the relay")
			}
			if err := dashboard.CheckICEServers(servers); err != nil {
				return true, err
			}
			list = &servers
		}
		cfg.Dashboard.ICEServers = list
	default:
		return false, nil
	}
	return true, nil
}

func (c *configChange) changeTools(key string, v any) (bool, error) {
	cfg := c.cfg
	switch key {
	case "tools.shell_windows_utf8":

		if v == nil {
			cfg.Tools.ShellWindowsUTF8 = nil
			break
		}
		b, ok := v.(bool)
		if !ok {
			return true, fmt.Errorf("tools.shell_windows_utf8: want a boolean, or null for the default (on)")
		}
		cfg.Tools.ShellWindowsUTF8 = &b
	default:
		return false, nil
	}
	return true, nil
}

func (c *configChange) changeAgency(key string, v any) (bool, error) {
	cfg := c.cfg
	switch key {
	case "agency.prefer_local_for_roles":

		b, ok := v.(bool)
		if !ok {
			return true, fmt.Errorf("agency.prefer_local_for_roles: want a boolean")
		}
		cfg.Agency.PreferLocalForRoles = b
	default:
		return false, nil
	}
	return true, nil
}

func (c *configChange) changeCertificate(key string, v any) (bool, error) {
	cfg := c.cfg
	switch key {

	case "certificate.route_mode", "certificate.relay_endpoint":
		s, err := changeString(key, v)
		if err != nil {
			return true, err
		}
		s = strings.TrimSpace(s)
		if key == "certificate.route_mode" {
			c.routeChanged = c.routeChanged || s != cfg.Certificate.RouteMode
			cfg.Certificate.RouteMode = s
		} else {
			c.routeChanged = c.routeChanged || s != cfg.Certificate.RelayEndpoint
			cfg.Certificate.RelayEndpoint = s
		}

	case "certificate.prepare", "certificate.prepare_certificate":
		b, ok := v.(bool)
		if !ok {
			return true, fmt.Errorf("%s: want a boolean", key)
		}
		if key == "certificate.prepare" {
			cfg.Certificate.Prepare = &b
		} else {
			cfg.Certificate.PrepareCertificate = b
		}

		c.prepareChanged = true

	case "certificate.relay_ping_seconds", "certificate.relay_backoff_base_ms", "certificate.relay_backoff_max_ms", "certificate.relay_answer_seconds",
		"certificate.relay_carried_max", "certificate.relay_attaches_per_second", "certificate.relay_attach_burst":
		n, err := changeInteger(key, v)
		if err != nil {
			return true, err
		}
		if err := publicname.CheckRelayTuning(key, n); err != nil {
			return true, err
		}
		switch key {
		case "certificate.relay_ping_seconds":
			cfg.Certificate.RelayPingSeconds = n
		case "certificate.relay_backoff_base_ms":
			cfg.Certificate.RelayBackoffBaseMS = n
		case "certificate.relay_backoff_max_ms":
			cfg.Certificate.RelayBackoffMaxMS = n
		case "certificate.relay_answer_seconds":
			cfg.Certificate.RelayAnswerSeconds = n
		case "certificate.relay_carried_max":
			cfg.Certificate.RelayCarriedMax = n
		case "certificate.relay_attaches_per_second":
			cfg.Certificate.RelayAttachesPerSecond = n
		default:
			cfg.Certificate.RelayAttachBurst = n
		}
		c.relayTuned = true

	case "certificate.direct_addresses":
		var list *[]string
		if v != nil {
			raw, ok := v.([]any)
			if !ok {
				return true, fmt.Errorf("certificate.direct_addresses: want a list of IP addresses, or null to work them out")
			}
			out := make([]string, 0, len(raw))
			for _, e := range raw {
				s, ok := e.(string)
				if !ok {
					return true, fmt.Errorf("certificate.direct_addresses: want a list of IP addresses, or null to work them out")
				}
				out = append(out, strings.TrimSpace(s))
			}
			if err := publicname.CheckDirectAddresses(out); err != nil {
				return true, err
			}
			list = &out
		}
		c.routeChanged = c.routeChanged || !reflect.DeepEqual(cfg.Certificate.DirectAddresses, list)
		cfg.Certificate.DirectAddresses = list
	default:
		return false, nil
	}
	return true, nil
}

func (c *configChange) changeLogs(key string, v any) (bool, error) {
	cfg := c.cfg
	switch key {
	case "logs.dir":
		s, err := changeString(key, v)
		if err != nil {
			return true, err
		}
		cfg.Logs.Dir = s
		c.restart = append(c.restart, key)
	case "logs.max_backups":
		n, err := changeInteger(key, v)
		if err != nil {
			return true, err
		}
		if n < -1 {
			return true, fmt.Errorf("logs.max_backups: -1 keeps all, 0 uses the default (9), a positive number is the cap")
		}
		cfg.Logs.MaxBackups = n
		c.restart = append(c.restart, key)
	case "logs.compress_days":
		n, err := changeInteger(key, v)
		if err != nil {
			return true, err
		}
		if n < -1 {
			return true, fmt.Errorf("logs.compress_days: -1 never compresses, 0 uses the default (7), a positive number is the age in days")
		}
		cfg.Logs.CompressDays = n
		c.restart = append(c.restart, key)
	case "logs.max_days":
		n, err := changeInteger(key, v)
		if err != nil {
			return true, err
		}
		if n < -1 {
			return true, fmt.Errorf("logs.max_days: -1 turns the day floor off (the count decides alone), 0 uses the default (30), a positive number is the age in days")
		}
		cfg.Logs.MaxDays = n
		c.restart = append(c.restart, key)
	case "logs.max_bytes":

		n := 0
		if v != nil {
			got, err := changeInteger(key, v)
			if err != nil {
				return true, err
			}
			n = got
		}
		if err := validLogMaxBytes(int64(n)); err != nil {
			return true, err
		}
		cfg.Logs.MaxBytes = int64(n)
		c.logsChanged = true
		c.restart = append(c.restart, key)
	case "logs.max_total_bytes":

		n := 0
		if v != nil {
			got, err := changeInteger(key, v)
			if err != nil {
				return true, err
			}
			n = got
		}
		cfg.Logs.MaxTotalBytes = int64(n)
		c.logsChanged = true
		c.restart = append(c.restart, key)
	default:
		return false, nil
	}
	return true, nil
}

func (c *configChange) changeMaintenance(key string, v any) (bool, error) {
	cfg := c.cfg
	switch key {
	case "maintenance.enabled":

		b, ok := v.(bool)
		if !ok {
			return true, fmt.Errorf("maintenance.enabled: must be a boolean")
		}
		cfg.Maintenance.Enabled = &b
	case "maintenance.backup_keep":
		n, err := changeInteger(key, v)
		if err != nil {
			return true, err
		}
		if n < 1 || n > 365 {
			return true, fmt.Errorf("maintenance.backup_keep: between 1 and 365 daily snapshots (each holds the whole database)")
		}
		cfg.Maintenance.BackupKeep = n
	case "maintenance.on_demand_spacing_seconds":
		n, err := changeInteger(key, v)
		if err != nil {
			return true, err
		}
		if n < 0 || n > 86400 {
			return true, fmt.Errorf("maintenance.on_demand_spacing_seconds: 0 takes the default (600); at most 86400")
		}
		cfg.Maintenance.OnDemandSpacingSeconds = n
	case "maintenance.restore_upload_idle_seconds":

		n, err := changeInteger(key, v)
		if err != nil {
			return true, err
		}
		if n < 0 || n > 86400 {
			return true, fmt.Errorf("maintenance.restore_upload_idle_seconds: 0 takes the default (120); at most 86400")
		}
		cfg.Maintenance.RestoreUploadIdleSeconds = n
	default:
		return false, nil
	}
	return true, nil
}

func (c *configChange) changePluginsCatalog(key string, v any) (bool, error) {
	cfg := c.cfg
	switch key {
	case "plugins.autoload":
		s, err := changeString(key, v)
		if err != nil {
			return true, err
		}
		switch s {
		case "none", "T0", "T1", "T2", "T3":
		default:
			return true, fmt.Errorf("plugins.autoload: %q is not a level (none, T0, T1, T2, T3)", s)
		}
		if s != cfg.Plugins.Autoload {
			cfg.Plugins.Autoload = s
			c.pluginsChanged = true
		}
	case "plugins.catalog_url":
		s, err := changeString(key, v)
		if err != nil {
			return true, err
		}
		s = strings.TrimSpace(s)
		if err := plugincatalog.CheckURL(s); err != nil {
			return true, fmt.Errorf("plugins.catalog_url: %w", err)
		}
		if s != cfg.Plugins.CatalogURL {
			cfg.Plugins.CatalogURL = s
			c.catalogChanged = true
		}
	case "plugins.catalog_refresh_minutes":

		n, err := changeInteger(key, v)
		if err != nil {
			return true, err
		}
		if n != 0 && (n < plugincatalog.MinRefreshMinutes || n > plugincatalog.MaxRefreshMinutes) {
			return true, fmt.Errorf("plugins.catalog_refresh_minutes: 0 takes the default (%d); otherwise %d to %d", plugincatalog.DefaultRefreshMinutes, plugincatalog.MinRefreshMinutes, plugincatalog.MaxRefreshMinutes)
		}
		if n != cfg.Plugins.CatalogRefreshMinutes {
			cfg.Plugins.CatalogRefreshMinutes = n
			c.catalogChanged = true
		}
	default:
		return false, nil
	}
	return true, nil
}

func (c *configChange) changePluginsRuntime(key string, v any) (bool, error) {
	cfg := c.cfg
	switch key {

	case "plugins.runtime.max_installed_bytes", "plugins.runtime.max_file_bytes", "plugins.runtime.max_compressed_bytes":

		n := 0
		if v != nil {
			got, err := changeInteger(key, v)
			if err != nil {
				return true, err
			}
			n = got
		}
		if n < 0 {
			return true, fmt.Errorf("%s: must be positive, or 0 to clear it so that free disk decides", key)
		}
		if retiredByteDefault(key, int64(n)) {
			return true, fmt.Errorf("%s: %d (%d MiB) was the former default, which every identity's file was given and is read as not set; to hold the ceiling near it, set another value, such as %d MiB or %d MiB, or clear it so that free disk decides", key, n, n>>20, n>>20-1, n>>20+1)
		}
		r := &cfg.Plugins.Runtime
		switch key {
		case "plugins.runtime.max_installed_bytes":
			r.MaxInstalledBytes = int64(n)
		case "plugins.runtime.max_file_bytes":
			r.MaxFileBytes = int64(n)
		case "plugins.runtime.max_compressed_bytes":
			r.MaxCompressedBytes = int64(n)
		}
		c.limitsChanged = true
	case "plugins.runtime.max_files", "plugins.runtime.max_depth", "plugins.runtime.roots_kept":

		n, err := changeInteger(key, v)
		if err != nil {
			return true, err
		}
		if n <= 0 {
			return true, fmt.Errorf("%s: must be positive", key)
		}
		r := &cfg.Plugins.Runtime
		switch key {
		case "plugins.runtime.max_files":
			r.MaxFiles = n
		case "plugins.runtime.max_depth":
			r.MaxDepth = n
		case "plugins.runtime.roots_kept":
			r.RootsKept = n
		}
		c.limitsChanged = true
	case "plugins.runtime.hardware_query_ms":

		n := 0
		if v != nil {
			got, err := changeInteger(key, v)
			if err != nil {
				return true, err
			}
			n = got
		}
		if err := validHardwareQueryMs(n); err != nil {
			return true, err
		}
		cfg.Plugins.Runtime.HardwareQueryMs = n
		c.limitsChanged = true
	default:
		return false, nil
	}
	return true, nil
}

func (c *configChange) changeSpeech(key string, v any) (bool, error) {
	cfg := c.cfg
	switch key {

	case "speech.stt.monthly_minutes", "speech.tts.monthly_characters":
		n := 0
		if v != nil {
			got, err := changeInteger(key, v)
			if err != nil {
				return true, err
			}
			n = got
		}
		if n < 0 {
			return true, fmt.Errorf("%s: a ceiling cannot be negative", key)
		}
		if n > ceilingBound {
			return true, fmt.Errorf("%s: a ceiling of %d is past any bill; %d is the most it can be", key, n, ceilingBound)
		}
		if key == "speech.stt.monthly_minutes" {
			cfg.Speech.STT.MonthlyMinutes = n
		} else {
			cfg.Speech.TTS.MonthlyCharacters = n
		}

	case "speech.open_wait_seconds":
		n := 0
		if v != nil {
			got, err := changeInteger(key, v)
			if err != nil {
				return true, err
			}
			n = got
		}
		if err := validVoiceOpenWait(n); err != nil {
			return true, err
		}
		cfg.Speech.OpenWaitSeconds = n

	case "speech.heard_history.capacity", "speech.heard_history.retention_seconds",
		"speech.heard_history.text_bytes", "speech.heard_history.page_rows":
		hs, _ := heardSettingFor(key)
		n := 0
		if v != nil {
			got, err := changeInteger(key, v)
			if err != nil {
				return true, err
			}
			n = got
		}
		if err := hs.check(n); err != nil {
			return true, err
		}
		*hs.field(&cfg.Speech.HeardHistory) = n
	case "speech.stt.provider", "speech.stt.model", "speech.stt.language",
		"speech.tts.provider", "speech.tts.model", "speech.tts.voice":
		s, err := changeString(key, v)
		if err != nil {
			return true, err
		}
		s = strings.TrimSpace(s)
		switch key {
		case "speech.stt.provider":
			cfg.Speech.STT.Provider = s
		case "speech.stt.model":
			cfg.Speech.STT.Model = s
		case "speech.stt.language":
			cfg.Speech.STT.Language = s
		case "speech.tts.provider":
			cfg.Speech.TTS.Provider = s
		case "speech.tts.model":
			cfg.Speech.TTS.Model = s
		case "speech.tts.voice":
			cfg.Speech.TTS.Voice = s
		}
		if strings.HasPrefix(key, "speech.stt.") {
			c.sttChanged = true
		} else {
			c.ttsChanged = true
		}
	default:
		return false, nil
	}
	return true, nil
}

func (c *configChange) changeSpeechVoices(key string, v any) (bool, error) {
	cfg := c.cfg
	switch key {

	case "speech.operator_speakers":
		if add, ok := v.(voiceToName); ok {
			v = cfg.Speech.OperatorSpeakers
			if !slices.Contains(cfg.Speech.OperatorSpeakers, string(add)) {
				v = append(slices.Clone(cfg.Speech.OperatorSpeakers), string(add))
			}
		}
		ids, err := operatorSpeakersFromChange(v)
		if err != nil {
			return true, fmt.Errorf("%s: %w", key, err)
		}
		cfg.Speech.OperatorSpeakers = ids

	case "speech.speakers":
		pol, err := speakerPolicyFromChange(v)
		if err != nil {
			return true, fmt.Errorf("%s: %w", key, err)
		}
		pol.Revision = cfg.Speech.Speakers.Revision + 1
		cfg.Speech.Speakers = pol

	case "speech.mode":
		m, err := voiceModeFromChange(v, cfg.Speech.Mode)
		if err != nil {
			return true, fmt.Errorf("%s: %w", key, err)
		}
		m.Revision = cfg.Speech.Mode.Revision + 1
		cfg.Speech.Mode = m
	default:
		return false, nil
	}
	return true, nil
}

func (c *configChange) changeMemory(key string, v any) (bool, error) {
	cfg := c.cfg
	switch key {

	case meaningSourceKey:
		choice, err := changeString(key, v)
		if err != nil {
			return true, err
		}
		if err := validMeaningChoice(choice); err != nil {
			return true, fmt.Errorf("%s: %w", key, err)
		}
		if id, isPlugin := strings.CutPrefix(choice, meaningChoicePlugin); isPlugin {
			running := false
			for _, ap := range c.a.embeddingsPlugins() {
				running = running || ap.ID == id
			}
			if !running {
				return true, fmt.Errorf("%s: %s is not running as a source of vectors (the dashboard's Plugins view)", key, id)
			}
		}
		cfg.Memory.MeaningSource = choice
	default:
		return false, nil
	}
	return true, nil
}

func (c *configChange) changeWitness(key string, v any) (bool, error) {
	cfg := c.cfg
	switch key {
	case "witness.request_bytes_max":
		if err := applyWitnessChange(cfg, key, v, changeString, changeInteger, &c.allowance); err != nil {
			return true, err
		}
	case "witness.url", "witness.interval_events", "witness.ask_again_seconds", "witness.platform_pubkey_path", "witness.tls_spki_sha256":
		if err := applyWitnessChange(cfg, key, v, changeString, changeInteger, &c.allowance); err != nil {
			return true, err
		}
		c.restart = append(c.restart, key)
	default:
		return false, nil
	}
	return true, nil
}

func (c *configChange) changeGenesis(key string, v any) (bool, error) {
	cfg := c.cfg
	switch key {
	case "genesis.server_url":
		s, err := changeString(key, v)
		if err != nil {
			return true, err
		}
		cfg.Genesis.ServerURL = s
		c.restart = append(c.restart, key)
	case "genesis.firewall_url":
		s, err := changeString(key, v)
		if err != nil {
			return true, err
		}
		cfg.Genesis.FirewallURL = s
		c.restart = append(c.restart, key)
	case "genesis.fetch_attempts", "genesis.fetch_timeout_ms", "genesis.ring5_retry_seconds":

		n := 0
		if v != nil {
			got, err := changeInteger(key, v)
			if err != nil {
				return true, err
			}
			n = got
		}
		g := cfg.Genesis
		switch key {
		case "genesis.fetch_attempts":
			g.FetchAttempts = n
		case "genesis.fetch_timeout_ms":
			g.FetchTimeoutMs = n
		default:
			g.Ring5RetrySeconds = n
		}
		if err := validGenesisPatience(g); err != nil {
			return true, err
		}
		cfg.Genesis = g
		c.restart = append(c.restart, key)
	case "genesis.bootstrap_url":
		s, err := changeString(key, v)
		if err != nil {
			return true, err
		}
		cfg.Genesis.BootstrapURL = s
		c.restart = append(c.restart, key)
	default:
		return false, nil
	}
	return true, nil
}

func (c *configChange) changePrompt(key string, v any) (bool, error) {
	cfg := c.cfg
	switch key {
	case "prompt.max_tokens", "prompt.max_tool_result_chars":

		if _, err := tableNumber(cfg, key, v, changeInteger); err != nil {
			return true, err
		}
		c.restart = append(c.restart, key)
	case "prompt.recent_turns":
		n, err := changeInteger(key, v)
		if err != nil {
			return true, err
		}
		if n <= 0 {
			return true, fmt.Errorf("prompt.recent_turns: must be positive")
		}
		cfg.Prompt.RecentTurns = n
		c.restart = append(c.restart, key)
	case "prompt.pulse_interval_seconds":
		n, err := changeInteger(key, v)
		if err != nil {
			return true, err
		}
		if n < 30 {
			return true, fmt.Errorf("prompt.pulse_interval_seconds: minimum 30 (a faster pulse is a busier life)")
		}
		cfg.Prompt.PulseIntervalSeconds = n
		c.restart = append(c.restart, key)
	default:
		return false, nil
	}
	return true, nil
}

func (c *configChange) changeTimezone(key string, v any) (bool, error) {
	cfg := c.cfg
	switch key {
	case "timezone":
		s, err := changeString(key, v)
		if err != nil {
			return true, err
		}
		if s != "" {
			if _, err := timeLoadLocation(s); err != nil {
				return true, fmt.Errorf("timezone: unknown (%s)", s)
			}
		}
		cfg.Timezone = s

		c.cognitionChanged = true
	default:
		return false, nil
	}
	return true, nil
}

func (c *configChange) changeContacts(key string, v any) (bool, error) {
	cfg := c.cfg
	switch key {

	case "contacts":
		list, err := contactsFromChange(v)
		if err != nil {
			return true, err
		}
		cfg.Contacts, cfg.contactsPresent = list, true
		c.contactsChanged = true
	default:
		return false, nil
	}
	return true, nil
}

func (c *configChange) changeUpdates(key string, v any) (bool, error) {
	cfg := c.cfg
	switch key {

	case "updates.automatic":
		b, ok := v.(bool)
		if !ok {
			return true, fmt.Errorf("updates.automatic: want a boolean")
		}
		cfg.Updates.Automatic = b

	default:
		return false, nil
	}
	return true, nil
}
