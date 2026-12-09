package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"maps"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/llm"
	"github.com/aiii-dot-id/aii-os/internal/oauth"
)

func (a *App) setProviderInfo(in dashboard.ProviderEdit) error {

	var chat *bool
	if in.Chat {
		yes := true
		chat = &yes
	}
	return a.setProviderWith(providerEntry{
		Name: in.Name, APIType: in.APIType, URL: in.Endpoint, Chat: chat,
		Local:  in.Local,
		APIKey: in.APIKey, APIKeyEnv: in.APIKeyEnv, Credential: in.Credential,
		DefaultModel: in.DefaultModel, SubscribeURL: in.SubscribeURL,
		ContextLength: in.ContextLength, MaxOutputTokens: in.MaxOutputTokens,

		ReasoningEffort: in.ReasoningEffort, ThinkingBudget: in.ThinkingBudget, ThinkingMode: in.ThinkingMode, ThinkingDisplay: in.ThinkingDisplay,
		Temperature: in.Temperature, TopP: in.TopP, Extra: in.Extra, Cache: in.Cache,
		Default: in.Default, Models: in.ConfiguredModels,
		EmbeddingsModel: in.EmbeddingsModel,
	}, !in.ClearKey, true, !in.SetEmbeddingsModel, !in.SetLocal)
}

const (
	defaultModelListTimeoutSeconds = 3
	defaultModelListCacheSeconds   = 60
)

func (a *App) modelListBounds() (timeout, kept time.Duration) {
	var c Config
	if a.cfg != nil {
		c = a.configSnapshot()
	}
	return time.Duration(modelListTimeoutSetting.n(c)) * time.Second, time.Duration(modelListCacheSetting.n(c)) * time.Second
}

const (
	probeOK                = "ok"
	probeAuthRequired      = "auth_required"
	probeNoCredential      = "no_credential"
	probeCredentialExpired = "credential_expired"
	probeUnreachable       = "unreachable"
	probeKeyRefused        = "key_refused"
	probeInvalidURL        = "invalid_url"
)

type providerProbe struct {
	state     string
	reason    string
	models    []string
	meta      map[string]modelMeta
	checkedAt time.Time
	key       string
}

func retainNativeCapabilities(fresh, previous providerProbe) providerProbe {
	if fresh.key != previous.key || fresh.state != probeOK {
		return fresh
	}
	for model, old := range previous.meta {
		if !old.answers() || !modelOffered(fresh.models, fresh.meta, model) {
			continue
		}
		row := fresh.meta[model]

		row.Input, row.Output = keepUnanswered(row.Input, old.Input), keepUnanswered(row.Output, old.Output)
		if row.Tools == nil {
			row.Tools = old.Tools
		}
		if fresh.meta == nil {
			fresh.meta = make(map[string]modelMeta)
		}
		fresh.meta[model] = row
	}
	return fresh
}

func keepUnanswered(fresh, old map[string]bool) map[string]bool {
	out := maps.Clone(fresh)
	for kind, v := range old {
		if _, said := out[kind]; !said {
			if out == nil {
				out = map[string]bool{}
			}
			out[kind] = v
		}
	}
	return out
}

func probeKey(e providerEntry) string {

	e.EffortLevels = nil
	e.CatalogueAuthor = ""

	e.CapabilityCatalogue = nil

	e.ContextLength, e.MaxOutputTokens, e.DefaultModel, e.Default = 0, 0, "", false
	e.ReasoningEffort, e.ThinkingBudget, e.ThinkingMode, e.ThinkingDisplay = "", 0, "", ""
	e.Temperature, e.TopP = nil, nil

	e.Speech = nil
	data, _ := json.Marshal(e)
	hash := sha256.Sum256(data)
	return string(hash[:])
}

func (a *App) cachedProviderProbes(reg *providerRegistry) (fresh map[string]providerProbe, unchanged map[string]bool) {
	_, kept := a.modelListBounds()
	now := time.Now()
	a.providers.runtime.mu.Lock()
	defer a.providers.runtime.mu.Unlock()
	fresh = make(map[string]providerProbe, len(reg.Providers))
	for _, e := range reg.Providers {
		if !chatProvider(e) {
			continue
		}
		st, ok := a.providers.runtime.provStatus[e.Name]
		if !ok || st.key != probeKey(e) {
			continue
		}
		if now.Sub(st.checkedAt) < kept {
			fresh[e.Name] = st
			continue
		}
		if unchanged == nil {
			unchanged = make(map[string]bool)
		}
		unchanged[e.Name] = true
	}
	return fresh, unchanged
}

