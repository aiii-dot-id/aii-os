package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/aiii-dot-id/aii-os/internal/install"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
	"github.com/aiii-dot-id/aii-os/internal/broker"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/oswall"
	"github.com/aiii-dot-id/aii-os/internal/pluginfacility"
	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
	"github.com/aiii-dot-id/aii-os/internal/store"
	"github.com/aiii-dot-id/aii-os/internal/tools"
	"github.com/aiii-dot-id/aii-os/internal/updates"
)

func LoadConfig(path string) (*Config, error) {
	cfg, err := ReadConfig(path)
	if !errors.Is(err, fs.ErrNotExist) {
		return cfg, err
	}

	loadedFrom := path
	if path == "" {
		loadedFrom = install.ConfigPathIn("")
	}
	logsink.Info("config.start", "no config found — creating the default, FIRSTBOOT")
	cfg = defaultConfig()
	cfg.SourcePath = loadedFrom

	if _, err := saveConfig(cfg); err != nil {
		return nil, fmt.Errorf("cannot write default config: %w", err)
	}
	return cfg, nil
}

func ReadConfig(path string) (*Config, error) {
	data, err := readConfigBytes(path)
	if err != nil {
		return nil, err
	}
	return decodeConfig(path, data)
}

func readConfigBytes(path string) ([]byte, error) {
	data, err := atomicfile.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) && install.UnderAFile(path) {

		return nil, fmt.Errorf("read config: %s is a file, not the folder that holds %s", filepath.Dir(path), filepath.Base(path))
	}
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	return data, nil
}

func decodeConfig(loadedFrom string, data []byte) (*Config, error) {
	cfg, said, err := decodeConfigSaying(loadedFrom, data)
	for _, sentence := range said {
		logsink.Warn("config.decision", "%s: %s", loadedFrom, sentence)
	}
	return cfg, err
}

func decodeConfigSaying(loadedFrom string, data []byte) (cfg *Config, said []string, err error) {
	c, said, err := decodeConfigRules(loadedFrom, data)
	if err != nil {
		return nil, said, err
	}
	c.stated, err = json.Marshal(c)
	if err != nil {
		return nil, said, fmt.Errorf("marshal config: %w", err)
	}
	return c, said, nil
}

func applyDerivedAgency(cfg *Config, data []byte) {
	agency := namedInSection(data, "agency")
	cfg.agencyQueueWorkersStated = agency["queue_workers"]
	cfg.agencySubagentMaxToolRoundsStated = agency["subagent_max_tool_rounds"]
	if !agency["queue_workers"] && agency["max_parallel_subagents"] {
		cfg.Agency.QueueWorkers = defaultQueueWorkers(cfg.Agency.MaxParallelSubagents)
	}
	if !agency["subagent_max_tool_rounds"] && (cfg.Agency.MaxToolRounds.Unlimited || cfg.Agency.MaxToolRounds.N > 0) && cfg.Agency.SubagentMaxToolRounds.Above(cfg.Agency.MaxToolRounds) {
		cfg.Agency.SubagentMaxToolRounds = cfg.Agency.MaxToolRounds
	}
}

