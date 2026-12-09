package app

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRequestedReloadUsesTheCurrentModelsPublishedWindow(t *testing.T) {
	const model = "fixture-window-model"
	const initial = 32768
	const reserve = 1024
	for _, tc := range []struct {
		name                          string
		next, declared, ceiling, want int
		otherModel, otherEndpoint     bool
	}{
		{name: "larger window", next: 65536, want: 65536},
		{name: "smaller window", next: 16384, want: 16384},
		{name: "same window", next: initial, want: initial},
		{name: "local declaration", next: 16384, declared: 49152, want: 49152},
		{name: "model ceiling", next: 65536, ceiling: 49152, want: 49152},
		{name: "no newer figure", next: 0, want: initial},
		{name: "different model", next: 65536, otherModel: true, want: initial},
		{name: "different endpoint", next: 65536, otherEndpoint: true, want: initial},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var window atomic.Int64
			var otherModel atomic.Bool
			var lock sync.Mutex
			traffic := map[string]int{}
			counts := func() map[string]int {
				lock.Lock()
				defer lock.Unlock()
				return maps.Clone(traffic)
			}
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				route := r.Method + " " + r.URL.Path
				lock.Lock()
				traffic[route]++
				lock.Unlock()
				switch route {
				case "GET /props", "GET /api/v0/models", "GET /api/ps":
					http.NotFound(w, r)
					return
				case "GET /v1/models":
				default:
					t.Errorf("unexpected provider or model request: %s", route)
					http.Error(w, "unexpected request", http.StatusBadRequest)
					return
				}
				name := model
				if otherModel.Load() {
					name = "another-fixture-model"
				}
				fmt.Fprintf(w, "{\"data\":[{\"id\":%q,\"context_length\":%d}]}", name, window.Load())
			})
			srv := httptest.NewServer(handler)
			t.Cleanup(srv.Close)
			dir := t.TempDir()
			e := providerEntry{Name: "local-window-fixture", APIType: "openai", URL: srv.URL + "/v1", Local: true, Default: true, DefaultModel: model, MaxOutputTokens: reserve, ContextLength: tc.declared}
			reg := providerRegistry{Providers: []providerEntry{e}}
			if tc.ceiling > 0 {
				reg.ModelCapabilities = map[string]modelCapability{model: {ContextLength: tc.ceiling}}
			}
			data, err := json.Marshal(reg)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "providers.json"), data, 0600); err != nil {
				t.Fatal(err)
			}
			cfg := defaultConfig()
			cfg.SourcePath = filepath.Join(dir, "config.json")
			cfg.LLM.Provider, cfg.LLM.Model = e.Name, model
			if _, err := saveConfig(cfg); err != nil {
				t.Fatal(err)
			}
			a := newBareApp(t, cfg)
			a.bgCtx = t.Context()
			a.live.Store(true)
			catalog, err := a.loadProviders()
			if err != nil {
				t.Fatal(err)
			}
			e = *entryNamed(catalog, e.Name)
			window.Store(initial)
			a.probeProviders(&providerRegistry{Providers: []providerEntry{e}})
			cc, start, err := a.resolveLLMConfig(*cfg, catalog)
			if err != nil {
				t.Fatal(err)
			}
			wantStart := initial
			if tc.declared != 0 {
				wantStart = tc.declared
			}
			if start.ContextLength != wantStart {
				t.Fatalf("initial discovery got %d, want %d", start.ContextLength, wantStart)
			}
			client := a.newLLMClient(cc, 0)
			a.llmSwap = newSwappableLLM(client)
			a.activateLLMRuntime(client, start, *cfg)

			// Expire just the probe timestamp. The production discovery reader
			// must now fetch the changed catalog from the fixture endpoint.
			a.providers.runtime.mu.Lock()
			old := a.providers.runtime.provStatus[e.Name]
			old.checkedAt = time.Time{}
			a.providers.runtime.provStatus[e.Name] = old
			a.providers.runtime.mu.Unlock()
			window.Store(int64(tc.next))
			otherModel.Store(tc.otherModel)
			if tc.otherEndpoint {
				other := httptest.NewServer(handler)
				t.Cleanup(other.Close)
				e.URL = other.URL + "/v1"
			}
			a.probeProviders(&providerRegistry{Providers: []providerEntry{e}})
			_, fresh, err := a.resolveLLMConfig(*cfg, catalog)
			if err != nil {
				t.Fatal(err)
			}
			freshBudget, _ := promptBudgetFor(fresh, promptCeilingFor(*cfg, fresh, model))
			useFresh := tc.next > 0 && !tc.otherModel && !tc.otherEndpoint
			if useFresh && fresh.ContextLength != tc.want {
				t.Fatalf("fresh resolver window %d, want %d", fresh.ContextLength, tc.want)
			}
			before := counts()
			if before["GET /v1/models"] != 2 {
				t.Fatalf("expected an initial and a refreshed model list: %v", before)
			}
			a.reloadConfig()
			after := counts()
			if !maps.Equal(before, after) {
				t.Errorf("first reload sent traffic: before %v after %v", before, after)
			}
			got := a.currentProvider()
			gotBudget, _ := a.currentPromptBudget()
			wantBudget := tc.want - reserve - promptSafetyTokens
			t.Logf("fresh window/budget %d/%d, installed %d/%d, want %d/%d", fresh.ContextLength, freshBudget, got.ContextLength, gotBudget, tc.want, wantBudget)
			if got.ContextLength != tc.want || gotBudget != wantBudget || got.MaxOutputTokens != reserve {
				t.Errorf("installed window/budget/reserve %d/%d/%d, want %d/%d/%d", got.ContextLength, gotBudget, got.MaxOutputTokens, tc.want, wantBudget, reserve)
			}
			current := a.llmSwap.Current()
			if (current == client) != (tc.want == wantStart) {
				t.Error("client replacement disagrees with the effective window change")
			}
			a.reloadConfig()
			if a.llmSwap.Current() != current {
				t.Error("unchanged discovery replaced the client again")
			}
			if again := counts(); !maps.Equal(after, again) {
				t.Errorf("unchanged reload sent traffic: before %v after %v", after, again)
			}
			t.Logf("provider requests across the case: %v", counts())
		})
	}
}