func (a *App) probeProviders(reg *providerRegistry) map[string]providerProbe {
	_, kept := a.modelListBounds()
	now := time.Now()
	a.providers.runtime.mu.Lock()
	if a.providers.runtime.provStatus == nil {
		a.providers.runtime.provStatus = make(map[string]providerProbe)
	}
	var stale []providerEntry
	out := make(map[string]providerProbe, len(reg.Providers))
	for _, e := range reg.Providers {
		if !chatProvider(e) {
			continue
		}
		st, ok := a.providers.runtime.provStatus[e.Name]
		if ok && st.key == probeKey(e) && now.Sub(st.checkedAt) < kept {
			out[e.Name] = st
			continue
		}
		stale = append(stale, e)
	}
	a.providers.runtime.mu.Unlock()

	if len(stale) > 0 {
		type res struct {
			name string
			st   providerProbe
		}
		ch := make(chan res, len(stale))
		for _, e := range stale {
			go func(e providerEntry) {
				ch <- res{e.Name, a.probeOne(e)}
			}(e)
		}
		results := make([]res, 0, len(stale))
		for range stale {
			results = append(results, <-ch)
		}
		a.providers.runtime.mu.Lock()
		for _, r := range results {
			st := r.st
			prev := a.providers.runtime.provStatus[r.name]
			st = retainNativeCapabilities(st, prev)

			if st.state != probeOK && len(prev.models) > 0 {
				st.models = prev.models
				if st.key == prev.key {
					st.meta = prev.meta
				}
			}
			if st.state != prev.state || st.reason != prev.reason {
				logsink.Info("providers.decision", "%s — %s%s (%d model(s) listed)", r.name, st.state, reasonSuffix(st.reason), len(st.models))
			}
			a.providers.runtime.provStatus[r.name] = st
			out[r.name] = st
		}
		a.providers.runtime.mu.Unlock()
	}
	return out
}

func (a *App) probeOne(e providerEntry) providerProbe {
	st := providerProbe{checkedAt: time.Now(), key: probeKey(e)}
	if !validProviderURL(e.URL) {
		st.state = probeInvalidURL
		return st
	}
	timeout, _ := a.modelListBounds()
	ctx, cancel := context.WithTimeout(a.lifetime(), timeout)
	defer cancel()

	models, meta, err := a.discoverMetaForEntry(ctx, e, e.APIKey)

	withheld, set := keyWithheldReason(e, a.llmBlockEnvFor(e))
	switch {
	case err == nil:
		st.state = probeOK
		st.models, st.meta = models, meta
		if set {
			st.reason = withheld
		}
	case errors.Is(err, errAuthRequired):

		st.state = probeAuthRequired
		st.reason = withheld
	case e.Credential != "" && classifyCredentialErr(err) != "":

		st.state = classifyCredentialErr(err)
		st.reason = err.Error()
		if r := signInReason(e.Credential); r != "" && st.state == probeNoCredential && errors.Is(err, errNotSignedIn) {

			st.reason = r
		}
	case e.Credential == "" && (errors.Is(err, errCredentialRejected) || errors.Is(err, llm.ErrInvalidAPIKey)):

		st.state = probeKeyRefused
		st.reason = err.Error()
	default:
		st.state = probeUnreachable
		st.reason = err.Error()
		if set {
			st.reason = withheld + " — " + err.Error()
		}
	}
	return st
}

func keyWithheldReason(e providerEntry, blockEnv string) (why string, set bool) {
	if e.APIKey != "" || e.APIKeyEnv != "" || e.Credential != "" || (blockEnv != "" && blockEnvIsFor(e, blockEnv)) {
		return "", false
	}
	env, withheld, home := lentKeyEnv(e)
	if env != "" || withheld == "" {
		return "", false
	}
	return fmt.Sprintf("no key was sent: %s is %s's own key variable and goes only to %s, and this entry is at %s. "+
		"To send a key here, enter it in API KEY, or name a variable for this entry (api_key_env) in providers.json",
		withheld, e.Name, home, addressOrigin(e.URL)), os.Getenv(withheld) != ""
}

