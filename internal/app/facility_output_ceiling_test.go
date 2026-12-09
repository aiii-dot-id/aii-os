package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/llm"
	"github.com/aiii-dot-id/aii-os/internal/llm/wire"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func captureBodies(t *testing.T, reply, contentType string) (*httptest.Server, func() []map[string]any) {
	t.Helper()
	var mu sync.Mutex
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request body: %v", err)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Errorf("unmarshal request body: %v\n%s", err, string(raw))
		}
		mu.Lock()
		bodies = append(bodies, doc)
		mu.Unlock()
		w.Header().Set("Content-Type", contentType)
		_, _ = io.WriteString(w, reply)
	}))
	t.Cleanup(srv.Close)
	return srv, func() []map[string]any {
		mu.Lock()
		defer mu.Unlock()
		out := make([]map[string]any, len(bodies))
		copy(out, bodies)
		return out
	}
}

func jsonIntField(t *testing.T, doc map[string]any, path ...string) (int, bool) {
	t.Helper()
	cur := any(doc)
	for _, key := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			return 0, false
		}
		v, exists := m[key]
		if !exists {
			return 0, false
		}
		cur = v
	}
	f, ok := cur.(float64)
	if !ok {
		t.Fatalf("field %v has non-numeric value %T (%v)", path, cur, cur)
	}
	return int(f), true
}

