package app

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/continuity"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/llm"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/oauth"
	"github.com/aiii-dot-id/aii-os/internal/publicname"
)

func maskKey(k string) string {
	if k == "" {
		return ""
	}
	if len(k) <= 4 {
		return "••••"
	}
	return "••••" + k[len(k)-4:]
}

func (a *App) configState() *dashboard.ConfigState {
	c := a.configSnapshot()

	requireToken := a.dashboard != nil && a.dashboard.AccessTokenRequired()

	llmSt := dashboard.LLMConfigState{
		Provider: c.LLM.Provider, Model: c.LLM.Model,
		TimeoutSeconds:         c.LLM.TimeoutSeconds,
		ProbeTimeoutSeconds:    c.LLM.ProbeTimeoutSeconds,
		RefusedRetryMaxSeconds: c.LLM.RefusedRetryMaxSeconds,
		RefusedRetryMaxDefault: refusedRetryMaxDefaultSeconds,
		Retries:                c.LLM.Retries,
		RetryBackoffMS:         c.LLM.RetryBackoffMS,
		ModelListTimeout:       c.LLM.ModelListTimeoutSeconds,
		ModelListCache:         c.LLM.ModelListCacheSeconds,
	}
	reg, err := a.loadProviders()
	speechSt := speechState(c, reg, err, a.speechEngines())
	speechSt.Spent, speechSt.SpentUnreadable = a.speechSpend()
	speechSt.Resets = a.speechResets(time.Now()).Format("2 January")
	speechSt.Speakers = a.speakerPolicyState()
	speechSt.OperatorSpeakers = append([]string(nil), c.Speech.OperatorSpeakers...)
	speechSt.Voices, speechSt.VoicesCut = a.speakerVoices(c)
	speechSt.Mode = a.voiceModeState()
	if err != nil {
		llmSt.Error = err.Error()
	} else if cc, entry, err := a.resolveLLMConfig(c, reg); err != nil {
		llmSt.Error = err.Error()
	} else {
		llmSt.ResolvedProvider = entry.Name
		llmSt.ResolvedModel = cc.Model
		llmSt.Endpoint = cc.Endpoint
		llmSt.APIKeyMasked = maskKey(cc.APIKey)
		llmSt.ThinkingBudget = entry.ThinkingBudget
		llmSt.MaxOutputTokens = entry.MaxOutputTokens
		llmSt.ContextLength = entry.ContextLength

		if budget, source := a.currentPromptBudget(); source != "" {
			llmSt.PromptBudget, llmSt.PromptBudgetSource = budget, string(source)
		}
		llmSt.ReasoningEffort = entry.ReasoningEffort

		plan := cc.EffortPlan()
		llmSt.EffortPlan = plan.Summary()
		llmSt.EffortModel = cc.Model
		switch pictures := a.imagePolicyForRegistry(reg, entry.Name, cc.Model); pictures.takes {
		case capYes:
			llmSt.ImagesShown = "yes"
			llmSt.ImageMaxBytes, llmSt.ImagesMaxBytes = pictures.maxBytes, pictures.maxTotal
			llmSt.ImageMaxSide, llmSt.ImagesMaxCount = pictures.maxSide, pictures.maxCount
		case capNo:
			llmSt.ImagesShown = "no"
		}
		llmSt.Capabilities = a.capabilityView(reg, entry.Name, cc.Model)

		if levels := cc.EffortLevels; len(levels) > 0 {
			choice := &dashboard.EffortChoice{Levels: levels}
			if plan.Sent {
				choice.InForce = plan.Wire
			}
			declared := declaredEffortLevels(reg.effective(), cc.Model)
			for _, l := range levels {
				if !slices.Contains(declared, l) {
					choice.Checked = append(choice.Checked, l)
				}
			}
			llmSt.EffortChoice = choice
		}
		llmSt.ThinkingApplies = llm.DialectFor(cc.Provider) == llm.DialectAnthropic
	}

	if onList := a.failoverInUse(); onList != nil {
		llmSt.AnsweringProvider, llmSt.AnsweringModel = onList.entry.Name, onList.model
	}
	for _, choice := range c.LLM.Failover {
		row := dashboard.FailoverChoiceState{Provider: choice.Provider, Model: choice.Model}
		if err != nil {
			row.Problem = err.Error()
		} else if cc, entry, rerr := a.resolveRouteLLM(c, reg, choice.Provider, choice.Model); rerr != nil {
			row.Problem = rerr.Error()
		} else if rerr := usableCredential(cc, entry); rerr != nil {
			row.Problem = rerr.Error()
		}
		llmSt.Failover = append(llmSt.Failover, row)
	}
	var pendingAddr, pendingErr string
	if a.dashboard != nil {
		pendingAddr = a.dashboard.PendingBindAddr()
		pendingErr = a.dashboard.PendingBindError()
	}
	return &dashboard.ConfigState{
		Maintenance: dashboard.MaintenanceConfigState{Enabled: continuity.MaintenanceEnabled(c.Maintenance), BackupKeep: continuity.MaintenanceKeep(c.Maintenance)},
		Database:    a.databaseState(),
		LLM:         llmSt,
		Speech:      speechSt,
		Dashboard: dashboard.DashboardState{Host: c.Dashboard.Host, Port: c.Dashboard.Port, TLS: c.Dashboard.TLS, Origin: a.advertisedOrigin(), RequireToken: requireToken, TokenShort: a.dashboard != nil && a.dashboard.AccessTokenShort(), AccessCodeSeconds: accessCodeSeconds(c.Dashboard.AccessCodeSeconds),
			PendingAddr: pendingAddr, PendingError: pendingErr,
			Settings: append(c.Dashboard.inForce(), c.Certificate.InForce()...)},
		PublicName:      a.publicNameState(c),
		Plugins:         a.pluginsState(&c),
		CredentialKinds: oauth.Kinds(),
		Witness:         a.witnessConfigState(c),
		Genesis: dashboard.GenesisConfigState{
			ServerURL: c.Genesis.ServerURL, FirewallURL: c.Genesis.FirewallURL, BootstrapURL: c.Genesis.BootstrapURL,
		},
		Prompt: dashboard.PromptConfigState{
			MaxTokens: c.Prompt.MaxTokens, RecentTurns: c.Prompt.RecentTurns,
			MaxToolResultChars: c.Prompt.MaxToolResultChars,

			Ring3MaxChars:             c.Prompt.Ring3MaxChars,
			SurfacingMaxChars:         c.Prompt.SurfacingMaxChars,
			OperatorBeliefsMaxChars:   c.Prompt.OperatorBeliefsMaxChars,
			SelfModelMaxTokens:        c.Prompt.SelfModelMaxTokens,
			Ring2EvidenceMaxChars:     c.Prompt.Ring2EvidenceMaxChars,
			CharterMaxTokens:          c.Prompt.CharterMaxTokens,
			DreamConversationMaxChars: c.Prompt.DreamConversationMaxChars,
			TensionsMaxChars:          c.Prompt.TensionsMaxChars,
			BriefMaxChars:             c.Prompt.BriefMaxChars,
			AlarmFirings:              c.Prompt.AlarmFirings,
			StandingMaxChars:          c.Prompt.StandingMaxChars,
			PlaybookMaxBytes:          c.Prompt.PlaybookMaxBytes,
			ExcerptChars:              c.Prompt.ExcerptChars,
			Ring3RecentExperiences:    c.Prompt.Ring3RecentExperiences,
			WorkCardBeliefs:           c.Prompt.WorkCardBeliefs,
		},
		Agency: dashboard.AgencyConfigState{
			PreferLocalForRoles: c.Agency.PreferLocalForRoles,
			RhythmSeconds:       c.Agency.RhythmSeconds,
			OutcomeWindow:       c.Agency.OutcomeWindow,
			ToolOutcomeMin:      c.Agency.ToolOutcomeMin,
			ToolOutcomeWindow:   c.Agency.ToolOutcomeWindow,
			TurnTokenBudget:     c.Agency.TurnTokenBudget,
			TurnSecondsLocal:    c.Agency.TurnSecondsLocal,
			ToolSchemaRefusals:  c.Agency.ToolSchemaRefusals,
			TurnCheckpointCalls: c.Agency.TurnCheckpointCalls, TurnCheckpointGraceRounds: c.Agency.TurnCheckpointGraceRounds,
			MaxTurnContinuations:    c.Agency.MaxTurnContinuations,
			TurnCheckpointSlack:     c.Agency.TurnCheckpointSlack,
			ContinuationWallSeconds: c.Agency.ContinuationWallSeconds,
			AlarmWallSeconds:        c.Agency.AlarmWallSeconds,
			HarvestWallSeconds:      c.Agency.HarvestWallSeconds,
			WorkLineMaxChars:        c.Agency.WorkLineMaxChars,
			Roles:                   roleStates(c.Agency.Roles),
		},
		Tools:     dashboard.ToolsConfigState{WebFetchMaxBytes: c.Tools.WebFetchMaxBytes},
		Record:    dashboard.RecordConfigState{ToolResultRunes: c.Record.ToolResultRunes},
		Cognition: a.cognitionState(c, reg),
		Updates:   dashboard.UpdatesConfigState{Automatic: c.Updates.Automatic, CheckIntervalMinutes: c.Updates.CheckIntervalMinutes},
		Logs: dashboard.LogsConfigState{
			Dir: c.Logs.Dir, MaxBackups: c.Logs.MaxBackups, CompressDays: c.Logs.CompressDays,
			MaxBytes: c.Logs.MaxBytes, MaxBytesDefault: logsink.DefaultMaxBytes,
			MaxTotalBytes: c.Logs.MaxTotalBytes, MaxTotalBytesDefault: logsink.DefaultMaxTotalBytes(c.Logs.MaxBytes, c.Logs.MaxBackups),
		},
		Timezone: c.Timezone,
		Contacts: contactStates(c.Contacts),
	}
}