func signInReason(kind string) string {
	switch kind {
	case "claude-code":
		return "Sign in to Claude Code on this computer and your subscription works here. No key is needed."
	case "codex":
		return "Sign in to the Codex app on this computer and your subscription works here. No key is needed."
	}
	return ""
}

func classifyCredentialErr(err error) string {
	switch {
	case errors.Is(err, oauth.ErrOwnerRefreshRequired), errors.Is(err, oauth.ErrGrantInvalid):

		return probeCredentialExpired
	case errors.Is(err, errCredentialUnavailable):
		return probeNoCredential
	}
	return ""
}

func validProviderURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func validEnvName(name string) bool {
	for i, r := range name {
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || r == '_' || (i > 0 && r >= '0' && r <= '9') {
			continue
		}
		return false
	}
	return name != ""
}

func (a *App) providerDirectory() dashboard.ProviderDirectory {
	return a.providerDirectoryWith(true)
}

func (a *App) providerDirectoryCached() dashboard.ProviderDirectory {
	return a.providerDirectoryWith(false)
}

func (a *App) providerDirectoryWith(probe bool) dashboard.ProviderDirectory {
	dir := dashboard.ProviderDirectory{
		SkipSignInWithValidToken: a.configSnapshot().Dashboard.skipSignInWithValidToken(),
		ProvidersUnchecked:       !probe,
	}
	reg, err := a.loadProviders()
	if err != nil {
		logsink.Warn("providers.error", "%v", err)
		dir.Error = err.Error()
		return dir
	}

	var probes map[string]providerProbe
	var unchanged map[string]bool
	if probe {
		probes = a.probeProviders(reg)
		dir.Local = a.localModelStateFrom(reg, probes)
	} else {
		probes, unchanged = a.cachedProviderProbes(reg)
		dir.Local = a.localModelStateCached(reg, probes)
	}
	dir.Providers = a.providerInfosFrom(reg, probes)
	if len(unchanged) > 0 {
		for i := range dir.Providers {
			if unchanged[dir.Providers[i].Name] {
				dir.Providers[i].StatusUnchanged = true
			}
		}
	}
	dir.Broken = brokenProviderInfo(reg)
	return dir
}

func (a *App) providerInfos(reg *providerRegistry) []dashboard.ProviderInfo {
	return a.providerInfosFrom(reg, a.probeProviders(reg))
}

func (a *App) providerInfosFrom(reg *providerRegistry, probes map[string]providerProbe) []dashboard.ProviderInfo {
	out := make([]dashboard.ProviderInfo, 0, len(reg.Providers))
	live := make([][]string, 0, len(reg.Providers))
	for _, e := range reg.Providers {
		pr := probes[e.Name]
		var offered []string
		if pr.state == probeOK {
			offered = pr.models
		}
		live = append(live, offered)

		models := mergeDistinct(e.Models, seedModelsFor(e.Name), pr.models)
		if e.DefaultModel != "" {
			models = mergeDistinct([]string{e.DefaultModel}, models)
		}
		dialect := entryDialect(e)
		explicit := false
		var retentions []string
		if cap, ok := reg.effective().capabilityFor(effortModelFor(e)); ok {
			explicit = cap.cacheBreakpoints()
			retentions = cap.CacheRetentions
		}
		cache := e.Cache
		if cache == nil {
			if effective, err := llm.ResolveCachePolicy(nil, e.Extra, dialect, explicit, retentions); err == nil && effective != (llm.CachePolicy{}) {
				cache = &effective
			}
		}
		out = append(out, dashboard.ProviderInfo{
			Chat: chatProvider(e), Speech: speechInfo(e), Local: e.Local,
			Name: e.Name, APIType: e.APIType, Endpoint: e.URL, EmbeddingsModel: e.EmbeddingsModel,
			CacheModes: llm.CacheModes(dialect, explicit), CacheTTLs: llm.CacheTTLs(dialect, explicit, retentions), CacheDiagnostics: dialect == llm.DialectAnthropic, CacheKeySupported: dialect == llm.DialectOpenAI || dialect == llm.DialectResponses,
			HasKey: e.APIKey != "", APIKeyEnv: e.APIKeyEnv, Credential: e.Credential,
			CredentialInfo: a.credentialInfo(e), DifferingFormatOptions: e.differingFormatOptions,
			CanSignIn:    canSignIn(e),
			SignInUnmet:  signInUnmet(e),
			SignIn:       a.signInView("provider:" + e.Name),
			DefaultModel: e.DefaultModel, SubscribeURL: e.SubscribeURL,
			ContextLength: e.ContextLength, MaxOutputTokens: e.MaxOutputTokens,

			ReasoningEffort: e.ReasoningEffort,
			EffortLevels:    effortLevelsFor(reg.effective(), e, effortModelFor(e)),
			EffortModel:     effortModelFor(e),
			Capabilities:    a.capabilityView(reg, e.Name, effortModelFor(e)),
			SummaryField:    summaryFieldFor(e), SummaryLevels: llm.ReasoningSummaryLevels(entryDialect(e)),
			ThinkingBudget: e.ThinkingBudget, ThinkingMode: e.ThinkingMode, ThinkingDisplay: displayOnCard(e),
			Temperature: e.Temperature, TopP: e.TopP, Extra: e.Extra, Cache: cache,
			Default: e.Default, Models: models, ConfiguredModels: e.Models, Status: pr.state, StatusReason: pr.reason,
		})
	}
	markPreselect(out, live)
	return out
}

