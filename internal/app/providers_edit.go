package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/aiii-dot-id/aii-os/internal/llm"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"reflect"
	"slices"
)

func (a *App) setProvider(e providerEntry, keepAPIKey bool) error {
	return a.setProviderWith(e, keepAPIKey, false, false, false)
}

func (a *App) setProviderFromCard(e providerEntry, keepAPIKey, keepEmbeddingsModel bool) error {
	return a.setProviderWith(e, keepAPIKey, true, keepEmbeddingsModel, true)
}

func (a *App) setProviderWith(e providerEntry, keepAPIKey, fromCard, keepEmbeddingsModel, keepLocal bool) error {
	if e.Name == "" || e.URL == "" {
		return fmt.Errorf("a provider needs at least a name and a url")
	}
	if !validProviderURL(e.URL) {
		return fmt.Errorf("%q is not a valid provider URL (http(s)://host[/path])", e.URL)
	}
	if e.APIKeyEnv != "" && !validEnvName(e.APIKeyEnv) {
		return fmt.Errorf("api_key_env %q is not an environment variable name (example: ZAI_API_KEY); put the credential in API KEY, not API KEY ENV", e.APIKeyEnv)
	}
	if err := llm.ValidateStaticAPIKey(e.Name, e.APIKey); err != nil {
		return err
	}
	if err := normalizeProviderAPIType(&e); err != nil {
		return err
	}
	if err := validateModelWindow(e, e.DefaultModel); err != nil {
		return err
	}
	if e.Credential == "none" {
		e.Credential = ""
	}
	return a.changeProviders(e.Name, func(reg *providerRegistry) error {
		found := false
		for i := range reg.Providers {
			if reg.Providers[i].Name != e.Name {
				continue
			}
			if fromCard {
				if keepEmbeddingsModel {
					e.EmbeddingsModel = reg.Providers[i].EmbeddingsModel
				}
				if keepLocal {
					e.Local = reg.Providers[i].Local
				}
				e.CatalogueAuthor = reg.Providers[i].CatalogueAuthor
				e.ReplayReasoning = reg.Providers[i].ReplayReasoning

				if l := reg.lent[e.Name]; l == nil || !l.list {
					e.CapabilityList = reg.Providers[i].CapabilityList
				}
				if l := reg.lent[e.Name]; l == nil || !l.catalogue {
					e.CapabilityCatalogue = reg.Providers[i].CapabilityCatalogue
				}

				if l := reg.lent[e.Name]; l == nil || !l.keyEnv {
					e.VendorKeyEnv = reg.Providers[i].VendorKeyEnv
				}

				if e.Cache != nil && e.Cache.DiagnosticsBeta == "" && reg.Providers[i].Cache != nil {
					l := reg.lent[e.Name]
					if lent := l != nil && l.facts["cache"] != nil; !lent || *e.Cache != (llm.CachePolicy{}) {
						c := *e.Cache
						c.DiagnosticsBeta = reg.Providers[i].Cache.DiagnosticsBeta
						e.Cache = &c
					}
				}
			}

			keepsStoredKey := e.APIKey == "" && keepAPIKey && reg.Providers[i].APIKey != ""
			if fromCard {
				if err := cardKeyRefusal(a.cfg, &reg.Providers[i], e, keepsStoredKey); err != nil {
					return err
				}
			}
			if e.APIKey == "" && keepAPIKey {
				e.APIKey = reg.Providers[i].APIKey
			}

			if e.CredentialOptions == nil && e.Credential == reg.Providers[i].Credential {
				e.CredentialOptions = reg.Providers[i].CredentialOptions
				if e.OAuth == "" {
					e.OAuth = reg.Providers[i].OAuth
				}
				e.CredentialOptionFormats = reg.Providers[i].CredentialOptionFormats
				if e.ClaudeCode == nil {
					e.ClaudeCode = reg.Providers[i].ClaudeCode
				}
			}

			if e.EffortLevels == nil {
				e.EffortLevels = reg.Providers[i].EffortLevels
			}

			if e.Speech == nil {
				e.Speech = reg.Providers[i].Speech
			}

			if e.Chat == nil {
				e.Chat = reg.Providers[i].Chat
			}
			if fromCard {
				e.ThinkingDisplay = displayFromCard(e, &reg.Providers[i])
			}
			emptyCacheIsNone(&e)
			reg.Providers[i] = e
			found = true
			break
		}
		if !found {
			if fromCard {
				if err := cardKeyRefusal(a.cfg, nil, e, false); err != nil {
					return err
				}
				e.ThinkingDisplay = displayFromCard(e, nil)
			}
			emptyCacheIsNone(&e)
			reg.Providers = append(reg.Providers, e)
		}
		if e.Default {
			for i := range reg.Providers {
				if reg.Providers[i].Name != e.Name {
					reg.Providers[i].Default = false
				}
			}
		}
		if fromCard {

			if l := reg.lent[e.Name]; l != nil {
				l.keyEnv, l.list, l.catalogue = false, false, false

				if shipped := entryNamed(embeddedRegistry(), e.Name); len(l.facts) > 0 && (shipped == nil || !atShippedAddress(e, *shipped)) {
					if lent, ok := l.facts["api_key_env"]; ok {
						if i := slices.IndexFunc(reg.Providers, func(p providerEntry) bool { return p.Name == e.Name }); i >= 0 {
							if raw, _ := json.Marshal(reg.Providers[i].APIKeyEnv); bytes.Equal(raw, lent) {
								reg.Providers[i].APIKeyEnv = ""
							}
						}
					}
					l.facts = nil
				}
			}
			fillEmbeddedVendorKeyEnv(reg)
			fillEmbeddedCapabilitySources(reg)
			fillEmbeddedFacts(reg)
		}
		return nil
	})
}