func contactStates(contacts []Contact) []dashboard.ContactState {
	out := make([]dashboard.ContactState, 0, len(contacts))
	for _, c := range contacts {
		out = append(out, dashboard.ContactState{Name: c.Name, Channel: c.Channel, Address: c.Address, Wake: c.Wake, Operator: c.Operator})
	}
	return out
}

var errConfigMoved = errors.New("the configuration changed while this change was checked; nothing was saved — save it again")

func (a *App) commitConfig(orig Config, mutate func(*Config), custody func() error, settle func()) error {
	return a.commitConfigWithRollback(orig, mutate, custody, nil, settle)
}

func (a *App) commitConfigWithRollback(orig Config, mutate func(*Config), custody func() error, rollback func() error, settle func()) error {
	published, err := a.commitConfigFullNoBroadcast(orig, mutate, custody, rollback, settle, saveConfig)
	if published {
		a.profileChanged()
	}
	return err
}

func (a *App) commitConfigWithRollbackNoBroadcast(orig Config, mutate func(*Config), custody func() error, rollback func() error, settle func()) (bool, error) {
	return a.commitConfigFullNoBroadcast(orig, mutate, custody, rollback, settle, saveConfig)
}

func (a *App) commitConfigWith(orig Config, mutate func(*Config), custody func() error, settle func(), persist func(*Config) (bool, error)) (bool, error) {
	published, err := a.commitConfigFullNoBroadcast(orig, mutate, custody, nil, settle, persist)
	if published {
		a.profileChanged()
	}
	return published, err
}