type oauthAdapter struct{ s *oauth.Source }

func (a oauthAdapter) Credential(ctx context.Context) (llm.Credential, error) {
	c, err := a.s.Credential(ctx)
	if err != nil {
		return llm.Credential{}, err
	}
	return llm.Credential{Token: c.Token, Headers: c.Headers, Gen: c.Gen}, nil
}

func (a oauthAdapter) Stale(ctx context.Context, gen uint64) error { return a.s.Stale(ctx, gen) }

func (a *App) entryTransport(e providerEntry, apiKey string) (llm.ClientConfig, error) {

	cc := llm.ClientConfig{Endpoint: e.URL, Provider: e.APIType, APIKey: apiKey, ToolRefusals: a.toolRefusals, Entry: e.Name, Sent: a.sentRequests, Headers: entryHeaders(e)}
	if e.Credential == "" {
		if err := llm.ValidateStaticAPIKey(e.Name, apiKey); err != nil {
			return llm.ClientConfig{}, err
		}
		return cc, nil
	}
	if err := credentialAddressRefusal(e); err != nil {
		return llm.ClientConfig{}, err
	}
	src, cerr := a.credentialSource(e.Credential, e.CredentialOptions, e.signIn)
	if cerr != nil {
		return llm.ClientConfig{}, fmt.Errorf("provider %q credential: %w", e.Name, cerr)
	}
	if err := oauthUserAgentRefusal(e); err != nil {
		return llm.ClientConfig{}, err
	}
	if b := src.BaseURL(); b != "" {
		cc.Endpoint = b
	}
	if d := src.Dialect(); d != "" {
		cc.Provider = d
	}
	cc.APIKey = ""
	cc.Credential = oauthAdapter{src}
	cc.AnthropicOAuthBillingText = src.BillingText()
	profile := e.ClaudeCode
	if profile == nil {
		for _, shipped := range embeddedRegistry().Providers {
			if shipped.Credential == e.Credential && shipped.ClaudeCode != nil {
				profile = shipped.ClaudeCode
				break
			}
		}
	}
	if profile != nil && profile.Enabled {
		resolved := *profile
		resolved.Version = e.CredentialOptions["client_version"]
		resolved.Headers = operatorHeadersOver(resolved.Headers, e.Credential, e.CredentialOptions)
		if err := resolved.Validate(); err != nil {
			return llm.ClientConfig{}, fmt.Errorf("provider %q wire profile: %w", e.Name, err)
		}
		cc.ClaudeCode = &resolved
	}

	return cc, nil
}

func operatorHeadersOver(headers map[string]string, credential string, options map[string]string) map[string]string {
	shipped := map[string]string{}
	for _, e := range embeddedRegistry().Providers {
		if e.Credential == credential && len(e.CredentialOptions) > 0 {
			shipped = e.CredentialOptions
			break
		}
	}
	out := maps.Clone(headers)
	if out == nil {
		out = map[string]string{}
	}
	for k, v := range options {
		name, ok := strings.CutPrefix(k, "header_")
		if !ok || name == "" || v == shipped[k] {
			continue
		}
		for have := range out {
			if strings.EqualFold(have, name) {
				delete(out, have)
			}
		}
		out[name] = v
	}
	return out
}