func TestFacilityOutputCeilingClampsDialectsAndPreservesMainTurn(t *testing.T) {
	const anthropicOK = `{"content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":4}}`
	const openAIOK = `{"id":"r","model":"fixture","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":4,"total_tokens":14}}`
	const geminiOK = `{"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":4,"totalTokenCount":14}}`
	const responsesOK = "data: {\"type\":\"response.output_item.done\",\"item\":{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"ok\"}]}}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"r\",\"output\":[],\"usage\":{\"input_tokens\":10,\"output_tokens\":4,\"total_tokens\":14}}}\n\n"

	for _, tc := range []struct {
		name        string
		cfg         llm.ClientConfig
		reply       string
		contentType string
		fieldPath   []string
		absentField string
		wantFac     int
		wantOmitted bool
		wantMain    int
	}{
		{
			name:        "anthropic",
			cfg:         llm.ClientConfig{Provider: "anthropic", Model: "claude-opus-5", APIKey: "k", Headers: map[string]string{"anthropic-version": "2023-06-01"}, MaxOutputTokens: 32768, MaxInputTokens: 100000, NoStream: true},
			reply:       anthropicOK,
			contentType: "application/json",
			fieldPath:   []string{"max_tokens"},
			wantFac:     llm.DefaultMaxOutputTokens,
			wantMain:    32768,
		},
		{
			name:        "openai_max_tokens",
			cfg:         llm.ClientConfig{Provider: "openai", Model: "gpt-test", APIKey: "k", MaxOutputTokens: 32768, MaxInputTokens: 100000, NoStream: true},
			reply:       openAIOK,
			contentType: "application/json",
			fieldPath:   []string{"max_tokens"},
			absentField: "max_completion_tokens",
			wantFac:     llm.DefaultMaxOutputTokens,
			wantMain:    32768,
		},
		{
			name:        "openai_max_completion_tokens",
			cfg:         llm.ClientConfig{Provider: "openai", Model: "o-test", APIKey: "k", MaxOutputTokens: 32768, MaxInputTokens: 100000, MaxCompletionTokens: true, NoStream: true},
			reply:       openAIOK,
			contentType: "application/json",
			fieldPath:   []string{"max_completion_tokens"},
			absentField: "max_tokens",
			wantFac:     llm.DefaultMaxOutputTokens,
			wantMain:    32768,
		},
		{
			name:        "gemini",
			cfg:         llm.ClientConfig{Provider: "gemini", Model: "gemini-3", APIKey: "k", MaxOutputTokens: 32768, MaxInputTokens: 100000, NoStream: true},
			reply:       geminiOK,
			contentType: "application/json",
			fieldPath:   []string{"generationConfig", "maxOutputTokens"},
			wantFac:     llm.DefaultMaxOutputTokens,
			wantMain:    32768,
		},
		{
			name:        "responses_public_api",
			cfg:         llm.ClientConfig{Provider: "responses", Model: "gpt-5", APIKey: "k", MaxOutputTokens: 32768, MaxInputTokens: 100000},
			reply:       responsesOK,
			contentType: "text/event-stream",
			fieldPath:   []string{"max_output_tokens"},
			wantFac:     llm.DefaultMaxOutputTokens,
			wantMain:    32768,
		},
		{
			name:        "chatgpt_subscription_omits_max_output_tokens",
			cfg:         llm.ClientConfig{Provider: "chatgpt", Model: "gpt-5", APIKey: "k", MaxOutputTokens: 32768, MaxInputTokens: 100000},
			reply:       responsesOK,
			contentType: "text/event-stream",
			fieldPath:   []string{"max_output_tokens"},
			wantOmitted: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, captured := captureBodies(t, tc.reply, tc.contentType)
			cfg := tc.cfg
			cfg.Endpoint = srv.URL
			cfg.Retries = 1
			cfg.RetryBackoffMS = 1
			client := llm.New(&cfg)
			swap := newSwappableLLM(client)
			a := New(defaultConfig())
			fac := facilityLLM{swap, a}

			if _, _, err := fac.ChatSimple(wire.WithTapSource(context.Background(), "dream"), "sys", "hi"); err != nil {
				t.Fatalf("facility ChatSimple: %v", err)
			}

			tool := llm.ToolDefinition{Type: "function", Function: llm.ToolFunction{Name: "emit", Parameters: map[string]any{"type": "object"}}}
			if _, _, _, err := fac.ChatStructured(wire.WithTapSource(context.Background(), "consolidate"), "sys", "hi", tool); err != nil {
				t.Fatalf("facility ChatStructured: %v", err)
			}

			if _, err := fac.Chat(context.Background(), []llm.Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "hi"}}, llm.ChatOptions{Source: "selfmodel"}); err != nil {
				t.Fatalf("facility Chat: %v", err)
			}

			if _, err := swap.Current().Chat(context.Background(), []llm.Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "hi"}}, llm.ChatOptions{}); err != nil {
				t.Fatalf("main Chat: %v", err)
			}

			got := captured()
			if len(got) != 4 {
				t.Fatalf("captured %d requests, want 4", len(got))
			}
			for i, label := range []string{"ChatSimple", "ChatStructured", "Chat"} {
				if tc.absentField != "" {
					if _, exists := got[i][tc.absentField]; exists {
						t.Errorf("%s unexpectedly serialized %q", label, tc.absentField)
					}
				}
				val, ok := jsonIntField(t, got[i], tc.fieldPath...)
				if tc.wantOmitted {
					if ok {
						t.Errorf("%s sent %v=%d on ChatGPT subscription path; want omitted", label, tc.fieldPath, val)
					}
					continue
				}
				if !ok || val != tc.wantFac {
					t.Errorf("%s sent %v=%d (present=%v); want %d", label, tc.fieldPath, val, ok, tc.wantFac)
				}
			}
			mainVal, mainOK := jsonIntField(t, got[3], tc.fieldPath...)
			if tc.wantOmitted {
				if mainOK {
					t.Errorf("main Chat sent %v=%d on ChatGPT subscription path; want omitted", tc.fieldPath, mainVal)
				}
			} else if !mainOK || mainVal != tc.wantMain {
				t.Errorf("main Chat sent %v=%d (present=%v); want %d", tc.fieldPath, mainVal, mainOK, tc.wantMain)
			}
		})
	}
}