func (a *App) deleteProvider(name string) error {
	return a.changeProviders(name, func(reg *providerRegistry) error {
		i := slices.IndexFunc(reg.Providers, func(e providerEntry) bool { return e.Name == name })
		if i < 0 {
			return fmt.Errorf("no provider named %q", name)
		}
		reg.Providers = slices.Delete(reg.Providers, i, i+1)
		for j := range reg.broken {
			if reg.broken[j].after > i {
				reg.broken[j].after--
			}
		}
		return nil
	})
}

func candidateRegistry(before *providerRegistry, mutate func(*providerRegistry) error) (*providerRegistry, error) {
	cp := *before
	cp.Providers = append([]providerEntry(nil), before.Providers...)
	cp.broken = slices.Clone(before.broken)
	cp.OAuth = cloneOAuth(before.OAuth)
	cp.ModelCapabilities = cloneCapabilities(before.ModelCapabilities)
	cp.DialectEffortFloor = cloneFloors(before.DialectEffortFloor)
	cp.lent = cloneLent(before.lent)
	candidate := &cp
	if err := mutate(candidate); err != nil {
		return nil, err
	}
	candidate.eff = newEffectiveCaps(candidate)
	if err := bindOAuth(candidate); err != nil {
		return nil, err
	}
	if err := validateEntries(candidate); err != nil {
		return nil, err
	}
	return candidate, nil
}

func (a *App) publishProviders(path string, reg *providerRegistry) (bool, error) {
	published, sum, err := publishProvidersFile(path, reg)
	if published {
		a.failoverPublishedProviders(sum)
	}
	return published, err
}