func decodeConfigRules(loadedFrom string, data []byte) (_ *Config, said []string, _ error) {

	cfg := *defaultConfig()

	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&cfg); err != nil {
		return nil, said, fmt.Errorf("cannot parse config: %w", err)
	}
	if len(bytes.TrimSpace(data[decoder.InputOffset():])) != 0 {
		return nil, said, fmt.Errorf("cannot parse config: trailing data")
	}

	applyDerivedAgency(&cfg, data)
	said = append(said, applyRuled(&cfg)...)

	cfg.SourcePath = loadedFrom
	if !store.ValidDatabaseFormat(cfg.Identity.DBFormat) {
		return nil, said, fmt.Errorf("identity.db_format must be empty, sqlite, or zstd")
	}
	if err := validMeaningChoice(cfg.Memory.MeaningSource); err != nil {
		return nil, said, fmt.Errorf("%s: %w", meaningSourceKey, err)
	}
	if _, err := cfg.Plugins.Runtime.startupCeiling(); err != nil {
		return nil, said, fmt.Errorf("plugins.runtime.max_startup_ms: %w", err)
	}
	if cfg.Plugins.Runtime.SlowStorageCallMs < 0 {
		return nil, said, fmt.Errorf("plugins.runtime.slow_storage_call_ms must be zero (take the default) or positive")
	}
	if err := validHardwareQueryMs(cfg.Plugins.Runtime.HardwareQueryMs); err != nil {
		return nil, said, err
	}
	if err := validMaxMemories(cfg.Plugins.Runtime.MaxMemories); err != nil {
		return nil, said, err
	}
	if err := validReplacedMemoryDays(cfg.Plugins.Runtime.ReplacedMemoryDays); err != nil {
		return nil, said, err
	}
	if cfg.Plugins.Runtime.MaxInputSchemaBytes < 0 {
		return nil, said, fmt.Errorf("plugins.runtime.max_input_schema_bytes must be zero (take the default, %d) or positive", pluginhost.DefaultMaxInputSchemaBytes)
	}
	if cfg.Plugins.Runtime.MaxInflightReceipts < 0 {
		return nil, said, fmt.Errorf("plugins.runtime.max_inflight_receipts must be zero (take the default, %d) or positive", broker.DefaultMaxInflightReceipts)
	}
	if err := validRefusedRetryMax(cfg.LLM.RefusedRetryMaxSeconds); err != nil {
		return nil, said, err
	}
	if err := validFailover(cfg.LLM); err != nil {
		return nil, said, err
	}
	if err := validLogMaxBytes(cfg.Logs.MaxBytes); err != nil {
		return nil, said, err
	}
	if err := validLogMaxTotalBytes(cfg.Logs.MaxTotalBytes, cfg.Logs.MaxBytes); err != nil {
		return nil, said, err
	}
	if err := validGenesisPatience(cfg.Genesis); err != nil {
		return nil, said, err
	}
	if err := validWitnessAskAgain("witness_server.ask_again_seconds", cfg.Witness); err != nil {
		return nil, said, err
	}
	if err := validStartNumbers(&cfg); err != nil {
		return nil, said, err
	}
	if _, err := updates.APIBase(cfg.Updates.APIURL); err != nil {
		return nil, said, fmt.Errorf("updates.api_url: %w", err)
	}
	if err := validAgentMemory(cfg.Genesis.AgentMemory); err != nil {
		return nil, said, err
	}
	if err := validateDashboardConfig(cfg.Dashboard); err != nil {
		return nil, said, err
	}

	if cfg.Dashboard.ICEServers != nil {
		if err := dashboard.CheckICEServers(*cfg.Dashboard.ICEServers); err != nil {
			return nil, said, err
		}
	}
	if cfg.Dashboard.Files.MaxBytes < 0 || cfg.Dashboard.Files.MaxPerMessage < 0 {
		return nil, said, fmt.Errorf("dashboard.files.max_bytes and dashboard.files.max_per_message must be zero (take the default) or positive")
	}
	for _, ext := range cfg.Dashboard.Files.Types {
		if len(ext) < 2 || ext[0] != '.' || strings.ContainsAny(ext[1:], `./\ `) {
			return nil, said, fmt.Errorf("dashboard.files.types: %q is not an extension: write each with its dot, as in \".pdf\"", ext)
		}
	}
	if err := checkPluginRuntimeConfig(cfg.Plugins.Runtime); err != nil {
		return nil, said, err
	}
	for id, resource := range cfg.Plugins.Resources {
		if _, err := resource.startupTimeout(); err != nil {
			return nil, said, fmt.Errorf("plugins.resources.%s.startup_timeout_ms: %w", id, err)
		}
	}

	if level := cfg.Plugins.Autoload; level != "" {
		if _, _, ok := autoloadTier(level); !ok {
			return nil, said, fmt.Errorf("plugins.autoload: %q is not a level (none, T0, T1, T2, T3)", level)
		}
	}

	if err := validateVoiceMode(cfg.Speech.Mode); err != nil {
		return nil, said, err
	}
	if err := validVoiceOpenWait(cfg.Speech.OpenWaitSeconds); err != nil {
		return nil, said, err
	}

	if err := validateSpeakerPolicy(cfg.Speech.Speakers); err != nil {
		return nil, said, fmt.Errorf("speech.speakers: %w", err)
	}
	if err := validHeardHistory(cfg.Speech.HeardHistory); err != nil {
		return nil, said, err
	}
	if _, err := disabledTools(cfg.Tools.Disabled); err != nil {
		return nil, said, err
	}
	if err := validWallPaths(cfg); err != nil {
		return nil, said, err
	}

	if err := validateDashboardOrigin(cfg.Dashboard.Origin); err != nil {
		return nil, said, err
	}
	switch {
	case cfg.Prompt.RecentTurns <= 0:
		return nil, said, fmt.Errorf("prompt.recent_turns must be positive")
	case cfg.Memory.BackfillSeconds < 0:
		return nil, said, fmt.Errorf("memory.backfill_seconds must be zero (take the default) or positive")
	case cfg.Memory.BackfillRows < 0:
		return nil, said, fmt.Errorf("memory.backfill_rows must be zero (take the default) or positive")
	case cfg.Memory.BackfillLocalSeconds < 0:
		return nil, said, fmt.Errorf("memory.backfill_local_seconds must be zero (take the default) or positive")
	case cfg.Memory.ConversationVectorWindow < 0:
		return nil, said, fmt.Errorf("memory.conversation_vector_window must be zero (take the default) or positive")
	case cfg.Memory.EmbedCueSeconds < 0:
		return nil, said, fmt.Errorf("memory.embed_cue_seconds must be zero (take the default) or positive")
	case cfg.Memory.EmbedMemorySeconds < 0:
		return nil, said, fmt.Errorf("memory.embed_memory_seconds must be zero (take the default) or positive")
	case cfg.Memory.SourceCheckRetrySeconds < 0:
		return nil, said, fmt.Errorf("memory.source_check_retry_seconds must be zero (take the default) or positive")
	case cfg.Memory.ReplyHoldSeconds < 0:
		return nil, said, fmt.Errorf("memory.reply_hold_seconds must be zero (take the default) or positive")
	case cfg.Maintenance.OnDemandSpacingSeconds < 0 || cfg.Maintenance.OnDemandSpacingSeconds > 86400:
		return nil, said, fmt.Errorf("maintenance.on_demand_spacing_seconds must be zero (take the default, 600) or between 1 and 86400")
	case cfg.Maintenance.RestoreUploadIdleSeconds < 0 || cfg.Maintenance.RestoreUploadIdleSeconds > 86400:
		return nil, said, fmt.Errorf("maintenance.restore_upload_idle_seconds must be zero (take the default, 120) or between 1 and 86400")
	case cfg.Prompt.PulseIntervalSeconds < 0:
		return nil, said, fmt.Errorf("prompt.pulse_interval_seconds cannot be negative")
	case cfg.Agency.MaxSubagentDepth < 0:
		return nil, said, fmt.Errorf("agency.max_subagent_depth cannot be negative")
	case cfg.Agency.MaxParallelSubagents < 0:
		return nil, said, fmt.Errorf("agency.max_parallel_subagents cannot be negative")
	case cfg.Agency.SubagentMaxMints <= 0:
		return nil, said, fmt.Errorf("agency.subagent_max_mints must be positive")
	}

	held, err := holdCognition(&cfg)
	if err != nil {
		return nil, said, err
	}
	said = append(said, held...)
	if err := validCognition(cfg); err != nil {
		return nil, said, err
	}

	said = append(said, holdOverrides(&cfg)...)
	return &cfg, said, nil
}