func TestFacilityOutputCeilingNeverWidensAndAppliesConfigLive(t *testing.T) {
	const openAIOK = `{"id":"r","model":"fixture","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":4,"total_tokens":14}}`

	t.Run("never_widens_smaller_model_cap", func(t *testing.T) {
		srv, captured := captureBodies(t, openAIOK, "application/json")
		c := llm.New(&llm.ClientConfig{Endpoint: srv.URL, Provider: "openai", Model: "small", APIKey: "k", MaxOutputTokens: 4096, MaxInputTokens: 100000, NoStream: true, Retries: 1, RetryBackoffMS: 1})
		a := New(defaultConfig())
		fac := facilityLLM{newSwappableLLM(c), a}
		if _, _, err := fac.ChatSimple(wire.WithTapSource(context.Background(), "dream"), "sys", "hi"); err != nil {
			t.Fatal(err)
		}
		got := captured()
		if v, ok := jsonIntField(t, got[0], "max_tokens"); !ok || v != 4096 {
			t.Fatalf("smaller client cap widened: got max_tokens=%d (ok=%v), want 4096", v, ok)
		}
	})

	t.Run("zero_client_cap_and_live_updates", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.json")
		cfg, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		a := New(cfg)
		srv, captured := captureBodies(t, openAIOK, "application/json")
		c := llm.New(&llm.ClientConfig{Endpoint: srv.URL, Provider: "openai", Model: "zero-cap", APIKey: "k", MaxOutputTokens: 0, MaxInputTokens: 100000, NoStream: true, Retries: 1, RetryBackoffMS: 1})
		fac := facilityLLM{newSwappableLLM(c), a}

		if _, _, err := fac.ChatSimple(wire.WithTapSource(context.Background(), "dream"), "sys", "1"); err != nil {
			t.Fatal(err)
		}
		if _, err := a.applyConfigChange(map[string]any{"cognition.facility_max_output_tokens": float64(2048)}); err != nil {
			t.Fatalf("set 2048: %v", err)
		}
		if _, _, err := fac.ChatSimple(wire.WithTapSource(context.Background(), "dream"), "sys", "2"); err != nil {
			t.Fatal(err)
		}

		if _, err := a.applyConfigChange(map[string]any{"cognition.facility_max_output_tokens": float64(-1)}); err == nil {
			t.Fatal("negative facility_max_output_tokens accepted; want refusal")
		}
		if _, err := a.applyConfigChange(map[string]any{"cognition.facility_max_output_tokens": float64(1_000_001)}); err == nil {
			t.Fatal("out-of-bounds facility_max_output_tokens accepted; want refusal")
		}
		if _, err := a.applyConfigChange(map[string]any{"cognition.facility_max_output_tokens": nil}); err != nil {
			t.Fatalf("clear with null: %v", err)
		}
		if _, _, err := fac.ChatSimple(wire.WithTapSource(context.Background(), "dream"), "sys", "3"); err != nil {
			t.Fatal(err)
		}

		got := captured()
		want := []int{8192, 2048, 8192}
		if len(got) != len(want) {
			t.Fatalf("captured %d calls, want %d", len(got), len(want))
		}
		for i, w := range want {
			if v, ok := jsonIntField(t, got[i], "max_tokens"); !ok || v != w {
				t.Errorf("call %d max_tokens=%d (ok=%v), want %d", i, v, ok, w)
			}
		}
	})
}