func oauthUserAgentRefusal(e providerEntry) error {
	if e.Credential == "" || e.OAuth == "" {
		return nil
	}
	for k, v := range e.CredentialOptions {
		if strings.EqualFold(k, "header_User-Agent") && v != "" {
			return nil
		}
	}
	return &llm.HeaderNotConfiguredError{Header: "User-Agent", Key: `credential_options "header_User-Agent"`}
}

type HeaderConfigError struct {
	Entry  string
	Header string
	Keys   []string
}

func (e *HeaderConfigError) Error() string {
	if len(e.Keys) == 1 {
		return fmt.Sprintf("provider %q: %s in providers.json is empty; an empty header value is not sent and nothing stands in for it: set a value or remove the key", e.Entry, e.Keys[0])
	}
	return fmt.Sprintf("provider %q: the %s request header has two different values in this identity's providers.json, %s and %s, and neither outranks the other: make them equal or remove one", e.Entry, e.Header, e.Keys[0], e.Keys[1])
}

func entryHeaderRefusal(e providerEntry, lent *lentFacts) error {
	lentOption := func(k string) bool {
		_, ok := lent.optionsOrNil()[k]
		return ok
	}
	ownProfile := e.ClaudeCode != nil && !lent.lentFact("claude_code")
	type setting struct{ key, value string }
	own := map[string]setting{}
	var refused error
	note := func(name, key, value string, isOwn bool) {
		if refused != nil {
			return
		}
		if value == "" {
			refused = &HeaderConfigError{Entry: e.Name, Header: name, Keys: []string{key}}
			return
		}
		if !isOwn {
			return
		}
		l := strings.ToLower(name)
		if prev, ok := own[l]; ok && prev.value != value {
			refused = &HeaderConfigError{Entry: e.Name, Header: name, Keys: []string{prev.key, key}}
			return
		}
		own[l] = setting{key, value}
	}
	for _, k := range slices.Sorted(maps.Keys(e.Headers)) {
		note(k, fmt.Sprintf("headers[%q]", k), e.Headers[k], true)
	}
	for _, k := range slices.Sorted(maps.Keys(e.CredentialOptions)) {
		if name, ok := strings.CutPrefix(k, "header_"); ok && name != "" {
			note(name, fmt.Sprintf("credential_options[%q]", k), e.CredentialOptions[k], !lentOption(k))
		}
	}
	if e.ClaudeCode != nil {
		for _, k := range slices.Sorted(maps.Keys(e.ClaudeCode.Headers)) {
			note(k, fmt.Sprintf("claude_code.headers[%q]", k), e.ClaudeCode.Headers[k], ownProfile)
		}
	}
	if refused != nil {
		return refused
	}

	own = map[string]setting{}
	for _, k := range slices.Sorted(maps.Keys(e.CapabilityCatalogueHeaders)) {
		note(k, fmt.Sprintf("capability_catalogue_headers[%q]", k), e.CapabilityCatalogueHeaders[k], true)
	}
	return refused
}

func capFieldAdmission(eff *effectiveCaps, e providerEntry, d llm.Dialect, model string) llm.CapFieldAdmission {
	if d != llm.DialectOpenAI || !atVendorsAddress(e) {
		return llm.CapFieldNoRetry
	}
	capability, ok := eff.capabilityFor(model)
	if !ok {
		return llm.CapFieldNoModelRow
	}
	if capability.MaxCompletionTokens == nil {
		return llm.CapFieldRowUnset
	}
	return llm.CapFieldNoRetry
}