func checkPluginRuntimeConfig(r PluginRuntimeConfig) error {
	if r.AdmissionMemoryReserveBytes < 0 || r.AdmissionMemoryBudgetBytes < 0 || r.MaxConcurrentStarts < 0 {
		return fmt.Errorf("plugins.runtime: admission_memory_reserve_bytes, admission_memory_budget_bytes and max_concurrent_starts must not be negative")
	}
	if err := pluginfacility.CheckDeviceReserve(r.AdmissionDeviceReserveBytes); err != nil {
		return fmt.Errorf("plugins.runtime: %w", err)
	}
	return nil
}

func validWallPaths(cfg Config) error {
	lists := []struct {
		key   string
		paths []string
		under string
	}{
		{"tools.shell_wall_devices", cfg.Tools.ShellWallDevices, "/dev/"},
		{"plugins.native_view", cfg.Plugins.NativeView, ""},
	}
	for _, l := range lists {
		for _, p := range l.paths {
			if !strings.HasPrefix(p, "/") || path.Clean(p) != p {
				return fmt.Errorf("%s: %q is not an absolute path written plainly (no \".\", \"..\" or trailing slash)", l.key, p)
			}
			if l.under != "" && !strings.HasPrefix(p, l.under) {
				return fmt.Errorf("%s: %q is not a device under %s", l.key, p, l.under)
			}
		}
	}
	if s := cfg.Tools.WallStartSeconds; s < 0 || s > oswall.MaxStartSeconds {
		return fmt.Errorf("tools.wall_start_seconds must be zero (take the default, %d) or between 1 and %d", oswall.DefaultStartSeconds, oswall.MaxStartSeconds)
	}
	return nil
}