func TestFacilityOutputCeilingClampsAnthropicBudgetThinking(t *testing.T) {
	const anthropicOK = `{"content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":4}}`
	srv, captured := captureBodies(t, anthropicOK, "application/json")
	c := llm.New(&llm.ClientConfig{
		Endpoint: srv.URL, Provider: "anthropic", Model: "claude-budget", APIKey: "k",
		Headers:         map[string]string{"anthropic-version": "2023-06-01"},
		ThinkingMode:    "budget",
		ThinkingBudget:  10000,
		MaxOutputTokens: 32768, MaxInputTokens: 100000, NoStream: true, Retries: 1, RetryBackoffMS: 1,
	})
	path := filepath.Join(t.TempDir(), "config.json")
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	a := New(cfg)
	swap := newSwappableLLM(c)
	fac := facilityLLM{swap, a}

	if _, err := a.applyConfigChange(map[string]any{"cognition.facility_max_output_tokens": float64(4096)}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := fac.ChatSimple(wire.WithTapSource(context.Background(), "dream"), "sys", "hi"); err != nil {
		t.Fatal(err)
	}

	if _, err := a.applyConfigChange(map[string]any{"cognition.facility_max_output_tokens": float64(2048)}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := fac.ChatSimple(wire.WithTapSource(context.Background(), "dream"), "sys", "hi"); err != nil {
		t.Fatal(err)
	}

	if _, err := a.applyConfigChange(map[string]any{"cognition.facility_max_output_tokens": float64(2047)}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := fac.ChatSimple(wire.WithTapSource(context.Background(), "dream"), "sys", "hi"); err != nil {
		t.Fatal(err)
	}

	if _, err := swap.Current().Chat(context.Background(), []llm.Message{{Role: "user", Content: "hi"}}, llm.ChatOptions{}); err != nil {
		t.Fatal(err)
	}

	got := captured()
	if len(got) != 4 {
		t.Fatalf("captured %d calls, want 4", len(got))
	}
	if mt, _ := jsonIntField(t, got[0], "max_tokens"); mt != 4096 {
		t.Errorf("call 0 max_tokens=%d, want 4096", mt)
	}
	if tb, ok := jsonIntField(t, got[0], "thinking", "budget_tokens"); !ok || tb != 3072 {
		t.Errorf("call 0 thinking.budget_tokens=%d (ok=%v), want 3072", tb, ok)
	}
	if mt, _ := jsonIntField(t, got[1], "max_tokens"); mt != 2048 {
		t.Errorf("call 1 max_tokens=%d, want 2048", mt)
	}
	if tb, ok := jsonIntField(t, got[1], "thinking", "budget_tokens"); !ok || tb != 1024 {
		t.Errorf("call 1 thinking.budget_tokens=%d (ok=%v), want 1024", tb, ok)
	}
	if mt, _ := jsonIntField(t, got[2], "max_tokens"); mt != 2047 {
		t.Errorf("call 2 max_tokens=%d, want 2047", mt)
	}
	if _, hasThinking := got[2]["thinking"]; hasThinking {
		t.Errorf("call 2 unexpectedly sent thinking when max_tokens=2047: %v", got[2]["thinking"])
	}
	if mt, _ := jsonIntField(t, got[3], "max_tokens"); mt != 32768 {
		t.Errorf("main call max_tokens=%d, want 32768", mt)
	}
	if tb, ok := jsonIntField(t, got[3], "thinking", "budget_tokens"); !ok || tb != 10000 {
		t.Errorf("main call thinking.budget_tokens=%d (ok=%v), want 10000", tb, ok)
	}

	t.Run("provider_resolution_below_minimum", func(t *testing.T) {
		t.Setenv("AII_TEST_ANTH_KEY", "test-key")
		resSrv, resCaptured := captureBodies(t, anthropicOK, "application/json")
		reg := &providerRegistry{
			Providers: []providerEntry{
				{
					Name: "anth-low-model", APIType: "anthropic", URL: resSrv.URL,
					APIKeyEnv: "AII_TEST_ANTH_KEY", DefaultModel: "claude-low-cap",
					Headers:         map[string]string{"anthropic-version": "2023-06-01"},
					ContextLength:   65536,
					MaxOutputTokens: 16384,
					ThinkingMode:    "budget",
					ThinkingBudget:  10000,
				},
				{
					Name: "anth-small-budget", APIType: "anthropic", URL: resSrv.URL,
					APIKeyEnv: "AII_TEST_ANTH_KEY", DefaultModel: "claude-large-cap",
					Headers:         map[string]string{"anthropic-version": "2023-06-01"},
					ContextLength:   65536,
					MaxOutputTokens: 8192,
					ThinkingMode:    "budget",
					ThinkingBudget:  512,
				},
			},
			ModelCapabilities: map[string]modelCapability{
				"claude-low-cap":   {ContextLength: 65536, MaxOutputTokens: 1800, Thinking: "enabled"},
				"claude-large-cap": {ContextLength: 65536, MaxOutputTokens: 8192, Thinking: "enabled"},
			},
		}

		streamFalse := false
		lowCfg := *cfg
		lowCfg.LLM.Provider = "anth-low-model"
		lowCfg.LLM.Model = "claude-low-cap"
		lowCfg.LLM.Stream = &streamFalse
		lowCfg.LLM.Retries = 1
		lowCfg.LLM.RetryBackoffMS = 1
		ccLow, resolvedLow, err := a.resolveLLMConfig(lowCfg, reg)
		if err != nil {
			t.Fatalf("resolveLLMConfig(anth-low-model): %v", err)
		}
		if resolvedLow.MaxOutputTokens != 1800 || resolvedLow.ThinkingBudget != 776 {
			t.Fatalf("resolved anth-low-model = (max=%d, think=%d), want (1800, 776)",
				resolvedLow.MaxOutputTokens, resolvedLow.ThinkingBudget)
		}
		if _, err := llm.New(&ccLow).Chat(context.Background(), []llm.Message{{Role: "user", Content: "hi"}}, llm.ChatOptions{}); err != nil {
			t.Fatalf("chat(anth-low-model): %v", err)
		}

		smallCfg := lowCfg
		smallCfg.LLM.Provider = "anth-small-budget"
		smallCfg.LLM.Model = "claude-large-cap"
		ccSmall, resolvedSmall, err := a.resolveLLMConfig(smallCfg, reg)
		if err != nil {
			t.Fatalf("resolveLLMConfig(anth-small-budget): %v", err)
		}
		if resolvedSmall.MaxOutputTokens != 8192 || resolvedSmall.ThinkingBudget != 512 {
			t.Fatalf("resolved anth-small-budget = (max=%d, think=%d), want (8192, 512)",
				resolvedSmall.MaxOutputTokens, resolvedSmall.ThinkingBudget)
		}
		if _, err := llm.New(&ccSmall).Chat(context.Background(), []llm.Message{{Role: "user", Content: "hi"}}, llm.ChatOptions{}); err != nil {
			t.Fatalf("chat(anth-small-budget): %v", err)
		}

		bodies := resCaptured()
		if len(bodies) != 2 {
			t.Fatalf("captured %d calls, want 2", len(bodies))
		}
		if mt, _ := jsonIntField(t, bodies[0], "max_tokens"); mt != 1800 {
			t.Errorf("low-model call max_tokens=%d, want 1800", mt)
		}
		if _, hasThinking := bodies[0]["thinking"]; hasThinking {
			t.Errorf("low-model call unexpectedly sent thinking (resolved budget 776 < 1024): %v", bodies[0]["thinking"])
		}
		if mt, _ := jsonIntField(t, bodies[1], "max_tokens"); mt != 8192 {
			t.Errorf("small-budget call max_tokens=%d, want 8192", mt)
		}
		if _, hasThinking := bodies[1]["thinking"]; hasThinking {
			t.Errorf("small-budget call unexpectedly sent thinking (configured budget 512 < 1024): %v", bodies[1]["thinking"])
		}
	})
}

func TestFacilityOutputCeilingPreservesUsageAndRefusesTruncatedReply(t *testing.T) {
	st, err := store.NewForTest(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })

	const cutReply = `{"id":"r","model":"fixture","choices":[{"index":0,"message":{"role":"assistant","content":"{\"partial\":"},"finish_reason":"length"}],"usage":{"prompt_tokens":20,"completion_tokens":64,"total_tokens":84}}`
	srv, captured := captureBodies(t, cutReply, "application/json")

	path := filepath.Join(t.TempDir(), "config.json")
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Cognition.FacilityMaxOutputTokens = 64
	a := New(cfg)
	a.store = st
	a.adoptProvider(providerEntry{Name: "fixture-provider"})
	c := llm.New(&llm.ClientConfig{Endpoint: srv.URL, Provider: "openai", Model: "fixture", APIKey: "k", MaxOutputTokens: 32768, MaxInputTokens: 100000, NoStream: true, Retries: 1, RetryBackoffMS: 1})
	fac := facilityLLM{newSwappableLLM(c), a}

	_, _, errSimple := fac.ChatSimple(wire.WithTapSource(context.Background(), "dream"), "sys", "hi")
	var inc *wire.IncompleteResponseError
	if !errors.As(errSimple, &inc) || inc.Reason != "length" {
		t.Fatalf("ChatSimple truncated err = %v, want *wire.IncompleteResponseError{Reason:\"length\"}", errSimple)
	}

	tool := llm.ToolDefinition{Type: "function", Function: llm.ToolFunction{Name: "emit", Parameters: map[string]any{"type": "object"}}}
	_, _, _, errStruct := fac.ChatStructured(wire.WithTapSource(context.Background(), "consolidate"), "sys", "hi", tool)
	inc = nil
	if !errors.As(errStruct, &inc) || inc.Reason != "length" {
		t.Fatalf("ChatStructured truncated err = %v, want *wire.IncompleteResponseError{Reason:\"length\"}", errStruct)
	}

	got := captured()
	for i, doc := range got {
		if v, ok := jsonIntField(t, doc, "max_tokens"); !ok || v != 64 {
			t.Errorf("call %d max_tokens=%d (ok=%v), want 64", i, v, ok)
		}
	}
	if n := facilityRowCount(t, st); n != 2 {
		t.Fatalf("facility turn_metrics row count = %d, want 2", n)
	}
	var outTokens int
	if err := st.DB().QueryRow(`SELECT completion_tokens FROM turn_metrics WHERE source = 'facility:consolidate' ORDER BY rowid DESC LIMIT 1`).Scan(&outTokens); err != nil {
		t.Fatalf("query facility:consolidate turn_metrics: %v", err)
	}
	if outTokens != 64 {
		t.Fatalf("recorded completion_tokens = %d, want 64", outTokens)
	}
}

func TestFacilityOutputCeilingV022DisallowUnknownFieldsRollback(t *testing.T) {

	type v022Cognition struct {
		ConsolidateBatch           int    `json:"consolidate_batch,omitempty"`
		ConsolidateMaxOps          int    `json:"consolidate_max_ops,omitempty"`
		ConsolidateSpacingSeconds  int    `json:"consolidate_spacing_seconds,omitempty"`
		MorningBriefAt             string `json:"morning_brief_at,omitempty"`
		SelfModelEveryMinutes      int    `json:"self_model_every_minutes,omitempty"`
		IdentityReviewEveryMinutes int    `json:"identity_review_every_minutes,omitempty"`
		SelfModelEvidenceRows      int    `json:"self_model_evidence_rows,omitempty"`
		SelfModelSpokenRows        int    `json:"self_model_spoken_rows,omitempty"`
	}
	decodeV022Cognition := func(rawConfig []byte) error {
		var top map[string]json.RawMessage
		if err := json.Unmarshal(rawConfig, &top); err != nil {
			return err
		}
		cogRaw, ok := top["cognition"]
		if !ok {
			return nil
		}
		dec := json.NewDecoder(bytes.NewReader(cogRaw))
		dec.DisallowUnknownFields()
		var dst v022Cognition
		return dec.Decode(&dst)
	}

	path := filepath.Join(t.TempDir(), "config.json")
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	a := New(cfg)

	if _, err := a.applyConfigChange(map[string]any{"cognition.consolidate_batch": float64(25)}); err != nil {
		t.Fatal(err)
	}
	ordinary, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(ordinary), "facility_max_output_tokens") {
		t.Fatalf("ordinary 0.2.3 save unexpectedly serialized facility_max_output_tokens:\n%s", ordinary)
	}
	if err := decodeV022Cognition(ordinary); err != nil {
		t.Fatalf("v0.2.2 strict decoder rejected ordinary 0.2.3 save: %v\n%s", err, ordinary)
	}

	if _, err := a.applyConfigChange(map[string]any{"cognition.facility_max_output_tokens": float64(4096)}); err != nil {
		t.Fatal(err)
	}
	explicit, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(explicit), `"facility_max_output_tokens": 4096`) {
		t.Fatalf("explicit save did not persist facility_max_output_tokens:\n%s", explicit)
	}
	if err := decodeV022Cognition(explicit); err == nil || !strings.Contains(err.Error(), "facility_max_output_tokens") {
		t.Fatalf("v0.2.2 strict decoder err = %v, want unknown field facility_max_output_tokens", err)
	}

	if _, err := a.applyConfigChange(map[string]any{"cognition.facility_max_output_tokens": float64(0)}); err != nil {
		t.Fatal(err)
	}
	cleared, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := decodeV022Cognition(cleared); err != nil {
		t.Fatalf("v0.2.2 strict decoder rejected cleared 0.2.3 save: %v\n%s", err, cleared)
	}
}
