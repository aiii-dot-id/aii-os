package app

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/llm"
)

const subscriptionEntry = "Claude (Max/Pro)"

func subscriptionFile(t *testing.T, dir string, cache *llm.CachePolicy) providerEntry {
	t.Helper()
	e := liveProvider(t, subscriptionEntry, m3Model(t, m3Dialect{entry: subscriptionEntry}))
	m3ClaudeCredential(t, &e)
	e.Cache = cache
	writeTestProviders(t, dir, e)
	return e
}

func shippedSubscriptionCache(t *testing.T) llm.CachePolicy {
	t.Helper()
	shipped := entryNamed(embeddedRegistry(), subscriptionEntry)
	if shipped == nil || shipped.Cache == nil || shipped.Cache.TTL == "" {
		t.Fatalf("the shipped %q entry states no cache retention; this test reads it", subscriptionEntry)
	}
	return *shipped.Cache
}

func subscriptionRequest(t *testing.T, dir string) (llm.ClientConfig, []byte) {
	t.Helper()
	var mu sync.Mutex
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		mu.Lock()
		body = b
		mu.Unlock()
		m3AnswerMessages(w, 1, "fixture", m3Reply{text: "OK"})
	}))
	t.Cleanup(srv.Close)
	a := resolverApp(dir, LLMConfig{Provider: subscriptionEntry, TimeoutSeconds: 10, Retries: -1})
	t.Cleanup(a.bgCancel)
	cc, _, err := a.resolveLLM()
	if err != nil {
		t.Fatal(err)
	}
	sent := cc
	sent.Endpoint = srv.URL
	if _, err := llm.New(&sent).Chat(t.Context(), []llm.Message{{Role: "system", Content: "You are the fixture."}, {Role: "user", Content: "check the cache"}}, llm.ChatOptions{}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()

	var req struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatalf("the server received no Messages request (%v):\n%s", err, body)
	}
	if !slices.ContainsFunc(req.Messages, func(m struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	}) bool {
		return m.Role == "user" && bytes.Contains(m.Content, []byte("check the cache"))
	}) {
		t.Fatalf("the request the server received holds no user message \"check the cache\":\n%s", body)
	}
	return cc, body
}

func TestAnEmptyCacheObjectIsNoneAndTheShippedPolicyIsLent(t *testing.T) {
	shipped := shippedSubscriptionCache(t)
	retention := []byte(`"ttl":"` + shipped.TTL + `"`)
	t.Run("the historical default save", func(t *testing.T) {
		dir := t.TempDir()
		subscriptionFile(t, dir, &llm.CachePolicy{})
		cc, body := subscriptionRequest(t, dir)
		if cc.Cache == nil || *cc.Cache != shipped {
			t.Fatalf("an entry stating \"cache\": {} resolved the policy %+v; want the shipped %+v", cc.Cache, shipped)
		}
		if !bytes.Contains(body, retention) {
			t.Fatalf("the request carries no %s:\n%s", retention, body)
		}
	})
	t.Run("no cache object is lent the shipped policy as before", func(t *testing.T) {
		dir := t.TempDir()
		subscriptionFile(t, dir, nil)
		cc, body := subscriptionRequest(t, dir)
		if cc.Cache == nil || *cc.Cache != shipped {
			t.Fatalf("an entry stating no cache object resolved %+v; want the shipped %+v", cc.Cache, shipped)
		}
		if !bytes.Contains(body, retention) {
			t.Fatalf("the request carries no %s:\n%s", retention, body)
		}
	})
	t.Run("an explicitly chosen retention is kept", func(t *testing.T) {
		dir := t.TempDir()
		own := llm.CachePolicy{Mode: shipped.Mode, TTL: "5m"}
		subscriptionFile(t, dir, &own)
		cc, _ := subscriptionRequest(t, dir)
		if cc.Cache == nil || *cc.Cache != own {
			t.Fatalf("an entry stating its own policy resolved %+v; want it kept as %+v", cc.Cache, own)
		}
	})
}