func (a *App) clientConfigForEntry(eff *effectiveCaps, e providerEntry, cfg LLMConfig, model, apiKey string) (llm.ClientConfig, error) {
	if cap, ok := eff.capabilityFor(model); ok && cap.MaxOutputTokens < 0 {
		return llm.ClientConfig{}, fmt.Errorf("model %q has a negative output maximum", model)
	} else if ok && cap.ContextLength < 0 {
		return llm.ClientConfig{}, fmt.Errorf("model %q has a negative context window", model)
	}
	e = limitModelOutput(e, model, eff)
	cc, err := a.entryTransport(e, providerAPIKey(e, apiKey, keyEnvFor(cfg.Provider, cfg.APIKeyEnv, e)))
	if err != nil {
		return llm.ClientConfig{}, err
	}
	cc.Model = model
	cc.ThinkingBudget = e.ThinkingBudget

	cc.ThinkingMode = thinkingShapeFor(eff, e, model)
	cc.ThinkingDisplay = e.ThinkingDisplay
	cc.ReplayReasoning = e.ReplayReasoning
	cc.ReasoningEffort = e.ReasoningEffort

	cc.EffortLevels = effortLevelsFor(eff, e, model)
	cc.MaxOutputTokens = e.MaxOutputTokens
	cc.Temperature = e.Temperature
	cc.TopP = e.TopP
	cc.Extra = e.Extra
	cc.Cache = e.Cache
	if capability, ok := eff.capabilityFor(model); ok {

		responses := llm.DialectFor(cc.Provider) == llm.DialectResponses
		cc.ExplicitCache = capability.cacheBreakpoints() && !responses
		cc.MaxCompletionTokens = capability.modernOutputLimit() && !responses
		cc.CacheRetentions = capability.CacheRetentions
	}

	cc.CapFieldRetry = capFieldAdmission(eff, e, llm.DialectFor(cc.Provider), model)
	if _, err := llm.ResolveCachePolicy(cc.Cache, cc.Extra, llm.DialectFor(cc.Provider), cc.ExplicitCache, cc.CacheRetentions); err != nil {
		return llm.ClientConfig{}, err
	}
	cc.TimeoutSeconds = cfg.TimeoutSeconds
	cc.NoStream = cfg.Stream != nil && !*cfg.Stream
	cc.Retries = cfg.Retries
	cc.RetryBackoffMS = cfg.RetryBackoffMS
	return cc, nil
}

func (a *App) birthEntry(name, endpoint, model string) (providerEntry, *effectiveCaps, error) {

	e := providerEntry{Name: name, URL: endpoint, DefaultModel: model, typedOnly: true}
	reg, err := a.loadProviders()
	if err != nil {
		return providerEntry{}, nil, err
	}
	if name == "" {
		return e, reg.effective(), nil
	}
	for _, stored := range reg.Providers {
		if stored.Name != name {
			continue
		}
		e = stored
		if endpoint != "" && !sameOrigin(endpoint, stored.URL) {

			if !stored.Local {
				return providerEntry{}, nil, birthAddressRefusal(stored, endpoint)
			}
			e.APIKey, e.APIKeyEnv, e.VendorKeyEnv = "", "", ""
			e.Credential, e.CredentialOptions = "", nil
			e.typedOnly = true
		}
		if endpoint != "" {
			e.URL = endpoint
		}
		if model != "" {
			e.DefaultModel = model
		}
		return e, reg.effective(), nil
	}
	return e, reg.effective(), nil
}

func birthAddressRefusal(stored providerEntry, endpoint string) error {
	shown := func(raw string) string {
		if o := addressOrigin(raw); o != "" {
			return o
		}
		return raw
	}
	return &keyAddressError{fmt.Sprintf("provider %q is at %s, and this birth names %s. A birth asks a provider only at the address providers.json holds for it, except the operator's own local server, so nothing was asked. To birth at another address, change the address in providers.json.",
		stored.Name, shown(stored.URL), shown(endpoint))}
}

func apiVersionInPath(base string) bool {
	u, err := url.Parse(base)
	if err != nil {
		return false
	}
	for _, seg := range strings.Split(u.Path, "/") {
		if len(seg) >= 2 && (seg[0] == 'v' || seg[0] == 'V') && seg[1] >= '0' && seg[1] <= '9' {
			return true
		}
	}
	return false
}

func (a *App) discoveredMeta(provider, model string) (m modelMeta, found bool, listed int, named bool) {
	a.providers.runtime.mu.Lock()
	defer a.providers.runtime.mu.Unlock()
	pr := a.providers.runtime.provStatus[provider]
	m, found = pr.meta[model]
	return m, found, len(pr.models), modelOffered(pr.models, pr.meta, model)
}

func (a *App) discoveredCapabilities(entry providerEntry, model string) (modelMeta, bool) {
	a.providers.runtime.mu.RLock()
	defer a.providers.runtime.mu.RUnlock()
	pr := a.providers.runtime.provStatus[entry.Name]
	row, found := pr.meta[model]
	if pr.key != probeKey(entry) || !found || !row.answers() && row.Context == 0 && row.MaxOut == 0 {
		return modelMeta{}, false
	}
	row.Input, row.Output = maps.Clone(row.Input), maps.Clone(row.Output)
	return row, true
}