func holdOverrides(cfg *Config) (said []string) {
	names := make([]string, 0, len(cfg.Overrides))
	for name := range cfg.Overrides {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		profiles := []string{""}
		for id := range cfg.Overrides[name].models {
			profiles = append(profiles, id)
		}
		sort.Strings(profiles[1:])
		for _, model := range profiles {
			l := limitsFor(*cfg, providerEntry{Name: name}, model)
			paths := make([]string, 0, len(l.Held))
			for path := range l.Held {
				paths = append(paths, path)
			}
			sort.Strings(paths)
			for _, path := range paths {
				if _, again := cfg.cognitionHeld[path]; again {
					continue
				}
				sentence := l.Held[path]
				if cfg.cognitionHeld == nil {
					cfg.cognitionHeld = map[string]string{}
				}
				cfg.cognitionHeld[path] = sentence
				said = append(said, sentence)
			}
		}
	}
	return said
}

func (r PluginResources) startupTimeout() (time.Duration, error) {
	if r.StartupTimeoutMS == nil {
		return 0, nil
	}
	return positiveMilliseconds(*r.StartupTimeoutMS)
}

func (r PluginRuntimeConfig) startupCeiling() (time.Duration, error) {
	return positiveMilliseconds(r.MaxStartupMS)
}

const replacedMemoryDaysMax = 36500

func validMaxMemories(n int) error {
	if n < 0 {
		return fmt.Errorf("plugins.runtime.max_memories must be zero (take the default, %d) or positive", broker.DefaultMaxMemories)
	}
	return nil
}

func validReplacedMemoryDays(days int) error {
	if days < 0 || days > replacedMemoryDaysMax {
		return fmt.Errorf("plugins.runtime.replaced_memory_days must be zero (take the default, %d) or between 1 and %d",
			int(store.DefaultPluginMemoryReplacedRetention/(24*time.Hour)), replacedMemoryDaysMax)
	}
	return nil
}

func (r PluginRuntimeConfig) replacedMemoryWindow() time.Duration {
	if r.ReplacedMemoryDays <= 0 {
		return store.DefaultPluginMemoryReplacedRetention
	}
	return time.Duration(r.ReplacedMemoryDays) * 24 * time.Hour
}

func positiveMilliseconds(ms int64) (time.Duration, error) {
	if ms <= 0 || ms > int64((1<<63-1)/time.Millisecond) {
		return 0, fmt.Errorf("must be a positive, representable duration in milliseconds")
	}
	return time.Duration(ms) * time.Millisecond, nil
}

func validateDashboardConfig(d DashboardConfig) error {
	if d.StopDrainSeconds < 0 {
		return fmt.Errorf("dashboard.stop_drain_seconds must be zero (take the default) or positive")
	}
	if d.BindRetrySeconds < 0 {
		return fmt.Errorf("dashboard.bind_retry_seconds must be zero (take the default) or positive")
	}
	return nil
}

