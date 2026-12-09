package app

import (
	"path/filepath"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/llm"
)

func TestTheCapFieldResendIsAdmittedOnlyAtTheVendorsAddressWithoutARow(t *testing.T) {
	no, yes := false, true
	reg := &providerRegistry{ModelCapabilities: map[string]modelCapability{
		"gpt-test-row-unset": {},
		"gpt-test-row-true":  {MaxCompletionTokens: &yes},
		"gpt-test-row-false": {MaxCompletionTokens: &no},
	}}
	const noRow = "gpt-newer-than-the-table"
	for _, name := range []string{"gpt-test-row-unset", "gpt-test-row-true", "gpt-test-row-false", noRow} {
		if _, shipped := embeddedRegistry().ModelCapabilities[name]; shipped {
			t.Fatalf("the shipped table carries %q: the test's names must be its own", name)
		}
	}
	a := &App{cfg: defaultConfig()}
	vendor := liveProvider(t, "OpenAI", "gpt-test-row-unset")
	vendor.APIType = "openai"
	relay := vendor
	relay.URL = "https://relay.example/v1"
	responses := vendor
	responses.APIType = "responses"
	for _, c := range []struct {
		name  string
		entry providerEntry
		model string
		want  llm.CapFieldAdmission
	}{
		{"the vendor, a model with no row", vendor, noRow, llm.CapFieldNoModelRow},
		{"the vendor, a row with no cap field", vendor, "gpt-test-row-unset", llm.CapFieldRowUnset},
		{"the vendor, a row that says true", vendor, "gpt-test-row-true", llm.CapFieldNoRetry},
		{"the vendor, a row that says false", vendor, "gpt-test-row-false", llm.CapFieldNoRetry},
		{"an operator's address under the vendor's name", relay, noRow, llm.CapFieldNoRetry},
		{"the Responses shape", responses, noRow, llm.CapFieldNoRetry},
	} {
		cc, err := a.clientConfigForEntry(newEffectiveCaps(reg), c.entry, LLMConfig{}, c.model, "k")
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if cc.CapFieldRetry != c.want {
			t.Errorf("%s: admission %d, want %d", c.name, cc.CapFieldRetry, c.want)
		}
	}
}

func TestARowThatSaysFalseReplacesAnAdmittedClientOnReload(t *testing.T) {
	dir := t.TempDir()
	const model = "gpt-test-row-unset"
	if _, shipped := embeddedRegistry().ModelCapabilities[model]; shipped {
		t.Fatalf("the shipped table carries %q: the test's row must be its own", model)
	}
	entry := liveProvider(t, "OpenAI", model)
	entry.APIType, entry.APIKey = "openai", "k"
	if entry.ContextLength == 0 {
		entry.ContextLength = 128000
	}
	if _, err := saveProvidersFile(filepath.Join(dir, "providers.json"), &providerRegistry{
		Providers: []providerEntry{entry}, ModelCapabilities: map[string]modelCapability{model: {}},
	}); err != nil {
		t.Fatal(err)
	}
	block := LLMConfig{Provider: "OpenAI", Model: model}
	a := resolverApp(dir, block)
	t.Cleanup(func() { stopAppBackground(t, a) })
	reg, err := a.loadProviders()
	if err != nil {
		t.Fatal(err)
	}
	cc, resolved, err := a.resolveLLMConfig(Config{LLM: block}, reg)
	if err != nil {
		t.Fatal(err)
	}
	if cc.CapFieldRetry != llm.CapFieldRowUnset {
		t.Fatalf("the running client is not admitted (%d): this shows nothing", cc.CapFieldRetry)
	}
	client := a.newLLMClient(cc, 0)
	a.adoptRuntime(resolved, client)
	a.llmSwap = newSwappableLLM(client)
	if !a.providerRuntimeMatches(reg) {
		t.Fatal("the running client no longer matches the unchanged file: every reload would rebuild it")
	}
	no := false
	if reg.ModelCapabilities == nil {
		reg.ModelCapabilities = map[string]modelCapability{}
	}
	reg.ModelCapabilities[model] = modelCapability{MaxCompletionTokens: &no}
	if _, err := saveProvidersFile(a.providersPath(), reg); err != nil {
		t.Fatal(err)
	}
	edited, err := a.loadProviders()
	if err != nil {
		t.Fatal(err)
	}
	if a.providerRuntimeMatches(edited) {
		t.Fatal("a row that says false left the admitted client running: it would still resend, or keep a field it learned")
	}
}
