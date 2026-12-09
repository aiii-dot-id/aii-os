package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/llm"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/oauth"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/aiii-dot-id/aii-os/config"
)

var embeddedProviders = configdir.Providers

type providerEntry struct {
	Name    string `json:"name"`
	APIType string `json:"api_type"`

	EffortLevels []string `json:"effort_levels,omitempty"`

	CatalogueAuthor string `json:"catalogue_author,omitempty"`

	CapabilityList *string `json:"capability_list,omitempty"`

	CapabilityCatalogue *string `json:"capability_catalogue,omitempty"`

	VendorKeyEnv string `json:"vendor_key_env,omitempty"`
	URL          string `json:"url"`

	Formerly []formerRoute `json:"formerly,omitempty"`

	EmbeddingsModel string `json:"embeddings_model,omitempty"`

	Chat *bool `json:"chat,omitempty"`

	Speech    *speechBlock `json:"speech,omitempty"`
	APIKey    string       `json:"api_key,omitempty"`
	APIKeyEnv string       `json:"api_key_env,omitempty"`

	Credential string `json:"credential,omitempty"`
	OAuth      string `json:"oauth,omitempty"`

	differingFormatOptions  []string
	signIn                  oauth.Provider
	CredentialOptionFormats map[string]string `json:"credential_option_formats,omitempty"`

	signInsSeen uint64

	typedOnly bool

	CredentialOptions map[string]string `json:"credential_options,omitempty"`

	Headers map[string]string `json:"headers,omitempty"`

	CapabilityCatalogueHeaders map[string]string `json:"capability_catalogue_headers,omitempty"`

	ClaudeCode   *llm.ClaudeCodeProfile `json:"claude_code,omitempty"`
	DefaultModel string                 `json:"default_model,omitempty"`

	ContextLength   int    `json:"context_length,omitempty"`
	MaxOutputTokens int    `json:"max_output_tokens,omitempty"`
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
	ThinkingBudget  int    `json:"thinking_budget,omitempty"`

	ThinkingMode string `json:"thinking_mode,omitempty"`

	ThinkingDisplay string `json:"thinking_display,omitempty"`

	ReplayReasoning bool `json:"replay_reasoning,omitempty"`

	Temperature *float64 `json:"temperature,omitempty"`
	TopP        *float64 `json:"top_p,omitempty"`

	Extra        map[string]any   `json:"extra,omitempty"`
	Cache        *llm.CachePolicy `json:"cache,omitempty"`
	SubscribeURL string           `json:"subscribe_url,omitempty"`
	Default      bool             `json:"default,omitempty"`
	Models       []string         `json:"models,omitempty"`

	Local bool `json:"local,omitempty"`

	raw json.RawMessage
}

type formerRoute struct {
	APIType string `json:"api_type"`
	URL     string `json:"url"`
}

func (e providerEntry) MarshalJSON() ([]byte, error) {
	if e.raw != nil {
		return e.raw, nil
	}
	type fields providerEntry
	return json.Marshal(fields(e))
}

type providerRegistry struct {
	ModelCatalogueURL *string `json:"model_catalogue_url,omitempty"`

	OAuth map[string]oauth.Provider `json:"oauth,omitempty"`

	Providers []providerEntry `json:"providers"`

	CapabilityLookup capabilityLookup `json:"capability_lookup,omitzero"`

	ModelCapabilities map[string]modelCapability `json:"model_capabilities,omitempty"`

	DialectEffortFloor map[string][]string `json:"dialect_effort_floor,omitempty"`

	lent map[string]*lentFacts

	broken []brokenEntry

	stated []byte

	eff *effectiveCaps
}

func (a *App) providersPath() string {
	return providerFilePath(a.configSnapshot().SourcePath)
}

func providerFilePath(configPath string) string {
	return filepath.Join(filepath.Dir(configPath), ProvidersFileName)
}

func (a *App) loadProviders() (*providerRegistry, error) {
	return a.loadProvidersAt(a.providersPath())
}

func (a *App) loadProvidersAt(path string) (*providerRegistry, error) {
	if a.live.Load() || a.providers.ready.Load() {
		return loadExistingProvidersFile(path)
	}
	return loadProvidersFile(path)
}

func loadProvidersFile(path string) (*providerRegistry, error) {
	data, err := readProvidersBytes(path)
	if err != nil {
		return nil, err
	}
	return decodeProviders(path, data)
}

func loadExistingProvidersFile(path string) (*providerRegistry, error) {
	data, err := readExistingProvidersBytes(path)
	if err != nil {
		return nil, err
	}
	return decodeProviders(path, data)
}

func readExistingProvidersBytes(path string) ([]byte, error) {
	data, err := atomicfile.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return data, nil
}

