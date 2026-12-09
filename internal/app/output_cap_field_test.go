package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/llm"
)

func TestEachRequestCarriesTheCapFieldTheTableNames(t *testing.T) {
	var mu sync.Mutex
	var last map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		last = body
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"recorded","type":"invalid_request_error","param":null,"code":null}}`))
	}))
	t.Cleanup(srv.Close)

	no := false
	reg := &providerRegistry{ModelCapabilities: map[string]modelCapability{"gpt-said-false": {MaxCompletionTokens: &no}}}
	operatorSaysFalse := &providerRegistry{ModelCapabilities: map[string]modelCapability{"gpt-5.4": {MaxCompletionTokens: &no}}}
	a := &App{cfg: defaultConfig()}
	vendor := liveProvider(t, "OpenAI", "gpt-5.4")
	vendor.APIType = "openai"
	relay := vendor
	relay.URL = "https://relay.example/v1"
	responses := vendor
	responses.APIType = "responses"
	for _, c := range []struct {
		name  string
		entry providerEntry
		model string
		want  string
		caps  *providerRegistry
	}{
		{"measured: gpt-5.4", vendor, "gpt-5.4", "max_completion_tokens", nil},
		{"measured: gpt-5.4-mini", vendor, "gpt-5.4-mini", "max_completion_tokens", nil},
		{"measured: gpt-5.5", vendor, "gpt-5.5", "max_completion_tokens", nil},
		{"a row that says true", vendor, "gpt-5.6-sol", "max_completion_tokens", nil},
		{"a row with the field unset", vendor, "gpt-5.4-pro", "max_tokens", nil},
		{"a row that says false", vendor, "gpt-said-false", "max_tokens", nil},
		{"a model no row names", vendor, "gpt-newer-than-the-table", "max_tokens", nil},
		{"an operator's own address, no row", relay, "gpt-newer-than-the-table", "max_tokens", nil},
		{"an operator's own address, a measured model", relay, "gpt-5.4", "max_completion_tokens", nil},
		{"an operator's own row says false for a measured model", relay, "gpt-5.4", "max_tokens", operatorSaysFalse},
		{"the Responses shape", responses, "gpt-5.4", "max_output_tokens", nil},
	} {
		caps := reg
		if c.caps != nil {
			caps = c.caps
		}
		cc, err := a.clientConfigForEntry(newEffectiveCaps(caps), c.entry, LLMConfig{}, c.model, "k")
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		cc.Endpoint, cc.NoStream, cc.Retries = srv.URL, true, -1
		mu.Lock()
		last = nil
		mu.Unlock()
		_, _ = llm.New(&cc).Chat(context.Background(), []llm.Message{{Role: "user", Content: "go"}}, llm.ChatOptions{})
		mu.Lock()
		body := last
		mu.Unlock()
		if body == nil {
			t.Fatalf("%s: no request was recorded", c.name)
		}
		var sent []string
		for _, k := range []string{"max_tokens", "max_completion_tokens", "max_output_tokens"} {
			if _, ok := body[k]; ok {
				sent = append(sent, k)
			}
		}
		if len(sent) != 1 || sent[0] != c.want {
			t.Errorf("%s: the request carried %v, want %s alone", c.name, sent, c.want)
		}
	}
}