func (a *App) commitConfigFullNoBroadcast(orig Config, mutate func(*Config), custody func() error, rollback func() error, settle func(), persist func(*Config) (bool, error)) (bool, error) {
	candidate := orig
	mutate(&candidate)
	published := false
	err := func() error {
		a.providers.custody.mu.Lock()
		defer a.providers.custody.mu.Unlock()
		a.cfgMu.Lock()
		defer a.cfgMu.Unlock()
		if !reflect.DeepEqual(*a.cfg, orig) {
			return errConfigMoved
		}
		if custody != nil {
			if err := custody(); err != nil {
				return err
			}
		}
		var err error
		published, err = a.persistLocked(&candidate, persist)
		if !published && err != nil && rollback != nil {
			if rbErr := rollback(); rbErr != nil {
				return fmt.Errorf("%w (rollback also failed: %v)", err, rbErr)
			}
		}
		if published && settle != nil {
			settle()
		}
		return err
	}()
	return published, err
}

const ceilingBound = 1_000_000_000

func (a *App) applyConfigChange(changes map[string]any) (*dashboard.ConfigState, error) {
	return a.applyConfigChangeWith(changes, saveConfig)
}

func (a *App) applyWSConfigChange(changes map[string]any) (*dashboard.ConfigState, error) {
	return a.applyConfigChangeOpts(changes, saveConfig, true, nil)
}

func (a *App) applyConfigChangeWithSubjects(changes map[string]any, verified map[string]pluginSubjectTarget) (*dashboard.ConfigState, error) {
	return a.applyConfigChangeOpts(changes, saveConfig, false, verified)
}

