package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
	"github.com/aiii-dot-id/aii-os/internal/continuity"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/llm"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

var portableSettingKeys = keySet(
	"timezone",
	"llm.provider", "llm.model", "llm.timeout_seconds", "llm.probe_timeout_seconds", "llm.stream", "llm.retries",
	"llm.retry_backoff_ms", "llm.refused_retry_max_seconds", "llm.model_list_timeout_seconds",
	"llm.model_list_cache_seconds", "llm.failover",
	"speech.stt.provider", "speech.stt.model", "speech.stt.language", "speech.stt.timeout_seconds", "speech.stt.monthly_minutes",
	"speech.tts.provider", "speech.tts.model", "speech.tts.voice", "speech.tts.timeout_seconds", "speech.tts.monthly_characters",
	"speech.mode.listen", "speech.mode.speak", "speech.open_wait_seconds",
	"speech.heard_history.capacity", "speech.heard_history.retention_seconds", "speech.heard_history.text_bytes",
	"speech.heard_history.page_rows",
	"prompt.max_tokens", "prompt.max_tool_result_chars", "prompt.pulse_interval_seconds", "prompt.recent_turns",
	"prompt.ring3_max_chars", "prompt.surfacing_max_chars", "prompt.operator_beliefs_max_chars", "prompt.self_model_max_tokens",
	"prompt.ring2_evidence_max_chars", "prompt.charter_max_tokens", "prompt.dream_conversation_max_chars",
	"prompt.tensions_max_chars", "prompt.brief_max_chars", "prompt.alarm_firings", "prompt.standing_max_chars",
	"prompt.playbook_max_bytes", "prompt.excerpt_chars", "prompt.ring3_recent_experiences", "prompt.work_card_beliefs",
	"agency.max_tool_rounds", "agency.max_tool_calls", "agency.max_subagent_depth", "agency.max_parallel_subagents",
	"agency.subagent_wall_seconds", "agency.subagent_wall_seconds_local", "agency.subagent_max_mints",
	"agency.subagent_max_tool_rounds", "agency.subagent_max_tool_calls", "agency.subagent_max_legs",
	"agency.subagent_continuation", "agency.spawn_queue", "agency.rhythm_seconds", "agency.outcome_window",
	"agency.tool_outcome_min", "agency.tool_outcome_window", "agency.queue_workers", "agency.harvest_wake",
	"agency.yield_answer", "agency.turn_continuation", "agency.roles", "agency.prefer_local_for_roles",
	"agency.turn_token_budget", "agency.turn_seconds_local", "agency.tool_schema_refusals", "agency.turn_checkpoint_calls",
	"agency.turn_checkpoint_grace_rounds", "agency.max_turn_continuations", "agency.daily_token_ceiling",
	"agency.autonomy_widening_completions", "agency.turn_checkpoint_slack", "agency.continuation_wall_seconds",
	"agency.alarm_wall_seconds", "agency.harvest_wall_seconds", "agency.work_line_max_chars",
	"cognition.consolidate_batch", "cognition.consolidate_max_ops", "cognition.consolidate_spacing_seconds",
	"cognition.facility_max_output_tokens",
	"cognition.morning_brief_at", "cognition.self_model_every_minutes", "cognition.identity_review_every_minutes",
	"cognition.self_model_evidence_rows", "cognition.self_model_spoken_rows",
	"record.tool_result_runes",
	"memory.salience", "memory.meaning_source", "memory.backfill_seconds", "memory.backfill_rows",
	"memory.backfill_local_seconds", "memory.embed_cue_seconds", "memory.embed_memory_seconds",
	"memory.source_check_retry_seconds", "memory.reply_hold_seconds", "memory.conversation_vector_window",
	"maintenance.enabled", "maintenance.backup_keep", "maintenance.on_demand_spacing_seconds",
	"maintenance.restore_upload_idle_seconds",
	"updates.automatic",
)

var unportableKeys = keySet(
	"llm.api_key_env", "speech.stt.api_key_env", "speech.tts.api_key_env",
	"speech.speakers", "speech.operator_speakers", "speech.mode.revision",
	"updates.repo", "updates.api_url", "updates.check_interval_minutes", "updates.handover_wait_seconds",
	"plugins.grants", "plugins.settings", "plugins.auth_profiles", "plugins.resources",
)

func keySet(keys ...string) map[string]bool {
	m := make(map[string]bool, len(keys))
	for _, k := range keys {
		m[k] = true
	}
	return m
}

type portableSettingsDoc struct {
	Carried    map[string]json.RawMessage `json:"carried"`
	NotCarried []string                   `json:"not_carried,omitempty"`
}

