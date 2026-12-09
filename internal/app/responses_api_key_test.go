package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/llm"
)

func TestAnOpenAIKeyMaySelectTheResponsesShape(t *testing.T) {
	dir := t.TempDir()
	entry := liveProvider(t, "OpenAI", "gpt-5.6-sol")
	entry.APIKey = "fixture-key"
	entry.APIType = "responses"
	entry.ContextLength, entry.Models = 0, nil
	writeTestProviders(t, dir, entry)
	a := resolverApp(dir, LLMConfig{Provider: "OpenAI"})
	t.Cleanup(func() { stopAppBackground(t, a) })

	cc, _, err := a.resolveLLM()
	if err != nil {
		t.Fatalf("an OpenAI entry on the Responses shape does not resolve: %v", err)
	}
	if cc.Provider != "responses" || llm.DialectFor(cc.Provider) != llm.DialectResponses {
		t.Fatalf("the entry resolved to provider %q (%s), want the Responses dialect on a key", cc.Provider, llm.DialectFor(cc.Provider))
	}
	if cc.Endpoint != "https://api.openai.com/v1" || cc.APIKey != "fixture-key" || cc.Credential != nil {
		t.Fatalf("the client goes to %q with key %q (credential %v), want the entry's own address and key", cc.Endpoint, cc.APIKey, cc.Credential)
	}
	if cc.ExplicitCache || cc.MaxCompletionTokens {
		t.Fatalf("the Responses shape was given the chat dialect's cache breakpoints (%t) or output field (%t)", cc.ExplicitCache, cc.MaxCompletionTokens)
	}
	reg, err := a.loadProviders()
	if err != nil {
		t.Fatal(err)
	}
	got := entryNamed(reg, "OpenAI")
	if got == nil || got.ContextLength == 0 || len(got.Models) == 0 {
		t.Fatalf("the entry moved to the Responses shape at the vendor's address lost what the vendor says of that address: %+v", got)
	}
}

func TestTheResponsesShapeIsSavedAsStatedAndAnUnknownShapeIsRefusedByName(t *testing.T) {
	dir := t.TempDir()
	writeTestProviders(t, dir, providerEntry{Name: "alpha", APIType: "openai", URL: "https://alpha.example/v1", APIKey: "ka", DefaultModel: "am", Default: true})
	a := resolverApp(dir, LLMConfig{Provider: "alpha"})
	t.Cleanup(func() { stopAppBackground(t, a) })

	if err := a.setProvider(providerEntry{Name: "alpha", APIType: "responses", URL: "https://alpha.example/v1", DefaultModel: "am", Default: true}, true); err != nil {
		t.Fatalf("the card could not save the Responses shape: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "providers.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"api_type": "responses"`) {
		t.Fatalf("the file does not state the shape the card saved:\n%s", data)
	}
	err = a.setProvider(providerEntry{Name: "alpha", APIType: "responsess", URL: "https://alpha.example/v1"}, true)
	if err == nil || !strings.Contains(err.Error(), `unknown api_type "responsess" (want openai, anthropic, gemini or responses)`) {
		t.Fatalf("an unknown api_type was not refused by name with the values there are: %v", err)
	}
}

func TestShippedOpenAIDefaultsToResponsesWire(t *testing.T) {
	shipped := shippedEntry(t, "OpenAI")
	if shipped.APIType != "responses" {
		t.Fatalf("shipped OpenAI api_type = %q, want %q", shipped.APIType, "responses")
	}

	t.Setenv("OPENAI_API_KEY", "sk-openai-default-responses-fixture")
	dir := t.TempDir()
	a := resolverApp(dir, LLMConfig{Provider: "OpenAI"})
	t.Cleanup(func() { stopAppBackground(t, a) })

	cc, _, err := a.resolveLLM()
	if err != nil {
		t.Fatalf("fresh OpenAI entry failed to resolve: %v", err)
	}
	if cc.Provider != "responses" || llm.DialectFor(cc.Provider) != llm.DialectResponses {
		t.Fatalf("fresh OpenAI resolved to provider %q (%s), want responses", cc.Provider, llm.DialectFor(cc.Provider))
	}
	if cc.ExplicitCache || cc.MaxCompletionTokens {
		t.Fatalf("fresh OpenAI Responses client carried chat flags: explicit_cache=%t max_completion_tokens=%t", cc.ExplicitCache, cc.MaxCompletionTokens)
	}
	reg, err := a.loadProviders()
	if err != nil {
		t.Fatal(err)
	}
	got := entryNamed(reg, "OpenAI")
	if got == nil || got.APIType != "responses" || got.ContextLength == 0 || len(got.Models) == 0 {
		t.Fatalf("fresh scaffolded OpenAI entry missing responses default or vendor facts: %+v", got)
	}

	existingDir := t.TempDir()
	writeTestProviders(t, existingDir, providerEntry{
		Name:         "OpenAI",
		APIType:      "openai",
		URL:          shipped.URL,
		DefaultModel: "gpt-5.6-sol",
		Default:      true,
	})
	b := resolverApp(existingDir, LLMConfig{Provider: "OpenAI"})
	t.Cleanup(func() { stopAppBackground(t, b) })
	ccExisting, _, err := b.resolveLLM()
	if err != nil {
		t.Fatalf("existing explicit openai entry failed to resolve: %v", err)
	}
	if ccExisting.Provider != "openai" || llm.DialectFor(ccExisting.Provider) != llm.DialectOpenAI {
		t.Fatalf("existing explicit openai entry resolved to %q (%s), want openai chat", ccExisting.Provider, llm.DialectFor(ccExisting.Provider))
	}
	regExisting, err := b.loadProviders()
	if err != nil {
		t.Fatal(err)
	}
	gotExisting := entryNamed(regExisting, "OpenAI")
	if gotExisting == nil || gotExisting.ContextLength == 0 || len(gotExisting.Models) == 0 || gotExisting.VendorKeyEnv != "OPENAI_API_KEY" {
		t.Fatalf("existing explicit openai entry at vendor address lost vendor facts: %+v", gotExisting)
	}
}