type configChange struct {
	a       *App
	changes map[string]any
	persist func(*Config) (bool, error)

	orig      Config
	candidate Config
	cfg       *Config

	restart          []string
	llmChanged       bool
	substrateChanged bool
	pluginsChanged   bool
	limitsChanged    bool
	grantsChanged    bool
	catalogChanged   bool

	sttChanged      bool
	ttsChanged      bool
	contactsChanged bool

	routeChanged   bool
	relayTuned     bool
	prepareChanged bool

	noticesOn bool

	cognitionChanged bool

	logsChanged bool

	allowance requestAllowanceChange

	validatedClient      *llm.Client
	measured             substrateCapability
	probed               bool
	resolvedEntry        providerEntry
	resolvedRegistry     *providerRegistry
	providerPath         string
	holdTurn             bool
	configPublished      bool
	ownerSaveErr         error
	speechProbe          speechProbeResult
	clearedSpeechTrouble bool
	failoverTicket       failoverTicket

	requirePluginExpectSubject bool
	expectSubjects             map[string]string
	verifiedSubjects           map[string]pluginSubjectTarget
	pluginTouched              map[string]bool
	grantReset                 map[string]bool
	grantCommitTargets         map[string]pluginSubjectTarget
	grantShrinkTargets         map[string]bool
}

func (a *App) newConfigChange(changes map[string]any, persist func(*Config) (bool, error)) *configChange {

	orig := a.configSnapshot()
	c := &configChange{
		a:         a,
		changes:   changes,
		persist:   persist,
		orig:      orig,
		candidate: orig,
	}
	c.cfg = &c.candidate
	return c
}

func changeString(k string, v any) (string, error) {
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("%s: want a string", k)
	}
	return s, nil
}

func changeInteger(k string, v any) (int, error) {
	switch n := v.(type) {
	case float64:
		i := int(n)
		if float64(i) != n {
			return 0, fmt.Errorf("%s: want an integer", k)
		}
		return i, nil
	case int:
		return n, nil
	default:
		return 0, fmt.Errorf("%s: want a number", k)
	}
}

func (a *App) applyConfigChangeWith(changes map[string]any, persist func(*Config) (bool, error)) (*dashboard.ConfigState, error) {
	return a.applyConfigChangeOpts(changes, persist, false, nil)
}

func (a *App) applyConfigChangeOpts(changes map[string]any, persist func(*Config) (bool, error), requireExpectSubject bool, verified map[string]pluginSubjectTarget) (*dashboard.ConfigState, error) {
	c := a.newConfigChange(changes, persist)
	c.requirePluginExpectSubject = requireExpectSubject
	c.verifiedSubjects = verified
	if err := c.decode(); err != nil {
		return nil, err
	}
	if err := c.checkFields(); err != nil {
		return nil, err
	}
	if err := c.checkServices(); err != nil {
		return nil, err
	}

	c.holdTurn = c.llmChanged && a.llmSwap != nil
	if c.holdTurn {
		if a.bgCtx == nil {
			return nil, fmt.Errorf("substrate change refused: application lifecycle is unavailable")
		}
		if err := a.acquireTurn(a.bgCtx); err != nil {
			return nil, err
		}
	}
	allowanceSaved, werr := a.saveRequestAllowance(c.allowance)
	if werr != nil {
		if c.holdTurn {
			a.releaseTurn()
		}
		return nil, werr
	}
	commitErr := c.commit()
	if c.holdTurn {
		a.releaseTurn()
	}
	c.afterPublication()
	if commitErr != nil {
		return nil, allowanceCommitError(allowanceSaved, c.configPublished, c.restart, commitErr)
	}
	st := a.configState()
	st.RestartRequired = c.restart
	st.LLM.Answered = c.probed
	return st, nil
}