func (c *ToolsConfig) UnmarshalJSON(data []byte) error {
	type fields ToolsConfig
	seen := false
	wire := struct {
		*fields
		LegacyShellTimeoutSeconds configIntAlias `json:"bash_timeout_seconds"`
	}{(*fields)(c), configIntAlias{&c.ShellTimeoutSeconds, &seen}}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&wire); err != nil {
		return err
	}
	if seen {
		logsink.Warn("config.decision", "tools.bash_timeout_seconds is a previous name for the shell timeout: read as tools.shell_timeout_seconds; the next save writes only the current name")
	}
	return nil
}

type configIntAlias struct {
	target *int
	seen   *bool
}

func (a configIntAlias) UnmarshalJSON(data []byte) error {
	*a.seen = true
	return json.Unmarshal(data, a.target)
}

const legacyShellName = "bash"

type disabledToolError struct{ Entry string }

func (e *disabledToolError) Error() string {
	return fmt.Sprintf("tools.disabled: %q names no tool that can be switched off — name a builtin (%s) or a plugin operation (pl_<plugin>_<operation>)",
		e.Entry, strings.Join(tools.AllBuiltins(), ", "))
}

func disabledTools(entries []string) ([]string, error) {
	builtins := tools.AllBuiltins()
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		switch {
		case entry == legacyShellName:
			entry = "shell"
		case strings.HasPrefix(entry, "pl_"), slices.Contains(builtins, entry):
		default:
			return nil, &disabledToolError{Entry: entry}
		}
		names = append(names, entry)
	}
	return names, nil
}

func (c ToolsConfig) ToolDisabled(name string) (bool, error) {
	names, err := disabledTools(c.Disabled)
	return slices.Contains(names, name), err
}

func applyDisabledTools(reg *tools.Registry, entries []string) error {
	names, err := disabledTools(entries)
	if err != nil {
		return err
	}
	if slices.Contains(entries, legacyShellName) {
		logsink.Info("config.decision", "tools.disabled names %q, a previous name for the shell: read as \"shell\", so the shell is off (the file keeps its spelling)", legacyShellName)
	}
	off := make(map[string]bool, len(names))
	for _, name := range names {
		off[name] = true
		reg.SetToolEnabled(name, false)
		logsink.Debug("ring.decision", "tool %q disabled by operator config", name)
	}

	for _, name := range reg.Names() {
		if !off[name] {
			reg.SetToolEnabled(name, true)
		}
	}
	return nil
}

func (c *PluginsConfig) UnmarshalJSON(data []byte) error {
	type fields PluginsConfig
	type grant struct {
		broker.Grant
		Roots json.RawMessage `json:"roots"`
	}
	wire := struct {
		*fields
		Grants map[string]grant `json:"grants"`
	}{fields: (*fields)(c)}

	if c.Grants != nil {
		wire.Grants = make(map[string]grant, len(c.Grants))
		for id, g := range c.Grants {
			wire.Grants[id] = grant{Grant: g}
		}
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&wire); err != nil {
		return err
	}
	c.Grants = nil
	if wire.Grants != nil {
		c.Grants = make(map[string]broker.Grant, len(wire.Grants))
	}
	var notes []string
	for id, g := range wire.Grants {
		c.Grants[id] = g.Grant
		if g.Roots == nil {
			continue
		}
		var roots []struct {
			Name, Path string
		}
		_ = json.Unmarshal(g.Roots, &roots)
		var named []string
		for _, r := range roots {
			named = append(named, r.Path)
		}
		notes = append(notes, fmt.Sprintf("plugins.grants.%s.roots is retired and not applied (%s): a plugin's files are the identity's sandbox — tick files on the plugin's card, and add any of these folders outside the identity's home in Settings → Plugins and permissions; the next save removes it from the file",
			id, strings.Join(named, ", ")))
	}
	sort.Strings(notes)
	for _, note := range notes {
		logsink.Warn("config.decision", "%s", note)
	}
	return nil
}

