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
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/llm"
)

func TestGeminiEffortReportFollowsThinkingMode(t *testing.T) {
	const model = "gemini-3.8-flash"
	levels := []string{"low", "high"}
	for _, tc := range []struct {
		name, mode, saved, wire, explanation string
	}{
		{"off retains the selected level", "off", "high", "", "thinking is off"},
		{"on sends the same selection", "level", "high", "HIGH", "generationConfig.thinkingConfig.thinkingLevel"},
		{"off without a selection", "off", "", "", "thinking is off"},
		{"on without a selection", "level", "", "", "none set"},
		{"off with an unsupported selection", "off", "other", "", "accepts low or high"},
		{"on with an unsupported selection", "level", "other", "", "accepts low or high"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := make(chan map[string]json.RawMessage, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.URL.Path != "/models/"+model+":generateContent" {
					http.Error(w, "wrong Gemini request", http.StatusBadRequest)
					return
				}
				var body struct {
					Generation map[string]json.RawMessage `json:"generationConfig"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Generation == nil {
					http.Error(w, "missing generationConfig", http.StatusBadRequest)
					return
				}
				select {
				case requests <- body.Generation:
				default:
					t.Error("unexpected second Gemini request")
				}
				_, _ = io.WriteString(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`)
			}))
			t.Cleanup(srv.Close)
			dir := t.TempDir()
			file := filepath.Join(dir, "providers.json")
			e := providerEntry{Name: "Fixture Gemini", APIType: "gemini", URL: srv.URL, APIKey: "fixture", DefaultModel: model, ThinkingMode: tc.mode, ReasoningEffort: tc.saved, MaxOutputTokens: 4096, ContextLength: 64000}
			saved, err := json.Marshal(providerRegistry{Providers: []providerEntry{e}, ModelCapabilities: map[string]modelCapability{model: {Thinking: "level", Effort: levels}}})
			if err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(file, saved, 0600); err != nil {
				t.Fatal(err)
			}
			a := resolverApp(dir, LLMConfig{Provider: e.Name, Model: model, Retries: -1, TimeoutSeconds: 3})
			t.Cleanup(func() { stopAppBackground(t, a) })
			cfg, _, err := a.resolveLLM()
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Endpoint != srv.URL || cfg.Provider != "gemini" || cfg.ThinkingMode != tc.mode {
				t.Fatalf("fixture failed to resolve its endpoint, dialect or thinking mode")
			}
			cfg.NoStream = true
			_, err = llm.New(&cfg).Chat(t.Context(), []llm.Message{{Role: "user", Content: "fixture"}}, llm.ChatOptions{})
			if err != nil {
				t.Fatal(err)
			}
			var generation map[string]json.RawMessage
			select {
			case generation = <-requests:
			default:
				t.Fatal("no generateContent request received")
			}
			raw, present := generation["thinkingConfig"]
			if tc.mode == "off" && present {
				t.Fatalf("thinkingConfig present in off mode: %s", raw)
			}
			var thinking struct {
				Level string `json:"thinkingLevel"`
			}
			if present {
				if err = json.Unmarshal(raw, &thinking); err != nil {
					t.Fatal(err)
				}
			}
			if thinking.Level != tc.wire {
				t.Fatalf("wire level %q, want %q", thinking.Level, tc.wire)
			}
			setup := a.configState().LLM
			if setup.Error != "" {
				t.Fatal(setup.Error)
			}
			if !strings.Contains(setup.EffortPlan, tc.explanation) || (tc.saved != "" && tc.wire == "" && !strings.Contains(setup.EffortPlan, "NOT SENT")) {
				t.Errorf("setup reports %q, expected %q", setup.EffortPlan, tc.explanation)
			}
			if c := setup.EffortChoice; c == nil || c.InForce != strings.ToLower(tc.wire) || !slices.Equal(c.Levels, levels) {
				t.Errorf("composer choice %+v, expected selectable %v, active %q", c, levels, strings.ToLower(tc.wire))
			}
			after, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if setup.ReasoningEffort != tc.saved || !bytes.Equal(saved, after) {
				t.Error("saved preference or its editable value changed")
			}
		})
	}
}