type portablePluginsDoc struct {
	Plugins []portablePlugin `json:"plugins"`
}

type portablePlugin struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	Tier    string `json:"tier"`
	SHA256  string `json:"sha256"`
}

func splitPortable(raw []byte) (carried map[string]json.RawMessage, notCarried []string, err error) {
	doc, err := parseJSONDoc(raw)
	if err != nil {
		return nil, nil, fmt.Errorf("the configuration does not read: %w", err)
	}
	if !doc.isObject() {
		return nil, nil, fmt.Errorf("the configuration does not read: top-level value must be a JSON object")
	}
	carried = map[string]json.RawMessage{}
	var walk func(prefix string, d *jsonDoc)
	walk = func(prefix string, d *jsonDoc) {
		if portableSettingKeys[prefix] {
			carried[prefix] = append(json.RawMessage(nil), d.compact()...)
			return
		}
		if !unportableKeys[prefix] && d.isObject() {
			for _, k := range d.keys {
				walk(prefix+"."+k, d.members[k])
			}
			return
		}
		notCarried = append(notCarried, prefix)
	}
	for _, k := range doc.keys {
		walk(k, doc.members[k])
	}
	sort.Strings(notCarried)
	return carried, notCarried, nil
}

func (a *App) portableMembers() (map[string][]byte, error) {
	cfg := a.configSnapshot()
	raw, err := atomicfile.ReadFile(cfg.SourcePath)
	if err != nil {
		return nil, fmt.Errorf("read the configuration %s: %w", cfg.SourcePath, err)
	}
	carried, notCarried, err := splitPortable(raw)
	if err != nil {
		return nil, err
	}
	settings, err := json.MarshalIndent(portableSettingsDoc{Carried: carried, NotCarried: notCarried}, "", "  ")
	if err != nil {
		return nil, err
	}
	var plugins portablePluginsDoc
	for id, rel := range a.installedReleases() {
		sum, err := resolveActiveArchiveSHA256(id, rel)
		if err != nil {
			return nil, err
		}
		plugins.Plugins = append(plugins.Plugins, portablePlugin{ID: id, Version: rel.version, Tier: rel.tier, SHA256: sum})
	}
	slices.SortFunc(plugins.Plugins, func(x, y portablePlugin) int { return strings.Compare(x.ID, y.ID) })
	pluginsRaw, err := json.MarshalIndent(plugins, "", "  ")
	if err != nil {
		return nil, err
	}
	return map[string][]byte{
		continuity.SnapshotSettings: append(settings, '\n'),
		continuity.SnapshotPlugins:  append(pluginsRaw, '\n'),
	}, nil
}