type retiredConfigKey struct {
	Path   string
	Sample string
	Fate   string
	Now    string
}

var retiredConfigKeys = [...]retiredConfigKey{

	{Path: "agency.heuristic_nudges", Sample: "true", Fate: "dropped: the prose it switched was deleted"},
	{Path: "agency.breadth_nudge", Sample: "false", Fate: "dropped: the prose it switched was deleted"},
	{Path: "agency.plan_nudge", Sample: "true", Fate: "dropped: the prose it switched was deleted"},
	{Path: "agency.planning_brief", Sample: "false", Fate: "dropped: the prose it switched was deleted"},

	{Path: "tools.bash_timeout_seconds", Sample: "300", Fate: "read as tools.shell_timeout_seconds", Now: "shell_timeout_seconds"},

	{Path: "plugins.grants.<id>.roots", Sample: `[{"name":"work","path":"/tmp/work","write":true}]`, Fate: "dropped: grants nothing; the rest of the grant applies"},

	{Path: "dashboard.auth_token_sha256", Sample: `"0000000000000000000000000000000000000000000000000000000000000000"`, Fate: "retired by the first boot that reads it: a fresh token is minted and the file saved without it (dashboard_auth.go)"},
}

func unheld(base []byte, held map[string]string) []byte {
	if len(held) == 0 {
		return base
	}
	d, err := parseJSONDoc(base)
	if err != nil {
		return base
	}
	for path := range held {
		if !strings.HasPrefix(path, "overrides.") {
			removeAt(d, strings.Split(path, "."), 1)
		}
	}
	return d.compact()
}

func configStated(data []byte) ([]byte, error) {
	cfg, _, err := decodeConfigSaying("", data)
	if err != nil {
		return nil, err
	}
	return cfg.stated, nil
}

func stateContacts(file, next *jsonDoc) {
	if c := next.member("contacts"); c != nil && file.member("contacts") == nil {
		file.set("contacts", c)
	}
}

func stateLogDir(file, next *jsonDoc) bool {
	logs := file.member("logs")
	dir := next.member("logs").member("dir")
	if !logs.isObject() || logs.member("dir") != nil || dir == nil {
		return false
	}
	logs.members["dir"] = dir
	logs.keys = append([]string{"dir"}, logs.keys...)
	return true
}

func carryRetired(file, next *jsonDoc) {
	for _, k := range retiredConfigKeys {
		if k.Now != "" {
			carryRetiredAt(file, next, strings.Split(k.Path, "."), k.Now)
		}
	}
}

func carryRetiredAt(file, next *jsonDoc, path []string, now string) {
	if !file.isObject() {
		return
	}
	if len(path) == 1 {
		if file.member(path[0]) != nil && file.member(now) == nil {
			if v := next.member(now); v != nil {
				file.set(now, v)
			}
		}
		return
	}
	keys := []string{path[0]}
	if path[0] == "<id>" {
		keys = slices.Clone(file.keys)
	}
	for _, k := range keys {
		carryRetiredAt(file.member(k), next.member(k), path[1:], now)
	}
}

func (c *AgencyConfig) UnmarshalJSON(data []byte) error {
	type fields AgencyConfig
	wire := struct {
		*fields
		HeuristicNudges json.RawMessage `json:"heuristic_nudges"`
		BreadthNudge    json.RawMessage `json:"breadth_nudge"`
		PlanNudge       json.RawMessage `json:"plan_nudge"`
		PlanningBrief   json.RawMessage `json:"planning_brief"`
	}{fields: (*fields)(c)}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&wire); err != nil {
		return err
	}
	present := map[string]bool{
		"agency.heuristic_nudges": wire.HeuristicNudges != nil,
		"agency.breadth_nudge":    wire.BreadthNudge != nil,
		"agency.plan_nudge":       wire.PlanNudge != nil,
		"agency.planning_brief":   wire.PlanningBrief != nil,
	}
	var named []string
	for _, k := range retiredConfigKeys {
		if present[k.Path] {
			named = append(named, k.Path)
		}
	}
	if len(named) > 0 {
		logsink.Warn("config.decision", "%s retired and not applied: the coaching prompts they switched were deleted (D6), so nothing they set has an effect; the next save removes them from the file",
			strings.Join(named, ", "))
	}
	return nil
}