func readProvidersBytes(path string) ([]byte, error) {
	data, err := atomicfile.ReadFile(path)
	if os.IsNotExist(err) {
		if _, werr := writeFileAtomic(path, scaffoldProviders()); werr != nil {
			return nil, fmt.Errorf("cannot scaffold %s: %w", path, werr)
		}
		logsink.Info("providers.start", "No providers file found. Created default %s — user-editable, like config.json.", path)
		data, err = atomicfile.ReadFile(path)
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return data, nil
}

func decodeProviders(path string, data []byte) (*providerRegistry, error) {

	var file struct {
		providerRegistry
		Providers []json.RawMessage `json:"providers"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&file); err != nil {
		return nil, fmt.Errorf("%s is invalid: %w", path, err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return nil, fmt.Errorf("%s is invalid: trailing JSON data", path)
	}
	if err := validateCapabilityLookup(file.CapabilityLookup); err != nil {
		return nil, fmt.Errorf("%s is invalid: %w", path, err)
	}
	if err := validateCapabilities(file.ModelCapabilities); err != nil {
		return nil, fmt.Errorf("%s is invalid: %w", path, err)
	}
	foldImages(file.ModelCapabilities)
	reg, err := admitEntries(file.providerRegistry, file.Providers)
	if err != nil {
		return nil, fmt.Errorf("%s is invalid: %w", path, err)
	}
	reg.stated, _ = json.Marshal(withBrokenEntries(reg.operatorView()))
	return reg, nil
}

func emptyCacheIsNone(e *providerEntry) {
	if e.Cache != nil && *e.Cache == (llm.CachePolicy{}) && entryDialect(*e) != llm.DialectOpenAI {
		e.Cache = nil
	}
}

func validateEntries(reg *providerRegistry) error {
	names := make(map[string]struct{}, len(reg.Providers))
	defaultName := ""
	for i := range reg.Providers {
		e := &reg.Providers[i]
		if e.Name == "" {
			return fmt.Errorf("provider name is empty")
		}
		if _, exists := names[e.Name]; exists {
			return fmt.Errorf("duplicate provider %q", e.Name)
		}
		names[e.Name] = struct{}{}
		if e.Default {
			if defaultName != "" {
				return fmt.Errorf("providers %q and %q are both default", defaultName, e.Name)
			}
			defaultName = e.Name
		}
		if err := normalizeProviderAPIType(e); err != nil {
			return err
		}
		if err := validateSpeech(e); err != nil {
			return err
		}
		if err := validateRole(e); err != nil {
			return err
		}
		if err := validateCapabilitySources(*e); err != nil {
			return err
		}
		if err := entryHeaderRefusal(*e, reg.lent[e.Name]); err != nil {
			return err
		}
	}
	return nil
}

var providerAPITypes = []string{"openai", "anthropic", "gemini", "responses"}

const unknownAPITypeRefusal = "provider %q has unknown api_type %q (want openai, anthropic, gemini or responses)"

func normalizeProviderAPIType(e *providerEntry) error {
	if e.APIType == "" {
		e.APIType = "openai"
	}
	if !slices.Contains(providerAPITypes, e.APIType) {
		return fmt.Errorf(unknownAPITypeRefusal, e.Name, e.APIType)
	}
	return nil
}

func saveProvidersFile(path string, reg *providerRegistry) (bool, error) {
	published, _, err := publishProvidersFile(path, reg)
	return published, err
}

func publishProvidersFile(path string, reg *providerRegistry) (bool, [32]byte, error) {
	next, err := json.Marshal(withBrokenEntries(reg.operatorView()))
	if err != nil {
		return false, [32]byte{}, err
	}
	data, err := fileWithChanges(path, reg.stated, next, providersStated)
	if err != nil {
		return false, [32]byte{}, err
	}
	published, err := writeFileAtomic(path, data)
	if !published {
		return false, [32]byte{}, err
	}
	reg.stated = next
	return true, sha256.Sum256(data), err
}

func providersStated(data []byte) ([]byte, error) {
	reg, err := decodeProviders(ProvidersFileName, data)
	if err != nil {
		return nil, err
	}
	return reg.stated, nil
}

var (
	embedOnce sync.Once
	embedReg  providerRegistry
)

var (
	inputKinds  = []string{"image", "pdf", "audio", "video"}
	outputKinds = []string{"text", "image", "audio", "video"}
)

func (a *App) wireProviderHooks(h *dashboard.WSHandler) {

	h.GetProviders = a.providerDirectory
	h.SetProvider = a.setProviderInfo
	h.SetEffort = a.setActiveEffort
	h.DeleteProvider = a.deleteProvider
	h.RepairProvider = a.repairBrokenProvider
	h.RemoveBrokenProvider = a.removeBrokenProvider
	h.LookForLocalServers = a.lookForLocalServers
	h.AddLocalServer = a.addLocalServer

	h.DiscoverModels = a.discoverModels
}

func (a *App) discoverModels(provider, baseURL, apiKey string) (models []string, needsKey bool, err error) {
	reg, err := a.loadProviders()
	if err != nil {
		return nil, false, err
	}

	models, err = a.discoverForProvider(a.lifetime(), reg, provider, baseURL, apiKey)
	return models, errors.Is(err, errAuthRequired), err
}
