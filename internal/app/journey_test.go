package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/llm"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

func TestOperatorPicksAProviderAndAModel(t *testing.T) {

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {

		if _, present := r.Header["Authorization"]; !present || strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer")) == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/chat/completions") {
			w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
			return
		}
		w.Write([]byte(`{"data":[{"id":"glm-5.3"},{"id":"glm-5.2"}]}`))
	}))
	defer srv.Close()

	dir := t.TempDir()
	writeTestProviders(t, dir,
		providerEntry{Name: "Acme", APIType: "openai", URL: srv.URL, APIKey: "k-acme",
			DefaultModel: "glm-5.2", Models: []string{"glm-5.2"}, Default: true},
		providerEntry{Name: "zAI", APIType: "openai", URL: srv.URL,
			DefaultModel: "glm-5.3", Models: []string{"glm-5.3", "glm-5.2"}},
	)
	a := New(&Config{
		LLM:        LLMConfig{Provider: "Acme", Model: "glm-5.2"},
		SourcePath: filepath.Join(dir, "config.json"),
	})

	_, err := a.applyConfigChange(map[string]any{
		"llm.provider": "zAI", "llm.model": "glm-5.3",
	})
	if err == nil {
		t.Fatal("switching to a provider with no credential must refuse, not silently half-apply")
	}
	if !strings.Contains(err.Error(), "zAI") {
		t.Errorf("the refusal must name the provider that failed: %v", err)
	}
	t.Logf("step 1 refused as it should: %v", err)

	if cc, _, rerr := a.resolveLLM(); rerr != nil || cc.Model != "glm-5.2" {
		t.Fatalf("a refused switch must leave the previous substrate intact, got %v %v", cc.Model, rerr)
	}

	if err := a.setProviderInfo(dashboard.ProviderEdit{ProviderInfo: dashboard.ProviderInfo{
		Name: "zAI", APIType: "openai", Endpoint: srv.URL,
		DefaultModel: "glm-5.3", ConfiguredModels: []string{"glm-5.3", "glm-5.2"},
	}, APIKey: "k-zai"}); err != nil {
		t.Fatalf("storing a key must succeed: %v", err)
	}

	var stored *dashboard.ProviderInfo
	for _, p := range a.providerDirectory().Providers {
		if p.Name == "zAI" {
			pp := p
			stored = &pp
		}
	}
	if stored == nil || !stored.HasKey {
		t.Fatal("after storing a key the directory must report has_key — otherwise the operator cannot tell it worked")
	}

	if _, err := a.applyConfigChange(map[string]any{
		"llm.provider": "zAI", "llm.model": "glm-5.3",
	}); err != nil {
		t.Fatalf("with a key stored the switch must be accepted: %v", err)
	}
	cc, entry, err := a.resolveLLM()
	if err != nil {
		t.Fatal(err)
	}
	if entry.Name != "zAI" || cc.Model != "glm-5.3" || cc.APIKey != "k-zai" {
		t.Fatalf("resolved to %q/%q key=%q — want zAI/glm-5.3 with its own key", entry.Name, cc.Model, cc.APIKey)
	}
	t.Log("step 3 accepted: zAI / glm-5.3 active with its own key")
}

func TestNamedEmptyAPIKeyEnvWarnsAndSendsUnauthenticatedRequest(t *testing.T) {
	const envVar = "AII_TEST_EMPTY_NAMED_PROVIDER_KEY"
	t.Setenv(envVar, "")

	var unauthReqs atomic.Int32
	var authHeaderSeen atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, present := r.Header["Authorization"]; present {
			authHeaderSeen.Add(1)
		} else {
			unauthReqs.Add(1)
		}
		if strings.HasSuffix(r.URL.Path, "/chat/completions") {
			w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
			return
		}
		w.Write([]byte(`{"data":[{"id":"m1"}]}`))
	}))
	defer srv.Close()

	dir := t.TempDir()
	entry := providerEntry{
		Name:         "NamedEnvProvider",
		APIType:      "openai",
		URL:          srv.URL + "/v1",
		APIKeyEnv:    envVar,
		DefaultModel: "m1",
		Models:       []string{"m1"},
		Default:      true,
	}
	writeTestProviders(t, dir, entry)
	a := New(&Config{
		LLM:        LLMConfig{Provider: entry.Name, Model: "m1"},
		SourcePath: filepath.Join(dir, "config.json"),
	})

	buf := logsink.CaptureForTest(t)
	models, _, err := a.discoverMetaForEntry(context.Background(), entry, "")
	if err != nil || len(models) != 1 || models[0] != "m1" {
		t.Fatalf("discoverMetaForEntry with empty %s: models=%v err=%v", envVar, models, err)
	}
	cc, _, err := a.resolveLLM()
	if err != nil {
		t.Fatalf("resolveLLM with empty %s: %v", envVar, err)
	}
	cc.NoStream = true
	cc.Retries = -1
	if _, err := llm.New(&cc).Chat(context.Background(), []llm.Message{{Role: "user", Content: "ping"}}, llm.ChatOptions{}); err != nil {
		t.Fatalf("Chat with empty %s: %v", envVar, err)
	}
	if authHeaderSeen.Load() != 0 {
		t.Fatalf("received %d requests carrying Authorization header, want 0", authHeaderSeen.Load())
	}
	if got := unauthReqs.Load(); got != 2 {
		t.Fatalf("received %d unauthenticated requests, want 2 (models + chat)", got)
	}
	logged := buf.String()
	if !strings.Contains(logged, entry.Name) || !strings.Contains(logged, envVar) {
		t.Fatalf("warning log did not name both provider %q and variable %q:\n%s", entry.Name, envVar, logged)
	}
}