func markPreselect(out []dashboard.ProviderInfo, live [][]string) {
	for i := range out {
		if out[i].Credential != "" && out[i].Status == probeOK {
			out[i].Preselect = true
			out[i].PreselectWhy = "a working " + out[i].Credential + " credential is on this machine — no key needed"
			return
		}
	}
	for i := range out {
		if out[i].Local && out[i].Chat && out[i].Status == probeOK && i < len(live) && len(live[i]) > 0 {
			out[i].Preselect = true
			out[i].PreselectModel = live[i][0]
			if slices.Contains(live[i], out[i].DefaultModel) {
				out[i].PreselectModel = out[i].DefaultModel
			}
			return
		}
	}
	for i := range out {
		if out[i].Default {
			out[i].Preselect = true
			return
		}
	}
}

func (a *App) credentialInfo(e providerEntry) *dashboard.CredentialInfo {
	if e.Credential == "" {
		return nil
	}
	src, err := a.credentialSource(e.Credential, e.CredentialOptions, e.signIn)
	if err != nil {
		return &dashboard.CredentialInfo{Kind: e.Credential, Error: err.Error()}
	}
	i := src.Info()
	out := &dashboard.CredentialInfo{
		Kind: i.Kind, Plan: i.Plan, Tier: i.Tier, IsAPIKey: i.IsAPIKey, Path: i.Path, Error: i.Error,
	}

	if i.Refused {
		out.Expired = true
	} else if !i.ExpiresAt.IsZero() && !i.Renews {

		usable := i.ExpiresAt.Add(-oauth.ExpirySkew)
		out.ExpiresAt = usable.UTC().Format(time.RFC3339)
		out.Expired = !time.Now().Before(usable)
	}
	return out
}

const credentialWarnWindow = 30 * time.Minute

func (a *App) credentialWarning() string {
	entry := a.currentProvider()
	if entry.Credential == "" {
		return ""
	}
	src, err := a.credentialSource(entry.Credential, entry.CredentialOptions, entry.signIn)
	if err != nil {
		return ""
	}
	i := src.Info()
	now := time.Now()
	if i.Refused {
		return credentialWarningFor(entry.Credential, true, now, now)
	}
	if i.ExpiresAt.IsZero() || i.Renews {
		return ""
	}

	return credentialWarningFor(entry.Credential, i.Owned, i.ExpiresAt.Add(-oauth.ExpirySkew).Truncate(time.Second), now)
}

func credentialWarningFor(kind string, owned bool, usable, now time.Time) string {
	left := usable.Sub(now)
	if left > credentialWarnWindow {
		return ""
	}
	remedy := "refresh it with its own tool"
	if owned {
		remedy = "sign in again"
	}
	if left <= 0 {
		return fmt.Sprintf("the %s credential is no longer usable — %s; the identity cannot think until you do", kind, remedy)
	}
	return fmt.Sprintf("the %s credential becomes unusable in %d min — %s", kind, int(left.Minutes())+1, remedy)
}

func entryDialect(e providerEntry) llm.Dialect {
	if e.Credential != "" {
		if d := oauth.Dialect(e.Credential, e.CredentialOptions); d != "" {
			return llm.DialectFor(d)
		}
	}
	return llm.DialectFor(e.APIType)
}

func summaryFieldFor(e providerEntry) string {
	return llm.ReasoningSummaryField(entryDialect(e))
}

func displayOnCard(e providerEntry) string {
	d := entryDialect(e)
	if llm.ReasoningSummaryField(d) == "" {
		return e.ThinkingDisplay
	}
	plan := llm.PlanReasoningSummary(d, e.ThinkingDisplay)
	if !plan.Sent {
		return ""
	}
	return plan.Wire
}

func cardDialect(e providerEntry) llm.Dialect {
	if e.Credential != "" && e.CredentialOptions == nil {
		lent := providerRegistry{Providers: []providerEntry{e}}
		fillEmbeddedCredentialOptions(&lent)
		e = lent.Providers[0]
	}
	return entryDialect(e)
}

func displayFromCard(e providerEntry, stored *providerEntry) string {
	if stored == nil || llm.ReasoningSummaryField(entryDialect(*stored)) == "" {
		return e.ThinkingDisplay
	}
	if displayOnCard(*stored) == e.ThinkingDisplay {
		return stored.ThinkingDisplay
	}
	switch e.ThinkingDisplay {
	case "":
		return llm.SummaryOmitted
	case llm.ReasoningSummaryDefault(cardDialect(e)):
		return ""
	}
	return e.ThinkingDisplay
}