func saveConfig(cfg *Config) (bool, error) {
	next, err := json.Marshal(cfg)
	if err != nil {
		return false, fmt.Errorf("marshal: %w", err)
	}
	base := cfg.stated
	if base == nil {
		if base, err = json.Marshal(defaultConfig()); err != nil {
			return false, fmt.Errorf("marshal: %w", err)
		}
	}
	base = unheld(base, cfg.cognitionHeld)
	path := cfg.SourcePath
	if path == "" {
		path = install.ConfigPathIn("")
	}
	data, err := fileWithChangesExpect(path, base, next, cfg.expectedFile, configStated, carryRetired, stateContacts, func(file, next *jsonDoc) { stateLogDir(file, next) })
	if err != nil {
		return false, err
	}
	published, err := writeFileAtomic(path, data)
	if published {
		cfg.expectedFile = nil
		cfg.stated = next

		cfg.cognitionHeld = nil
		if written, _, derr := decodeConfigSaying(path, data); derr == nil {
			cfg.cognitionHeld = written.cognitionHeld
			cfg.agencyQueueWorkersStated = written.agencyQueueWorkersStated
			cfg.agencySubagentMaxToolRoundsStated = written.agencySubagentMaxToolRoundsStated
		}
	}
	return published, err
}

func (a *App) persistLocked(candidate *Config, persist func(*Config) (bool, error)) (published bool, err error) {
	published, err = persist(candidate)
	if !published {
		if err != nil {
			return false, fmt.Errorf("persist config: %w", err)
		}
		return false, nil
	}
	*a.cfg = *candidate
	a.cfg.expectedFile = nil
	a.reloads.ownSave()
	if err != nil {
		return true, fmt.Errorf("config was published and applied live, but directory durability is unconfirmed: %w", err)
	}
	return true, nil
}

func (cfg *Config) UnmarshalJSON(data []byte) error {
	type fields Config
	wire := struct {
		*fields
		Contacts json.RawMessage `json:"contacts"`
	}{fields: (*fields)(cfg)}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&wire); err != nil {
		return err
	}
	cfg.contactsPresent = wire.Contacts != nil
	if !cfg.contactsPresent {
		cfg.Contacts = nil
		return nil
	}
	contacts := json.NewDecoder(bytes.NewReader(wire.Contacts))
	contacts.DisallowUnknownFields()
	return contacts.Decode(&cfg.Contacts)
}

func (cfg Config) MarshalJSON() ([]byte, error) {
	type fields Config
	var contacts *[]Contact
	if cfg.contactsPresent || cfg.Contacts != nil {
		contacts = &cfg.Contacts
	}
	return json.Marshal(struct {
		*fields
		Contacts *[]Contact `json:"contacts,omitempty"`
	}{(*fields)(&cfg), contacts})
}

func (a *App) configSnapshot() Config {
	a.cfgMu.RLock()
	defer a.cfgMu.RUnlock()
	cfg := *a.cfg
	cfg.Plugins.Runtime.AdmissionDeviceReserveBytes = maps.Clone(cfg.Plugins.Runtime.AdmissionDeviceReserveBytes)
	return cfg
}

func writeFileAtomic(path string, data []byte) (bool, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return false, fmt.Errorf("create config dir: %w", err)
	}
	published, err := atomicfile.WriteReplace(path, data, 0o600)
	if err != nil {
		return published, fmt.Errorf("replace config: %w", err)
	}
	return true, nil
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func namedInSection(data []byte, section string) map[string]bool {
	named := map[string]bool{}
	var top map[string]json.RawMessage
	if json.Unmarshal(data, &top) != nil {
		return named
	}
	var keys map[string]json.RawMessage
	if json.Unmarshal(top[section], &keys) != nil {
		return named
	}
	for k := range keys {
		named[k] = true
	}
	return named
}