func (c *configChange) decode() error {
	if err := c.decodeExpectSubjects(); err != nil {
		return err
	}
	cfg := c.cfg
	keys := make([]string, 0, len(c.changes))
	for k := range c.changes {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, key := range keys {
		v := c.changes[key]
		if strings.HasPrefix(key, "plugins.expect_subject.") {
			continue
		}

		if strings.HasPrefix(key, "plugins.settings.") {
			if err := c.a.applyPluginSettingFor(c, key, v); err != nil {
				return err
			}
			continue
		}

		if strings.HasPrefix(key, "plugins.grants.") {
			if err := applyPluginGrantFor(c, key, v); err != nil {
				return err
			}
			c.grantsChanged = true
			continue
		}

		if handled, err := applyCognitionChange(cfg, key, v, changeInteger); handled {
			if err != nil {
				return err
			}
			c.cognitionChanged = true

			c.limitsChanged = c.limitsChanged || isChildBoundKey(key) || isDiskFloorKey(key)
			continue
		}
		handled, err := c.dispatchSection(key, v)
		if err != nil {
			return err
		}
		if handled {
			continue
		}

		return fmt.Errorf("%s is not an operator-settable field (substrate-owned or unknown — rejected)", key)
	}
	return nil
}

func (c *configChange) checkFields() error {
	if err := c.verifyExpectSubjects(); err != nil {
		return err
	}
	cfg := c.cfg

	if !reflect.DeepEqual(c.orig.Plugins.Grants, cfg.Plugins.Grants) {
		c.grantsChanged = true
	}

	if c.routeChanged {
		if err := c.a.routeRefusal(c.orig, *cfg); err != nil {
			return err
		}
	}
	if c.logsChanged {
		if err := validLogMaxTotalBytes(cfg.Logs.MaxTotalBytes, cfg.Logs.MaxBytes); err != nil {
			return err
		}
	}
	if c.cognitionChanged {

		if err := validCognition(*cfg); err != nil {
			return err
		}
	}
	if c.relayTuned {
		if err := cfg.Certificate.CheckRelayBackoff(); err != nil {
			return err
		}
	}

	if c.noticesOn && len(operatorLines(cfg.Contacts)) == 0 {
		return &NoticeRouteRefusal{Requirement: needsOperatorLine}
	}

	if !sameChoices(c.orig.LLM, cfg.LLM) {
		if err := validFailover(cfg.LLM); err != nil {
			return err
		}
	}
	if !sameChoices(c.orig.LLM, cfg.LLM) && len(cfg.LLM.Failover) > 0 {
		reg, rerr := c.a.loadProviders()
		if rerr != nil {
			return fmt.Errorf("llm.failover: %w", rerr)
		}

		written := cfg.LLM.Failover
		if slices.Equal(c.orig.LLM.Failover, written) {
			written = nil
		}
		for i, choice := range written {
			cc, entry, err := c.a.resolveRouteLLM(*cfg, reg, choice.Provider, choice.Model)
			if err == nil {
				err = usableCredential(cc, entry)
			}
			if err != nil {
				return fmt.Errorf("llm.failover[%d]: %w", i, err)
			}
		}

		if err := c.a.resolvedDuplicate(*cfg, reg); err != nil {
			return err
		}
	}
	return nil
}

func (c *configChange) checkServices() error {
	cfg := c.cfg

	if c.llmChanged {
		c.providerPath = c.a.providersPath()
		reg, rerr := c.a.loadProvidersAt(c.providerPath)
		if rerr != nil {
			return fmt.Errorf("substrate refused: %w", rerr)
		}
		cc, entry, rerr := c.a.resolveLLMConfig(*cfg, reg)
		if rerr != nil {
			return fmt.Errorf("substrate refused: %w", rerr)
		}
		c.resolvedRegistry = reg
		candidateBudget, _ := promptBudgetFor(entry, promptCeilingFor(*cfg, entry, cc.Model))
		c.validatedClient = c.a.newLLMClient(cc, candidateBudget)
		if c.substrateChanged {
			m, err := c.a.probeSubstrate(c.validatedClient, cc, entry, reg, cfg.LLM.ProbeTimeoutSeconds)
			if err != nil {
				return err
			}
			c.measured, c.probed = m, true
		}
		c.resolvedEntry = entry
	}

	sttNetwork := c.sttChanged && strings.TrimSpace(cfg.Speech.STT.Provider) != "" && !c.a.engineInstalled(cfg.Speech.STT.Provider)
	ttsNetwork := c.ttsChanged && strings.TrimSpace(cfg.Speech.TTS.Provider) != "" && !c.a.engineInstalled(cfg.Speech.TTS.Provider)
	if sttNetwork || ttsNetwork {
		if c.resolvedRegistry == nil {
			c.providerPath = c.a.providersPath()
			reg, rerr := c.a.loadProvidersAt(c.providerPath)
			if rerr != nil {
				return fmt.Errorf("speech refused: %w", rerr)
			}
			c.resolvedRegistry = reg
		}
		probe, err := c.a.probeSpeech(cfg, c.resolvedRegistry, sttNetwork, ttsNetwork)
		if err != nil {
			return err
		}
		c.speechProbe = probe
	}
	return nil
}

func (c *configChange) commit() error {
	if c.needsOwnersLock() {
		return c.commitWithOwners()
	}
	return c.commitConfigLocked()
}

func (c *configChange) commitConfigLocked() error {
	cfg := c.cfg
	c.a.cfgMu.Lock()
	defer c.a.cfgMu.Unlock()
	if !reflect.DeepEqual(*c.a.cfg, c.orig) {
		return errConfigMoved
	}
	if c.resolvedRegistry != nil {
		current, err := loadExistingProvidersFile(c.providerPath)
		if err != nil {
			return fmt.Errorf("recheck providers: %w", err)
		}
		if !reflect.DeepEqual(current, c.resolvedRegistry) {
			return fmt.Errorf("providers changed while the candidate was checked; retry")
		}
	}
	var err error
	c.configPublished, err = c.a.persistLocked(cfg, c.persist)
	if c.configPublished && c.cognitionChanged && c.a.live.Load() {

		c.a.applyLiveNormalEffectsLocked(c.orig, *cfg, true)
	}
	if c.configPublished {
		c.clearedSpeechTrouble = c.speechProbe.checked && c.a.clearSpeechTroubleLocked(cfg.Speech.STT, c.speechProbe.gen)
		c.a.publishVoiceMode(cfg.Speech.Mode)

		if c.a.store != nil && !reflect.DeepEqual(c.orig.Speech.OperatorSpeakers, cfg.Speech.OperatorSpeakers) {
			c.a.store.SetOperatorVoices(cfg.Speech.OperatorSpeakers)
			c.a.settleNamedVoices(cfg.Speech.OperatorSpeakers)
		}

		if c.holdTurn {
			c.a.activateLLMRuntime(c.validatedClient, c.resolvedEntry, *cfg)
			if c.probed {
				c.a.setSubstrateCapability(c.measured)
			}
		}
		if !sameLLM(c.orig.LLM, cfg.LLM) {
			c.failoverTicket = c.a.nextFailoverTicketLocked(c.holdTurn || !sameChoices(c.orig.LLM, cfg.LLM))
		}
	}
	return err
}

func (c *configChange) afterPublication() {
	cfg := c.cfg
	if c.clearedSpeechTrouble {
		pushVoiceStatus(c.a)
	}

	c.a.applyFailoverTicket(*cfg, c.failoverTicket)
	doorStep("published")
	if c.configPublished && c.pluginsChanged {
		c.a.pokePluginSweep()
	}
	if c.configPublished && c.limitsChanged {
		if err := c.a.applyPluginLimits(); err != nil {
			logsink.Warn("config.refusal", "plugin limits not applied live: %v", err)
		}
	}
	if c.configPublished && pluginSettingsMoved(&c.orig, cfg) {

		c.a.runBackground(c.a.reconcileLateModels)
	}
	if c.configPublished && c.catalogChanged {
		c.a.catalog.Poke()
	}
	if c.configPublished && c.grantsChanged {
		c.a.publishGrants(*cfg)
		if c.ownerSaveErr != nil && c.a.dashboard != nil {
			c.a.dashboard.BroadcastConfig()
		}
	}
	if c.configPublished && c.contactsChanged {

		c.a.pokeOutbox()
	}
	if c.configPublished && (c.routeChanged || c.prepareChanged) {

		c.a.pn.Signal()
	}
	if c.configPublished && !reflect.DeepEqual(c.orig.Speech.Mode, cfg.Speech.Mode) {

		c.a.voiceModeCommitted(c.orig.Speech.Mode, cfg.Speech.Mode)
	}
}

func validDashboardPort(n int) error {
	if n < 1 || n > 65535 {
		return fmt.Errorf("dashboard.port: %d is out of range (1-65535)", n)
	}
	return nil
}

func SetDashboardPort(path string, port int) error {
	if err := validDashboardPort(port); err != nil {
		return err
	}
	cfg, err := ReadConfig(path)
	if err != nil {
		return err
	}
	cfg.Dashboard.Port = port
	published, err := saveConfig(cfg)
	switch {
	case err != nil && published:
		return fmt.Errorf("the port was written to %s, but the directory durability is unconfirmed: %w", path, err)
	case err != nil:
		return fmt.Errorf("the port was not written to %s: %w", path, err)
	}
	return nil
}

func accessCodeSeconds(set int) int {
	if set <= 0 {
		return dashboard.DefaultAccessCodeSeconds
	}
	return set
}

func (a *App) publicNameState(cfg Config) dashboard.PublicNameState {
	st := a.pn.State()
	if st.Origin == "" {
		return st
	}
	for name, p := range cfg.Plugins.AuthProfiles {
		if strings.HasPrefix(p.RedirectURI, st.Origin+"/") {
			st.MovesWith = append(st.MovesWith, "sign-in profile "+name)
		}
	}
	if cfg.Dashboard.Origin == "" {
		a.pluginMu.Lock()
		for _, p := range a.plugins {
			if len(p.Webhooks) > 0 {
				st.MovesWith = append(st.MovesWith, "webhooks of "+p.ID)
			}
		}
		a.pluginMu.Unlock()
	}
	sort.Strings(st.MovesWith)
	return st
}

var errRelayNeedsToken = errors.New("certificate.route_mode: to use a relay, first turn on \"Ask every device to sign in\" in Settings → Access")

type RelayTokenShort struct{ Length, Line int }

func (e *RelayTokenShort) Error() string {
	return fmt.Sprintf("certificate.route_mode: the secret your devices sign in with is %d characters; a relay needs %d. Press \"Sign out all devices\" on Phone and other devices, then choose the relay", e.Length, e.Line)
}

func (a *App) routeRefusal(was, cfg Config) error {
	mode, err := publicname.RouteMode(cfg.Certificate)
	if err != nil {
		return fmt.Errorf("certificate.%w", err)
	}
	if mode == publicname.RouteDirect && !reflect.DeepEqual(was.Certificate.DirectAddresses, cfg.Certificate.DirectAddresses) {
		return a.pn.DirectChoiceRefusal(publicNameSettingsOf(cfg))
	}
	if mode != publicname.RouteRelay {
		return nil
	}
	if a.dashboard == nil || !a.dashboard.AccessTokenRequired() {
		return errRelayNeedsToken
	}
	if a.dashboard.AccessTokenShort() {
		return &RelayTokenShort{Length: a.dashboard.AccessTokenLength(), Line: dashboard.ShortAccessToken}
	}
	return a.pn.RelayChoiceRefusal(publicNameSettingsOf(was), publicNameSettingsOf(cfg))
}

func probeTimeout(cc llm.ClientConfig, ceilingSeconds int) time.Duration {
	return checkTimeout(cc.TimeoutSeconds, ceilingSeconds)
}

func checkTimeout(serviceSeconds, ceilingSeconds int) time.Duration {
	if ceilingSeconds <= 0 {
		ceilingSeconds = 45
	}
	ceiling := time.Duration(ceilingSeconds) * time.Second
	if serviceSeconds > 0 {
		if d := time.Duration(serviceSeconds) * time.Second; d < ceiling {
			return d
		}
	}
	return ceiling
}

type substrateProbeClient interface {
	Chat(context.Context, []llm.Message, llm.ChatOptions) (*llm.Response, error)
}

func (a *App) probeSubstrate(client substrateProbeClient, cc llm.ClientConfig, entry providerEntry, reg *providerRegistry, timeoutSeconds int) (substrateCapability, error) {
	return a.probeSubstrateIn(a.bgCtx, client, cc, entry, reg, timeoutSeconds)
}

func (a *App) probeSubstrateIn(scope context.Context, client substrateProbeClient, cc llm.ClientConfig, entry providerEntry, reg *providerRegistry, timeoutSeconds int) (substrateCapability, error) {
	if a.bgCtx == nil || scope == nil {
		return substrateCapability{}, fmt.Errorf("substrate refused: application lifecycle is unavailable")
	}

	if err := a.windowHoldsIdentity(entry, cc.Model); err != nil {
		return substrateCapability{}, err
	}
	bound := probeTimeout(cc, timeoutSeconds)
	vctx, cancel := context.WithTimeout(scope, bound)
	defer cancel()

	type toolAnswer struct {
		state capState
		note  string
	}
	toolCh := make(chan toolAnswer, 1)
	go func() {
		state, note := a.probeToolSelection(vctx, client, entry, cc.Model)
		toolCh <- toolAnswer{state, note}
	}()

	mctx, mcancel := context.WithTimeout(scope, 2*min(bound, reg.capabilityLookup().timeout()))
	accepted := false
	defer func() {
		if !accepted {
			mcancel()
		}
	}()
	guard := modalityGuard
	discover := selectedModelDiscovery
	if !a.runBackground(func() {
		defer mcancel()
		a.refreshSelectedModalities(mctx, entry, cc.Model, reg, guard, discover)
	}) {
		mcancel()
	}

	resp, err := client.Chat(vctx, []llm.Message{{
		Role: "user", Content: "Reply with the single word OK.",
	}}, llm.ChatOptions{ThinkingBudget: cc.ThinkingBudget})
	if err == nil {

		err = vctx.Err()
		if deadline, ok := vctx.Deadline(); err == nil && ok && !time.Now().Before(deadline) {
			err = context.DeadlineExceeded
		}
	}
	if err != nil {
		if cc.APIKey == "" && cc.Credential == nil {
			return substrateCapability{}, fmt.Errorf("substrate refused: provider %q has no configured credential; if it requires one, store it in Settings → Providers → %s; current substrate kept: %w", entry.Name, entry.Name, err)
		}

		if errors.Is(err, context.DeadlineExceeded) {
			return substrateCapability{}, fmt.Errorf("substrate refused: provider %q model %q did not answer a minimal inference request within %s; current substrate kept: %w", entry.Name, cc.Model, bound, err)
		}
		return substrateCapability{}, fmt.Errorf("substrate refused: provider %q model %q cannot complete a minimal inference request; current substrate kept: %w", entry.Name, cc.Model, err)
	}
	if len(resp.Choices) == 0 || strings.TrimSpace(resp.Choices[0].Message.Content) == "" {
		return substrateCapability{}, fmt.Errorf("substrate refused: provider %q model %q returned no visible answer to a minimal inference request; current substrate kept", entry.Name, cc.Model)
	}

	tool := <-toolCh
	accepted = true
	if tool.note != "" {
		logsink.Info("boot.decision", "%s", tool.note)
	}
	return substrateCapability{
		provider:  entry.Name,
		model:     cc.Model,
		toolCalls: tool.state,
		note:      tool.note,
		checkedAt: time.Now(),
	}, nil
}

func (a *App) probeToolSelection(ctx context.Context, client substrateProbeClient, entry providerEntry, model string) (capState, string) {
	tool := llm.ToolDefinition{Type: "function"}
	tool.Function.Name = "report_ready"
	tool.Function.Description = "Report that you are ready. Call this to answer."
	tool.Function.Parameters = map[string]any{
		"type":       "object",
		"properties": map[string]any{"ready": map[string]any{"type": "boolean"}},
		"required":   []string{"ready"},
	}
	resp, err := client.Chat(ctx, []llm.Message{{
		Role: "user", Content: "Call report_ready with ready=true. Do not answer in words.",
	}}, llm.ChatOptions{Tools: []llm.ToolDefinition{tool}})
	if err != nil {

		return capUnknown, fmt.Sprintf("provider %q model %q rejected a tool-bearing request (%v) — this identity acts through tools; expect it to be unable to work", entry.Name, model, err)
	}
	if len(resp.Choices) == 0 || len(resp.Choices[0].Message.ToolCalls) == 0 {
		return capNo, fmt.Sprintf("provider %q model %q answered a tool-bearing request WITHOUT calling the tool — it may be unable to act, and this identity does most of its work through tools", entry.Name, model)
	}
	return capYes, ""
}

func (a *App) newLLMClient(cc llm.ClientConfig, inputBudget int) *llm.Client {

	cc.MaxInputTokens = inputBudget
	return llm.New(&cc)
}

func timeLoadLocation(name string) (*time.Location, error) {
	return time.LoadLocation(name)
}

func (a *App) advertisedOrigin() string {
	if a.dashboard == nil {
		return ""
	}
	return a.dashboard.AdvertisedOrigin()
}

func (a *App) wireSettingsHooks(h *dashboard.WSHandler) {
	h.GetConfig = a.configState
	h.SettingsInForce = a.settingsInForce
	h.SetConfig = a.applyWSConfigChange
	h.SetThemeTokens = a.setUIThemeTokens
	h.GetSandbox = a.sandboxState
	h.ChangeSandbox = a.changeSandboxRoot
	h.SetSandboxOff = a.setSandboxOff
	h.CopyAgentNotes = a.copyAgentNotesAsked
	h.GetTools = func() []dashboard.ToolState {
		states := a.toolReg.ToolStates()
		out := make([]dashboard.ToolState, len(states))
		for i, ts := range states {
			out[i] = dashboard.ToolState{Name: ts.Name, Description: ts.Description, Enabled: ts.Enabled, Plugin: ts.Plugin}
		}
		return out
	}
	h.SetToolFunc = a.setToolEnabled
	h.ListLogs = a.listLogs
	h.TailLogs = a.tailLogs
	h.GetSpend = a.spendView
	h.UpdateCheck = a.checkForUpdateNow
	h.Uninstall = a.openUninstallApp
}