func storedCache(t *testing.T, dir string) json.RawMessage {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "providers.json"))
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Providers []map[string]json.RawMessage `json:"providers"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	for _, e := range file.Providers {
		var name string
		if err := json.Unmarshal(e["name"], &name); err == nil && name == subscriptionEntry {
			return e["cache"]
		}
	}
	t.Fatalf("providers.json holds no %q entry:\n%s", subscriptionEntry, data)
	return nil
}

func cardSave(t *testing.T, dir string, cache func(shown *llm.CachePolicy) *llm.CachePolicy) {
	t.Helper()
	a := resolverApp(dir, LLMConfig{Provider: "Fixture default", TimeoutSeconds: 3, Retries: -1})
	t.Cleanup(a.bgCancel)
	reg, err := a.loadProviders()
	if err != nil {
		t.Fatal(err)
	}
	e := entryNamed(reg, subscriptionEntry)
	if e == nil {
		t.Fatalf("no %q entry was loaded", subscriptionEntry)
	}
	if err := a.setProviderInfo(dashboard.ProviderEdit{ProviderInfo: dashboard.ProviderInfo{
		Name: e.Name, APIType: e.APIType, Endpoint: e.URL, Credential: e.Credential,
		DefaultModel: e.DefaultModel, ConfiguredModels: e.Models,
		ContextLength: e.ContextLength, MaxOutputTokens: e.MaxOutputTokens,
		ReasoningEffort: e.ReasoningEffort, ThinkingBudget: e.ThinkingBudget, ThinkingMode: e.ThinkingMode,
		Extra: e.Extra, Cache: cache(e.Cache), Chat: true,
	}}); err != nil {
		t.Fatal(err)
	}
}

func loadedCache(t *testing.T, dir string) *llm.CachePolicy {
	t.Helper()
	a := resolverApp(dir, LLMConfig{Provider: "Fixture default", TimeoutSeconds: 3, Retries: -1})
	t.Cleanup(a.bgCancel)
	reg, err := a.loadProviders()
	if err != nil {
		t.Fatal(err)
	}
	e := entryNamed(reg, subscriptionEntry)
	if e == nil {
		t.Fatalf("no %q entry was loaded", subscriptionEntry)
	}
	return e.Cache
}

func sparseSubscriptionFile(t *testing.T, dir string, cache *llm.CachePolicy) {
	t.Helper()
	e := entryChoices(liveProvider(t, subscriptionEntry, m3Model(t, m3Dialect{entry: subscriptionEntry})))
	e.Default = false
	e.Cache = cache
	writeTestProviders(t, dir, e,
		providerEntry{Name: "Fixture default", APIType: "openai", URL: "http://127.0.0.1:9/v1", APIKey: "fixture", DefaultModel: "fixture-model", Default: true})
}

func TestACardSaveStoresNoCacheObjectItDidNotChoose(t *testing.T) {
	shipped := shippedSubscriptionCache(t)
	t.Run("a save that changed nothing", func(t *testing.T) {
		dir := t.TempDir()
		sparseSubscriptionFile(t, dir, nil)
		cardSave(t, dir, func(shown *llm.CachePolicy) *llm.CachePolicy {
			if shown == nil || *shown != shipped {
				t.Fatalf("the card shows the policy %+v; want the lent %+v", shown, shipped)
			}
			return &llm.CachePolicy{Mode: shown.Mode, TTL: shown.TTL, TailTTL: shown.TailTTL, Key: shown.Key, Diagnostics: shown.Diagnostics}
		})
		if got := storedCache(t, dir); got != nil {
			t.Fatalf("a card save that changed nothing stored the cache object %s; the lent policy must stay lent", got)
		}
	})
	t.Run("a save sending an empty object", func(t *testing.T) {
		dir := t.TempDir()
		sparseSubscriptionFile(t, dir, nil)
		cardSave(t, dir, func(*llm.CachePolicy) *llm.CachePolicy { return &llm.CachePolicy{} })
		if got := storedCache(t, dir); got != nil {
			t.Fatalf("a save sending an empty cache object stored %s; it must store none", got)
		}
	})
	t.Run("a save that changed nothing keeps the operator's own beta name", func(t *testing.T) {
		dir := t.TempDir()
		own := llm.CachePolicy{DiagnosticsBeta: "operator-beta-name"}
		sparseSubscriptionFile(t, dir, &own)
		cardSave(t, dir, func(shown *llm.CachePolicy) *llm.CachePolicy {
			if shown == nil || *shown != own {
				t.Fatalf("the card shows the policy %+v; want the operator's own %+v", shown, own)
			}
			return &llm.CachePolicy{Mode: shown.Mode, TTL: shown.TTL, TailTTL: shown.TailTTL, Key: shown.Key, Diagnostics: shown.Diagnostics}
		})
		raw := storedCache(t, dir)
		var stored map[string]any
		if raw == nil || json.Unmarshal(raw, &stored) != nil || len(stored) != 1 || stored["diagnostics_beta"] != own.DiagnosticsBeta {
			t.Fatalf("a card save that changed nothing stored the cache member %s; want the operator's diagnostics_beta %q alone", raw, own.DiagnosticsBeta)
		}
		if got := loadedCache(t, dir); got == nil || *got != own {
			t.Fatalf("after the save the entry loads the policy %+v; want the operator's %+v, with no retention lent", got, own)
		}
	})
	t.Run("a retention the operator chose is stored as theirs", func(t *testing.T) {
		dir := t.TempDir()
		sparseSubscriptionFile(t, dir, nil)
		cardSave(t, dir, func(shown *llm.CachePolicy) *llm.CachePolicy {
			return &llm.CachePolicy{Mode: shown.Mode, TTL: "5m", TailTTL: shown.TailTTL}
		})
		var got llm.CachePolicy
		if raw := storedCache(t, dir); raw == nil || json.Unmarshal(raw, &got) != nil {
			t.Fatalf("a chosen retention stored the cache member %s; want an object", raw)
		}
		if want := (llm.CachePolicy{Mode: shipped.Mode, TTL: "5m", TailTTL: shipped.TailTTL, DiagnosticsBeta: shipped.DiagnosticsBeta}); got != want {
			t.Fatalf("a chosen retention stored %+v; want %+v, the beta name carried", got, want)
		}
	})
}

func TestAnEmptyCacheObjectStillClearsLegacyExtraOnOpenAI(t *testing.T) {
	f := pass5New(t)
	if got := f.wire(t)["prompt_cache_key"]; got != "old-key" {
		t.Fatalf("fixture: with no cache object the request carries prompt_cache_key %v; want the legacy old-key", got)
	}
	next := f.entry
	next.Cache = &llm.CachePolicy{}
	writeTestProviders(t, f.dir, next)
	f.a.reloadConfig()
	got := f.wire(t)
	for _, key := range []string{"prompt_cache_key", "prompt_cache_retention"} {
		if v, ok := got[key]; ok {
			t.Fatalf("an OpenAI entry stating \"cache\": {} sent the legacy %s %v; the empty object clears it", key, v)
		}
	}
}

func TestCachingStatedOffStaysOff(t *testing.T) {
	off := llm.CachePolicy{Mode: llm.CacheOff}
	t.Run("through the load", func(t *testing.T) {
		dir := t.TempDir()
		subscriptionFile(t, dir, &off)
		cc, body := subscriptionRequest(t, dir)
		if cc.Cache == nil || *cc.Cache != off {
			t.Fatalf("an entry stating caching off resolved %+v; want %+v", cc.Cache, off)
		}
		if bytes.Contains(body, []byte(`"cache_control"`)) {
			t.Fatalf("an entry stating caching off sent a cache marker:\n%s", body)
		}
	})
	t.Run("through a card save that changed nothing", func(t *testing.T) {
		dir := t.TempDir()
		sparseSubscriptionFile(t, dir, &off)
		cardSave(t, dir, func(shown *llm.CachePolicy) *llm.CachePolicy {
			if shown == nil || *shown != off {
				t.Fatalf("the card shows the policy %+v; want the operator's %+v", shown, off)
			}
			return &llm.CachePolicy{Mode: shown.Mode, TTL: shown.TTL, TailTTL: shown.TailTTL, Key: shown.Key, Diagnostics: shown.Diagnostics}
		})
		var stored llm.CachePolicy
		if raw := storedCache(t, dir); raw == nil || json.Unmarshal(raw, &stored) != nil || stored.Mode != llm.CacheOff {
			t.Fatalf("a card save of caching off stored the cache member %s; want mode off", raw)
		}
		if got := loadedCache(t, dir); got == nil || got.Mode != llm.CacheOff {
			t.Fatalf("after the save the entry loads the policy %+v; want caching off", got)
		}
	})
	t.Run("the request after a card save that changed nothing", func(t *testing.T) {
		dir := t.TempDir()
		subscriptionFile(t, dir, &off)
		cardSave(t, dir, func(shown *llm.CachePolicy) *llm.CachePolicy {
			if shown == nil || *shown != off {
				t.Fatalf("the card shows the policy %+v; want the operator's %+v", shown, off)
			}
			return &llm.CachePolicy{Mode: shown.Mode, TTL: shown.TTL, TailTTL: shown.TailTTL, Key: shown.Key, Diagnostics: shown.Diagnostics}
		})
		cc, body := subscriptionRequest(t, dir)
		if cc.Cache == nil || cc.Cache.Mode != llm.CacheOff {
			t.Fatalf("the saved and reopened entry resolved %+v; want caching off", cc.Cache)
		}
		if bytes.Contains(body, []byte(`"cache_control"`)) {
			t.Fatalf("the saved and reopened entry sent a cache marker:\n%s", body)
		}
	})
}