func effortModelFor(e providerEntry) string {
	if e.DefaultModel != "" {
		return e.DefaultModel
	}
	if len(e.Models) > 0 {
		return e.Models[0]
	}
	return ""
}

func reasonSuffix(r string) string {
	if r == "" {
		return ""
	}
	return ": " + r
}

func seedModelsFor(name string) []string {
	if e := entryNamed(embeddedRegistry(), name); e != nil {
		return e.Models
	}
	return nil
}

func (a *App) askWindowIfUndeclaredIn(reg *providerRegistry, llmCfg LLMConfig) {
	entry, err := selectProvider(llmCfg, reg)
	if err != nil {
		return
	}
	model := llmCfg.Model
	if model == "" {
		model = entry.DefaultModel
	}
	row, _ := reg.effective().capabilityFor(model)
	if entry.ContextLength > 0 && entry.MaxOutputTokens > 0 && (!atVendorsAddress(*entry) || row.ContextLength > 0) {
		return
	}
	a.probeProviders(&providerRegistry{Providers: []providerEntry{*entry}})
}

func (a *App) askWindowIfUndeclared(llmCfg LLMConfig) {
	if reg, err := a.loadProviders(); err == nil {
		a.askWindowIfUndeclaredIn(reg, llmCfg)
	}
}

func (a *App) capabilityView(reg *providerRegistry, provider, model string) *dashboard.ModelCapabilities {
	e := entryNamed(reg, provider)
	if e == nil || model == "" {
		return nil
	}
	caps := a.modelCapabilitiesFor(reg, *e, model)
	line := func(kind string, ans capAnswer) dashboard.CapabilityLine {
		return dashboard.CapabilityLine{Kind: kind, State: ans.state.String(), From: capabilitySaidBy(*e, caps, ans)}
	}
	view := &dashboard.ModelCapabilities{Model: model, Tools: line("tools", caps.tools)}
	for _, kind := range inputKinds {
		l := line(kind, caps.input[kind])
		l.Types = sentTypes(entryDialect(*e), kind)
		l.NotSent = l.State == "yes" && len(l.Types) == 0
		view.Takes = append(view.Takes, l)
	}
	for _, kind := range outputKinds {
		view.Gives = append(view.Gives, line(kind, caps.output[kind]))
	}
	figure := func(figures []capFigure) dashboard.CapabilityFigure {
		if len(figures) == 0 {
			return dashboard.CapabilityFigure{From: capabilitySaidBy(*e, caps, capAnswer{})}
		}
		f := figures[0]
		return dashboard.CapabilityFigure{Tokens: f.value, From: capabilitySaidBy(*e, caps, capAnswer{from: f.from, at: f.at})}
	}
	view.Window, view.OutputLimit = figure(caps.windows), figure(caps.outLimits)
	return view
}

var kindTypes = map[string][]string{
	"image": {"image/png", "image/jpeg", "image/gif", "image/webp"},
	"pdf":   {"application/pdf"},
	"audio": {"audio/wav", "audio/mpeg", "audio/aac", "audio/ogg", "audio/flac", "audio/aiff"},
	"video": {"video/mp4", "video/mpeg", "video/quicktime", "video/webm", "video/x-flv", "video/x-ms-wmv", "video/3gpp"},
}

func sentTypes(d llm.Dialect, kind string) []string {
	var types []string
	for _, t := range kindTypes[kind] {
		if llm.Writes(d, t) {
			types = append(types, t)
		}
	}
	return types
}

func capabilitySaidBy(e providerEntry, caps modelCaps, ans capAnswer) string {
	at := func() string { return ans.at.UTC().Format("2006-01-02 15:04 UTC") }
	switch ans.from {
	case capFromOperator:
		return "your providers.json"
	case capFromMeasured:
		return "measured when this model was chosen, " + at()
	case capFromProvider:
		if e.CapabilityList != nil {
			return e.Name + "'s capability list"
		}
		return e.Name + "'s model list"
	case capFromCatalogue:
		host := catalogueFor(e)
		if u, err := url.Parse(host); err == nil && u.Host != "" {
			host = u.Host
		}
		return "the public catalogue at " + host + ", " + at()
	case capFromShipped:
		if caps.source == "" {
			return "the shipped list"
		}
		return "the shipped list (" + caps.source + ", " + caps.asOf + ")"
	}
	return "nobody has said"
}