func (a *App) changeProviders(name string, mutate func(*providerRegistry) error) error {
	path := a.providersPath()
	a.cfgMu.Lock()
	before, err := a.loadProvidersAt(path)
	if err != nil {
		a.cfgMu.Unlock()
		return err
	}
	candidate, err := candidateRegistry(before, mutate)
	if err != nil {
		a.cfgMu.Unlock()
		return err
	}
	if reflect.DeepEqual(before, candidate) && a.providerRuntimeMatches(candidate) {
		a.cfgMu.Unlock()
		return nil
	}
	cfg := *a.cfg

	persist := func(reload bool) error {
		published, persistErr := a.publishProviders(path, candidate)
		failoverTicket := a.mintFailoverTicketIfLocked(published, false)
		a.cfgMu.Unlock()
		if published {

			a.applyFailoverTicket(cfg, failoverTicket)
			a.clearProviderStatus(name)
			if reload {

				a.runBackground(a.reloadConfig)
			}
		}
		if persistErr != nil {
			if published {
				return fmt.Errorf("providers were published but directory durability is unconfirmed: %w", persistErr)
			}
			return fmt.Errorf("persist providers: %w", persistErr)
		}
		return nil
	}
	if a.llmSwap == nil {
		return persist(false)
	}

	oldEntry, oldErr := selectProvider(cfg.LLM, before)
	nextEntry, newErr := selectProvider(cfg.LLM, candidate)
	if newErr != nil {
		if oldErr == nil {
			a.cfgMu.Unlock()
			return fmt.Errorf("provider change refused: %w; current substrate kept", newErr)
		}

		return persist(false)
	}
	runtimeChanged := oldErr != nil || oldEntry.Name != nextEntry.Name ||
		!sameProviderRuntime(*oldEntry, *nextEntry, cfg.LLM.Model != "") || !a.providerRuntimeMatches(before)

	model := cfg.LLM.Model
	if model == "" {
		model = nextEntry.DefaultModel
	}

	atTurnBoundary := runtimeChanged && oldErr == nil && oldEntry.Name == nextEntry.Name &&
		effortOnlyDeclaredChange(*oldEntry, *nextEntry, cfg.LLM.Model != "", candidate.effective(), model) &&
		(!candidate.effective().effortIsShipped(model) || vendorsOwnEntry(*nextEntry)) &&
		a.providerRuntimeMatchesBarEffort(before)
	persisted := !runtimeChanged || atTurnBoundary
	if a.providerChangeDecided != nil {
		a.providerChangeDecided(persisted)
	}
	if persisted {
		return persist(atTurnBoundary)
	}
	a.cfgMu.Unlock()

	a.askWindowIfUndeclaredIn(candidate, cfg.LLM)
	newCC, resolvedEntry, err := a.resolveLLMConfig(cfg, candidate)
	if err != nil {
		return fmt.Errorf("provider change refused: %w; current substrate kept", err)
	}
	candidateBudget, _ := promptBudgetFor(resolvedEntry, promptCeilingFor(cfg, resolvedEntry, newCC.Model))
	client := a.newLLMClient(newCC, candidateBudget)
	measured, err := a.probeSubstrate(client, newCC, resolvedEntry, candidate, cfg.LLM.ProbeTimeoutSeconds)
	if err != nil {
		return err
	}

	if a.bgCtx == nil {
		return fmt.Errorf("provider change refused: application lifecycle is unavailable")
	}
	if err := a.acquireTurn(a.bgCtx); err != nil {
		return err
	}
	published := false
	var failoverTicket failoverTicket
	commitErr := func() error {
		a.cfgMu.Lock()
		defer a.cfgMu.Unlock()
		current, err := loadExistingProvidersFile(path)
		if err != nil {
			return fmt.Errorf("recheck providers: %w", err)
		}
		if !reflect.DeepEqual(*a.cfg, cfg) || !reflect.DeepEqual(current, before) {
			return fmt.Errorf("configuration changed while the provider was checked; retry")
		}
		var persistErr error
		published, persistErr = a.publishProviders(path, candidate)
		if persistErr != nil && !published {
			return fmt.Errorf("persist providers: %w", persistErr)
		}
		if published {
			a.activateLLMRuntime(client, resolvedEntry, cfg)
			a.setSubstrateCapability(measured)
		}
		failoverTicket = a.mintFailoverTicketIfLocked(published, true)
		if persistErr != nil {
			return fmt.Errorf("providers were published and the live client was activated, but directory durability is unconfirmed: %w", persistErr)
		}
		return nil
	}()
	a.releaseTurn()
	if published {

		a.applyFailoverTicket(cfg, failoverTicket)
		a.retainProviderStatusFor(*nextEntry)
	}
	if commitErr != nil {
		return commitErr
	}

	logsink.Info("providers.decision", "provider %q edited — validated live client activated (model %s)", name, client.ModelName())
	return nil
}