func resolveActiveArchiveSHA256(id string, rel installedRelease) (string, error) {
	if sum := strings.TrimPrefix(strings.TrimSpace(rel.archiveSHA256), "sha256:"); sum != "" {
		return strings.ToLower(sum), nil
	}
	if rel.pkgPath != "" {
		sum, err := fileSHA256(rel.pkgPath)
		if err != nil {
			return "", fmt.Errorf("the active package of %s %s (%s) does not read: %w", id, rel.version, rel.pkgPath, err)
		}
		return sum, nil
	}
	return "", fmt.Errorf("the active package of %s %s has no bound archive digest or path", id, rel.version)
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (a *App) applyPortable(ctx context.Context, members map[string][]byte) *dashboard.PortableRestored {
	out := &dashboard.PortableRestored{}
	if raw, ok := members[continuity.SnapshotSettings]; ok {
		var doc portableSettingsDoc
		if err := json.Unmarshal(raw, &doc); err != nil {
			refuseSetting(out, continuity.SnapshotSettings, "it does not read: "+err.Error())
		} else {
			out.NotCarried = doc.NotCarried
			a.putBackSettings(doc.Carried, out)
		}
	}
	if raw, ok := members[continuity.SnapshotPlugins]; ok {
		var doc portablePluginsDoc
		if err := json.Unmarshal(raw, &doc); err != nil {
			out.Plugins = append(out.Plugins, dashboard.PortablePlugin{ID: continuity.SnapshotPlugins, Outcome: "not_restored", Why: "it does not read: " + err.Error()})
		} else {
			for _, p := range doc.Plugins {
				out.Plugins = append(out.Plugins, a.restorePlugin(ctx, p))
			}
		}
	}
	logsink.Info("restore.end", "a restore on a new machine put back %d settings (%d refused) and %d plugin entries", len(out.SettingsApplied), len(out.SettingsRefused), len(out.Plugins))
	return out
}

func refuseSetting(out *dashboard.PortableRestored, k, why string) {
	if out.SettingsRefused == nil {
		out.SettingsRefused = map[string]string{}
	}
	out.SettingsRefused[k] = why
}

func (a *App) restorePlugin(ctx context.Context, p portablePlugin) dashboard.PortablePlugin {
	row := dashboard.PortablePlugin{ID: p.ID, Version: p.Version}
	err := a.installFromCatalog(ctx, p.ID, &recordedRelease{version: p.Version, sha256: p.SHA256, restore: true})
	var other *catalogOffersOther
	var refused *CatalogInstallRefusal
	switch {
	case err == nil:
		row.Outcome = "installed"
		row.WaitsForStart = heldMark(filepath.Join("plugins", p.ID))
	case errors.As(err, &other):
		row.Outcome, row.OfferedVersion, row.OfferedSHA256 = "differs", other.Offered, other.OfferedSHA256
		row.SameVersionDiff = other.Offered == other.Recorded
	case errors.As(err, &refused):
		row.Outcome, row.Why = "not_restored", refused.Reason
	default:
		row.Outcome, row.Why = "not_restored", err.Error()
	}
	return row
}

func (a *App) putBackSettings(carried map[string]json.RawMessage, out *dashboard.PortableRestored) {
	a.putBackSettingsWithHooks(carried, out, saveConfig, portableHooks{})
}

type portableHooks struct {
	beforeCommit        func()
	afterCommit         func()
	beforeNormalEffects func()
	beforeRhythm        func()
	afterNormalEffects  func()
}

func (a *App) putBackSettingsWith(carried map[string]json.RawMessage, out *dashboard.PortableRestored, persist func(*Config) (bool, error), beforeCommit func()) {
	a.putBackSettingsWithHooks(carried, out, persist, portableHooks{beforeCommit: beforeCommit})
}

func (a *App) putBackSettingsWithHooks(carried map[string]json.RawMessage, out *dashboard.PortableRestored, persist func(*Config) (bool, error), hooks portableHooks) {
	orig := a.configSnapshot()
	fileExisted := true
	raw, err := atomicfile.ReadFile(orig.SourcePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && orig.stated == nil {
			raw = []byte("{}")
			fileExisted = false
		} else {
			refuseSetting(out, continuity.SnapshotSettings, "this machine's configuration does not read: "+err.Error())
			return
		}
	}
	origRaw := bytes.Clone(raw)
	rawDoc, err := parseJSONDoc(raw)
	if err != nil {
		refuseSetting(out, continuity.SnapshotSettings, "this machine's configuration does not read: "+err.Error())
		return
	}
	if !rawDoc.isObject() {
		refuseSetting(out, continuity.SnapshotSettings, "this machine's configuration does not read: top-level value must be a JSON object")
		return
	}
	statedBytes := orig.stated
	if statedBytes == nil {
		if statedBytes, err = json.Marshal(defaultConfig()); err != nil {
			refuseSetting(out, continuity.SnapshotSettings, "this machine's configuration does not encode: "+err.Error())
			return
		}
	}
	origBytes, err := json.Marshal(orig)
	if err != nil {
		refuseSetting(out, continuity.SnapshotSettings, "this machine's configuration does not encode: "+err.Error())
		return
	}
	origDoc, err := parseJSONDoc(origBytes)
	if err != nil {
		refuseSetting(out, continuity.SnapshotSettings, "this machine's configuration does not read: "+err.Error())
		return
	}

	effectiveDoc := cloneJSONDoc(origDoc)
	if !orig.agencyQueueWorkersStated && (orig.stated != nil || orig.Agency.QueueWorkers == defaultQueueWorkers(orig.Agency.MaxParallelSubagents)) {
		removeDottedDoc(effectiveDoc, "agency.queue_workers")
	}
	if !orig.agencySubagentMaxToolRoundsStated && (orig.stated != nil || orig.Agency.SubagentMaxToolRounds == defaultConfig().Agency.SubagentMaxToolRounds) {
		removeDottedDoc(effectiveDoc, "agency.subagent_max_tool_rounds")
	}

	sel := a.selectPortableSettings(orig, effectiveDoc, carried, out, true)
	if len(out.SettingsApplied) == 0 {
		return
	}
	cand, err := buildPortableCandidate(orig, effectiveDoc, statedBytes, sel.accepted, out.SettingsApplied)
	if err != nil {
		for _, k := range out.SettingsApplied {
			refuseSetting(out, k, "the configuration could not be prepared and did not change: "+err.Error())
		}
		out.SettingsApplied = nil
		return
	}
	cand.expectedFile = &expectedConfigFile{
		existed:   orig.stated != nil || fileExisted,
		raw:       origRaw,
		forceKeys: slices.Clone(out.SettingsApplied),
	}
	voiceModeChanged := cand.Speech.Mode.Listen != orig.Speech.Mode.Listen || cand.Speech.Mode.Speak != orig.Speech.Mode.Speak
	agencyChanged := !reflect.DeepEqual(cand.Agency, orig.Agency)
	rhythmChanged := cand.Agency.RhythmSeconds != orig.Agency.RhythmSeconds
	cognitionChanged := cognitionMoved(orig, *cand)
	failoverChanged := !sameChoices(orig.LLM, cand.LLM) || sel.client != nil
	retryMaxChanged := orig.LLM.refusedRetryMax() != cand.LLM.refusedRetryMax()

	if hooks.beforeCommit != nil {
		hooks.beforeCommit()
	}

	holdTurn := sel.client != nil
	if holdTurn {
		if a.bgCtx == nil {
			for _, k := range out.SettingsApplied {
				refuseSetting(out, k, "substrate change refused: application lifecycle is unavailable")
			}
			out.SettingsApplied = nil
			return
		}
		if err := a.acquireTurn(a.bgCtx); err != nil {
			for _, k := range out.SettingsApplied {
				refuseSetting(out, k, "the configuration could not be saved and did not change: "+err.Error())
			}
			out.SettingsApplied = nil
			return
		}
	}

	var custody func() error
	if sel.reg != nil {
		providerPath := providerFilePath(orig.SourcePath)
		custody = func() error {
			current, rerr := loadExistingProvidersFile(providerPath)
			if rerr != nil {
				return fmt.Errorf("recheck providers: %w", rerr)
			}
			if !reflect.DeepEqual(current, sel.reg) {
				return fmt.Errorf("providers changed while this restore was checked; retry")
			}
			return nil
		}
	}

	_, safeBefore := a.SafeMode()
	var failoverEntries []providerEntry
	if failoverChanged && len(cand.LLM.Failover) > 0 {

		failoverEntries = a.readFailoverListFrom(*cand, sel.reg)
	}
	settle := func() {
		if voiceModeChanged {
			a.publishVoiceMode(cand.Speech.Mode)
		}

		a.applyPortableNormalEffectsLocked(*cand, safeBefore, agencyChanged, rhythmChanged, cognitionChanged, hooks)
		if sel.client != nil {
			a.activateLLMRuntime(sel.client, sel.entry, *cand)
			if sel.probed {
				a.setSubstrateCapability(sel.measured)
			}
		}
		if failoverChanged {

			a.applyFailoverMovedLocked(failoverEntries, true)
		} else if retryMaxChanged {

			a.rescheduleFailoverRetry()
		}
	}
	published, err := a.commitConfigWith(orig, func(c *Config) { *c = *cand }, custody, settle, persist)
	if holdTurn {
		a.releaseTurn()
	}
	if published && hooks.afterCommit != nil {
		hooks.afterCommit()
	}
	if published && voiceModeChanged {

		a.voiceModeCommitted(orig.Speech.Mode, cand.Speech.Mode)
	}
	if err != nil {
		if published {
			out.SettingsDurabilityWarning = fmt.Sprintf("these settings took effect, but saving them durably to the folder could not be confirmed: %v", err)
			logsink.Warn("restore.error", "a restore's settings took effect, but directory durability is unconfirmed: %v", err)
			return
		}
		why := "the configuration could not be saved and did not change: " + err.Error()
		if errors.Is(err, errConfigMoved) {
			why = "the configuration changed while this restore was checked; nothing was saved and the setting did not change — set it again in Settings"
		}
		for _, k := range out.SettingsApplied {
			refuseSetting(out, k, why)
		}
		out.SettingsApplied = nil
	}
}

func (a *App) applyPortableNormalEffectsLocked(cand Config, safeBefore, agencyChanged, rhythmChanged, cognitionChanged bool, hooks portableHooks) {
	if (!agencyChanged && !rhythmChanged && !cognitionChanged) || safeBefore || !a.live.Load() {
		return
	}
	if _, safe := a.SafeMode(); safe {
		return
	}
	if hooks.beforeNormalEffects != nil {
		hooks.beforeNormalEffects()
	}
	if agencyChanged {
		a.mode.mu.RLock()
		if a.mode.mode == ModeSafe {
			a.mode.mu.RUnlock()
			return
		}
		a.applyAgency(cand)
		a.mode.mu.RUnlock()
	}
	if rhythmChanged && a.timeFac != nil {
		if _, safe := a.SafeMode(); safe {
			return
		}
		if hooks.beforeRhythm != nil {
			hooks.beforeRhythm()
		}
		if rerr := a.armRhythm(cand.Agency.RhythmSeconds); rerr != nil {
			logsink.Warn("config.refusal", "metabolism rhythm not re-armed, it keeps its cadence until the next boot: %v", rerr)
		}
	}
	if cognitionChanged {
		a.mode.mu.RLock()
		if a.mode.mode == ModeSafe {
			a.mode.mu.RUnlock()
			return
		}
		briefChanged := a.applyCognitionMemory(cand)
		a.mode.mu.RUnlock()
		if _, safe := a.SafeMode(); safe {
			return
		}
		a.applyCognitionAlarms(cand, briefChanged)
	}
	if hooks.afterNormalEffects != nil {
		hooks.afterNormalEffects()
	}
}

type portableSelection struct {
	accepted map[string]*jsonDoc
	client   *llm.Client
	entry    providerEntry
	reg      *providerRegistry
	measured substrateCapability
	probed   bool
}

func (a *App) selectPortableSettings(orig Config, effectiveDoc *jsonDoc, carried map[string]json.RawMessage, out *dashboard.PortableRestored, allowGreedy bool) portableSelection {
	var baseHeld map[string]string
	if baseCfg, _, berr := decodeConfigSaying(orig.SourcePath, effectiveDoc.compact()); berr == nil {
		baseHeld = baseCfg.cognitionHeld
	}
	pageChoseProvider := orig.LLM.Provider != ""
	keys := make([]string, 0, len(carried))
	for k := range carried {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	eligible := map[string]*jsonDoc{}
	eligibleKeys := make([]string, 0, len(keys))
	for _, k := range keys {
		if !portableSettingKeys[k] {
			refuseSetting(out, k, "not recognized by this version of AII OS")
			continue
		}
		if pageChoseProvider && (k == "llm.provider" || k == "llm.model") {
			continue
		}
		valDoc, err := parseJSONDoc(carried[k])
		if err != nil {
			refuseSetting(out, k, "it does not read: "+err.Error())
			continue
		}
		eligible[k] = valDoc
		eligibleKeys = append(eligibleKeys, k)
	}

	dropKey := func(k, why string) {
		refuseSetting(out, k, why)
		delete(eligible, k)
		eligibleKeys = slices.DeleteFunc(eligibleKeys, func(s string) bool { return s == k })
	}

	for len(eligibleKeys) > 0 {
		trial := cloneJSONDoc(effectiveDoc)
		for _, k := range eligibleKeys {
			setDottedDoc(trial, k, cloneJSONDoc(eligible[k]))
		}
		decoded, _, err := decodeConfigSaying(orig.SourcePath, trial.compact())
		if err != nil {
			removed := false
			for _, k := range slices.Clone(eligibleKeys) {
				one := cloneJSONDoc(effectiveDoc)
				setDottedDoc(one, k, cloneJSONDoc(eligible[k]))
				if _, _, kerr := decodeConfigSaying(orig.SourcePath, one.compact()); kerr != nil {
					dropKey(k, kerr.Error())
					removed = true
				}
			}
			if removed {
				continue
			}
			if allowGreedy {
				return a.selectPortableGreedy(orig, effectiveDoc, baseHeld, eligible, eligibleKeys, out)
			}
			for _, k := range eligibleKeys {
				refuseSetting(out, k, err.Error())
			}
			return portableSelection{}
		}
		removedHeld := false
		for _, k := range slices.Clone(eligibleKeys) {
			if why := decoded.cognitionHeld[k]; why != "" {
				dropKey(k, why)
				removedHeld = true
			}
		}
		if removedHeld {
			continue
		}
		if why := newlyHeldReason("", baseHeld, decoded.cognitionHeld); why != "" {
			if allowGreedy {
				return a.selectPortableGreedy(orig, effectiveDoc, baseHeld, eligible, eligibleKeys, out)
			}
			for _, k := range eligibleKeys {
				refuseSetting(out, k, why)
			}
			return portableSelection{}
		}

		_, hasFailover := eligible["llm.failover"]
		choicesChanged := !sameChoices(orig.LLM, decoded.LLM)
		needFailoverCheck := (hasFailover || choicesChanged) && len(decoded.LLM.Failover) > 0
		substrateChanged := decoded.LLM.Provider != orig.LLM.Provider || decoded.LLM.Model != orig.LLM.Model
		needLLM := substrateChanged || (a.llmSwap != nil && llmRuntimeChanged(decoded.LLM, orig.LLM))

		var reg *providerRegistry
		if needFailoverCheck || needLLM {
			var rerr error
			reg, rerr = loadExistingProvidersFile(providerFilePath(orig.SourcePath))
			if rerr != nil {
				removed := false
				if hasFailover && len(decoded.LLM.Failover) > 0 {
					dropKey("llm.failover", fmt.Errorf("llm.failover: %w", rerr).Error())
					removed = true
				}
				if needLLM || (choicesChanged && len(decoded.LLM.Failover) > 0) {
					for _, k := range slices.Clone(eligibleKeys) {
						if isLLMRuntimeKey(k) {
							dropKey(k, fmt.Errorf("substrate refused: %w", rerr).Error())
							removed = true
						}
					}
				}
				if removed {
					continue
				}
				for _, k := range eligibleKeys {
					refuseSetting(out, k, fmt.Errorf("substrate refused: %w", rerr).Error())
				}
				return portableSelection{}
			}
		}
		if hasFailover {
			if ferr := a.validateCarriedFailoverWith(reg, *decoded); ferr != nil {
				dropKey("llm.failover", ferr.Error())
				continue
			}
		} else if choicesChanged && len(decoded.LLM.Failover) > 0 {
			ferr := validFailover(decoded.LLM)
			if ferr == nil {
				ferr = a.resolvedDuplicate(*decoded, reg)
			}
			if ferr != nil {
				removed := false
				for _, k := range []string{"llm.provider", "llm.model"} {
					if _, ok := eligible[k]; ok {
						dropKey(k, ferr.Error())
						removed = true
					}
				}
				if removed {
					continue
				}
				for _, k := range eligibleKeys {
					refuseSetting(out, k, ferr.Error())
				}
				return portableSelection{}
			}
		}
		var client *llm.Client
		var entry providerEntry
		var measured substrateCapability
		var probed bool
		if needLLM {
			var lerr error
			client, entry, measured, probed, lerr = a.preparePortableLLMWith(reg, *decoded, substrateChanged)
			if lerr != nil {
				removed := false
				if substrateChanged {
					for _, k := range []string{"llm.provider", "llm.model"} {
						if _, ok := eligible[k]; ok {
							dropKey(k, lerr.Error())
							removed = true
						}
					}
				}
				if !removed {
					for _, k := range slices.Clone(eligibleKeys) {
						if isLLMRuntimeKey(k) {
							dropKey(k, lerr.Error())
							removed = true
						}
					}
				}
				if removed {
					continue
				}
				for _, k := range eligibleKeys {
					refuseSetting(out, k, lerr.Error())
				}
				return portableSelection{}
			}
			if a.llmSwap == nil {
				client = nil
			}
		}
		out.SettingsApplied = append(out.SettingsApplied, eligibleKeys...)
		return portableSelection{
			accepted: eligible,
			client:   client,
			entry:    entry,
			reg:      reg,
			measured: measured,
			probed:   probed,
		}
	}
	return portableSelection{}
}

func (a *App) selectPortableGreedy(orig Config, effectiveDoc *jsonDoc, baseHeld map[string]string, eligible map[string]*jsonDoc, eligibleKeys []string, out *dashboard.PortableRestored) portableSelection {
	accDoc := cloneJSONDoc(effectiveDoc)
	accepted := map[string]*jsonDoc{}
	appliedKeys := make([]string, 0, len(eligibleKeys))
	for _, k := range eligibleKeys {
		trial := cloneJSONDoc(accDoc)
		setDottedDoc(trial, k, cloneJSONDoc(eligible[k]))
		decoded, _, err := decodeConfigSaying(orig.SourcePath, trial.compact())
		if err != nil {
			refuseSetting(out, k, err.Error())
			continue
		}
		if why := newlyHeldReason(k, baseHeld, decoded.cognitionHeld); why != "" {
			refuseSetting(out, k, why)
			continue
		}
		setDottedDoc(accDoc, k, cloneJSONDoc(eligible[k]))
		accepted[k] = eligible[k]
		appliedKeys = append(appliedKeys, k)
	}
	if len(appliedKeys) == 0 {
		return portableSelection{}
	}

	filtered := make(map[string]json.RawMessage, len(appliedKeys))
	for _, k := range appliedKeys {
		filtered[k] = append(json.RawMessage(nil), accepted[k].compact()...)
	}
	return a.selectPortableSettings(orig, effectiveDoc, filtered, out, false)
}

func (a *App) validateCarriedFailoverWith(reg *providerRegistry, cfg Config) error {
	if err := validFailover(cfg.LLM); err != nil {
		return err
	}
	if len(cfg.LLM.Failover) == 0 {
		return nil
	}
	for i, choice := range cfg.LLM.Failover {
		cc, entry, err := a.resolveRouteLLM(cfg, reg, choice.Provider, choice.Model)
		if err == nil {
			err = usableCredential(cc, entry)
		}
		if err != nil {
			return fmt.Errorf("llm.failover[%d]: %w", i, err)
		}
	}
	return a.resolvedDuplicate(cfg, reg)
}

func (a *App) preparePortableLLMWith(reg *providerRegistry, cand Config, substrateChanged bool) (*llm.Client, providerEntry, substrateCapability, bool, error) {
	cc, entry, err := a.resolveLLMConfig(cand, reg)
	if err != nil {
		return nil, providerEntry{}, substrateCapability{}, false, fmt.Errorf("substrate refused: %w", err)
	}
	budget, _ := promptBudgetFor(entry, promptCeilingFor(cand, entry, cc.Model))
	client := a.newLLMClient(cc, budget)
	if substrateChanged {
		measured, perr := a.probeSubstrate(client, cc, entry, reg, cand.LLM.ProbeTimeoutSeconds)
		if perr != nil {
			return nil, providerEntry{}, substrateCapability{}, false, perr
		}
		return client, entry, measured, true, nil
	}
	return client, entry, substrateCapability{}, false, nil
}

func isLLMRuntimeKey(k string) bool {
	switch k {
	case "llm.provider", "llm.model", "llm.timeout_seconds", "llm.probe_timeout_seconds",
		"llm.stream", "llm.retries", "llm.retry_backoff_ms":
		return true
	default:
		return false
	}
}

func newlyHeldReason(key string, baseHeld, trialHeld map[string]string) string {
	if key != "" {
		if why := trialHeld[key]; why != "" {
			return why
		}
	}
	if len(trialHeld) == 0 {
		return ""
	}
	keys := make([]string, 0, len(trialHeld))
	for k := range trialHeld {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if trialHeld[k] != baseHeld[k] {
			return trialHeld[k]
		}
	}
	return ""
}

func buildPortableCandidate(orig Config, effectiveDoc *jsonDoc, statedBytes []byte, accepted map[string]*jsonDoc, order []string) (*Config, error) {
	candDoc := cloneJSONDoc(effectiveDoc)
	for _, k := range order {
		setDottedDoc(candDoc, k, cloneJSONDoc(accepted[k]))
	}
	cand, _, err := decodeConfigSaying(orig.SourcePath, candDoc.compact())
	if err != nil {
		return nil, err
	}
	cand.Contacts = slices.Clone(orig.Contacts)
	cand.contactsPresent = orig.contactsPresent
	cand.cognitionHeld = maps.Clone(orig.cognitionHeld)
	if cand.Speech.Mode.Listen != orig.Speech.Mode.Listen || cand.Speech.Mode.Speak != orig.Speech.Mode.Speak {
		cand.Speech.Mode.Revision = orig.Speech.Mode.Revision + 1
	}

	statedDoc, err := parseJSONDoc(statedBytes)
	if err != nil {
		return nil, err
	}
	candFullBytes, err := json.Marshal(cand)
	if err != nil {
		return nil, err
	}
	candFullDoc, err := parseJSONDoc(candFullBytes)
	if err != nil {
		return nil, err
	}
	for _, derivedKey := range []string{"agency.queue_workers", "agency.subagent_max_tool_rounds"} {
		if accepted[derivedKey] != nil {
			removeDottedDoc(statedDoc, derivedKey)
		} else if dottedMember(candDoc, derivedKey) == nil {
			if v := dottedMember(candFullDoc, derivedKey); v != nil {
				setDottedDoc(statedDoc, derivedKey, cloneJSONDoc(v))
			}
		}
	}
	cand.stated = statedDoc.compact()
	return cand, nil
}

func setDottedDoc(doc *jsonDoc, key string, v *jsonDoc) {
	parts := strings.Split(key, ".")
	cur := doc
	for _, p := range parts[:len(parts)-1] {
		next := cur.member(p)
		if !next.isObject() {
			next = newObjectDoc()
			cur.set(p, next)
		}
		cur = next
	}
	cur.set(parts[len(parts)-1], v)
}

func removeDottedDoc(doc *jsonDoc, key string) {
	parts := strings.Split(key, ".")
	cur := doc
	for _, p := range parts[:len(parts)-1] {
		cur = cur.member(p)
		if !cur.isObject() {
			return
		}
	}
	cur.remove(parts[len(parts)-1])
}

func removeDottedDocPruneEmpty(doc *jsonDoc, key string) {
	parts := strings.Split(key, ".")
	parents := make([]*jsonDoc, 0, len(parts))
	cur := doc
	for _, p := range parts[:len(parts)-1] {
		parents = append(parents, cur)
		cur = cur.member(p)
		if !cur.isObject() {
			return
		}
	}
	cur.remove(parts[len(parts)-1])
	for i := len(parents) - 1; i >= 0; i-- {
		child := parents[i].member(parts[i])
		if child.isObject() && len(child.keys) == 0 {
			parents[i].remove(parts[i])
		} else {
			break
		}
	}
}

func dottedMember(doc *jsonDoc, key string) *jsonDoc {
	cur := doc
	for _, p := range strings.Split(key, ".") {
		cur = cur.member(p)
		if cur == nil {
			return nil
		}
	}
	return cur
}

func cloneJSONDoc(d *jsonDoc) *jsonDoc {
	if d == nil {
		return nil
	}
	if !d.isObject() {
		return &jsonDoc{raw: bytes.Clone(d.raw)}
	}
	out := &jsonDoc{
		keys:    slices.Clone(d.keys),
		members: make(map[string]*jsonDoc, len(d.members)),
	}
	for _, k := range d.keys {
		out.members[k] = cloneJSONDoc(d.members[k])
	}
	return out
}

func (a *App) putBackCarriedAtStart(ctx context.Context) {
	if _, safe := a.SafeMode(); safe || a.continuity == nil {
		return
	}

	cfg := a.claimedContinuitySettings(a.activeConfig(a.configSnapshot()))
	carried, err := a.continuity.PendingCarried(cfg)
	if err != nil {
		a.noticeOperator(fmt.Sprintf("restore_carried_read_err_%d", time.Now().UnixNano()), carriedReadNotice(err))
		return
	}
	if len(carried) == 0 {
		return
	}
	out := a.applyPortable(ctx, carried)
	if err := a.continuity.ClearCarried(cfg); err != nil {
		logsink.Warn("restore.error", "what a restore carried was put back and could not be cleared: %v", err)
	}
	a.noticeOperator(fmt.Sprintf("restore_carried_%d", time.Now().UnixNano()), portableNotice(out))
}

func carriedReadNotice(err error) string {
	var cre *continuity.CarriedReadError
	if errors.As(err, &cre) {
		names := make([]string, 0, len(cre.Members))
		for n := range cre.Members {
			names = append(names, n)
		}
		sort.Strings(names)
		parts := make([]string, 0, len(names))
		for _, n := range names {
			parts = append(parts, fmt.Sprintf("%s (%v)", n, cre.Members[n]))
		}
		return "After the restore, what the snapshot carried could not be read (" + strings.Join(parts, "; ") + "). Nothing carried was applied, and the pending set was kept on disk to retry on the next start."
	}
	return fmt.Sprintf("After the restore, what the snapshot carried could not be read (%v). Nothing carried was applied, and the pending set was kept on disk to retry on the next start.", err)
}

func portableNotice(out *dashboard.PortableRestored) string {
	var b strings.Builder
	b.WriteString("After the restore, this start put back what the snapshot carried.")
	if n := len(out.SettingsApplied); n > 0 {
		fmt.Fprintf(&b, " %d settings came back.", n)
	}
	if out.SettingsDurabilityWarning != "" {
		fmt.Fprintf(&b, " %s", out.SettingsDurabilityWarning)
	}
	if n := len(out.SettingsRefused); n > 0 {
		fmt.Fprintf(&b, " %d settings did not come back; set them again in Settings.", n)
	}
	for _, p := range out.Plugins {
		switch p.Outcome {
		case "installed":
			fmt.Fprintf(&b, " %s %s was installed again", p.ID, p.Version)
			if p.WaitsForStart {
				b.WriteString(" and waits for you to press Start in Settings → Plugins and permissions")
			}
			b.WriteString(".")
		case "differs":
			fmt.Fprintf(&b, " %s was not installed: the store offers something else now. Install it in Settings → Plugins and permissions.", p.ID)
		default:
			fmt.Fprintf(&b, " %s did not come back: %s. Install it again in Settings → Plugins and permissions.", p.ID, p.Why)
		}
	}
	b.WriteString(" The model's keys, plugin permissions and plugin settings are never carried: give them in Settings → Model and Settings → Plugins and permissions.")
	return b.String()
}
