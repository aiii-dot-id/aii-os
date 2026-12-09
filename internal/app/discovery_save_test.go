package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestCatalogWindowChangesDoNotMakeUnrelatedProviderSavesProbe(t *testing.T) {
	const model = "fixture-window-model"
	var modelCalls atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/models" {
			fmt.Fprintf(w, "{\"data\":[{\"id\":%q,\"context_length\":65536}]}", model)
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		modelCalls.Add(1)
		http.Error(w, "fixture declines inference", http.StatusBadRequest)
	})
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	changed := httptest.NewServer(handler)
	t.Cleanup(changed.Close)
	dir := t.TempDir()
	active := providerEntry{Name: "one", Default: true, URL: srv.URL + "/v1", APIType: "openai", APIKey: "fixture", DefaultModel: model, MaxOutputTokens: 1024}
	inactive := active
	inactive.Name, inactive.Default = "two", false
	writeTestProviders(t, dir, active, inactive)
	cfg := defaultConfig()
	cfg.SourcePath = filepath.Join(dir, "config.json")
	cfg.LLM.Provider, cfg.LLM.Model = active.Name, model
	cfg.LLM.TimeoutSeconds, cfg.LLM.Retries = 3, -1
	if _, err := saveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	a := newBareApp(t, cfg)
	a.bgCtx = t.Context()
	seedDiscovered(a, active.Name, model, modelMeta{Context: 32768})
	cc, e, err := a.resolveLLM()
	if err != nil || e.ContextLength != 32768 {
		t.Fatalf("initial window %d, err %v", e.ContextLength, err)
	}
	client := a.newLLMClient(cc, 0)
	a.llmSwap = newSwappableLLM(client)
	a.activateLLMRuntime(client, e, *cfg)
	seedDiscovered(a, active.Name, model, modelMeta{Context: 65536})
	if err := a.changeProviders(inactive.Name, func(*providerRegistry) error { return nil }); err != nil {
		t.Errorf("unchanged provider save failed: %v", err)
	}
	if err := a.changeProviders(inactive.Name, func(r *providerRegistry) error {
		entryNamed(r, inactive.Name).DefaultModel = "new-inactive-model"
		return nil
	}); err != nil {
		t.Errorf("unrelated provider save failed: %v", err)
	}
	reg, err := a.loadProviders()
	if err != nil {
		t.Fatal(err)
	}
	if entryNamed(reg, inactive.Name).DefaultModel != "new-inactive-model" || modelCalls.Load() != 0 || a.llmSwap.Current() != client {
		t.Errorf("inactive model now %q, model requests %d, client retained %t", entryNamed(reg, inactive.Name).DefaultModel, modelCalls.Load(), a.llmSwap.Current() == client)
	}
	callsBefore := modelCalls.Load()
	err = a.changeProviders(active.Name, func(r *providerRegistry) error { entryNamed(r, active.Name).URL = changed.URL + "/v1"; return nil })
	if err == nil || modelCalls.Load() == callsBefore {
		t.Errorf("active address edit: err=%v, additional model requests=%d", err, modelCalls.Load()-callsBefore)
	}
	reg, err = a.loadProviders()
	if err != nil {
		t.Fatal(err)
	}
	if entryNamed(reg, active.Name).URL != active.URL || a.llmSwap.Current() != client {
		t.Fatal("an unverified active address or client was installed")
	}
}
