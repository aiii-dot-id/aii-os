package app

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/llm"
	"github.com/aiii-dot-id/aii-os/internal/oauth"
)

func TestSetupEffortMatchesTheMessagesRequest(t *testing.T) {
	if !oauth.Available() {
		t.Skip("desktop credential transport")
	}
	allowed := []string{"low", "medium", "high"}
	for _, tc := range []struct {
		name, saved, wire   string
		levels              []string
		profile, credential bool
	}{
		{"profile supplies effort", "", "medium", allowed, true, true},
		{"explicit choice wins", "high", "high", allowed, true, true},
		{"unsupported explicit choice stays unsent", "other", "", allowed, true, true},
		{"profile default unsupported", "", "", []string{"low"}, true, true},
		{"profile disabled", "", "", allowed, false, true},
		{"plain API key", "", "", allowed, true, false},
		{"unknown levels no default", "", "", nil, true, true},
		{"unknown levels pass explicit choice", "high", "high", nil, true, true},
		{"declared empty levels no default", "", "", []string{}, true, true},
		{"declared empty levels reject explicit choice", "high", "", []string{}, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			const model = "fixture-setup-effort"
			regFile := filepath.Join(dir, "providers.json")

			var reg providerRegistry
			if err := json.Unmarshal(embeddedProviders, &reg); err != nil {
				t.Fatal(err)
			}
			var e providerEntry
			for _, entry := range reg.Providers {
				if entry.Credential == "claude-code" {
					e = entry
					break
				}
			}
			if e.ClaudeCode == nil || e.ClaudeCode.OutputConfig == nil {
				t.Fatal("missing fixture starting profile")
			}
			e.ClaudeCode.OutputConfig.Effort = "medium"
			e.ClaudeCode.Stream = false
			e.ClaudeCode.Enabled = tc.profile
			e.Name = "Fixture Messages"
			e.DefaultModel, e.Models = model, []string{model}
			e.ReasoningEffort = tc.saved
			e.ContextLength, e.MaxOutputTokens = 64000, 4096
			e.CredentialOptions["file"] = filepath.Join(dir, "fixture-token.json")
			e.CredentialOptions["keychain_service"] = "unused-fixture-setup-effort"
			cred := fmt.Sprintf(`{"claudeAiOauth":{"accessToken":"fixture-access","refreshToken":"fixture-refresh","expiresAt":%d,"scopes":["user:inference","user:profile"]}}`, time.Now().Add(time.Hour).UnixMilli())
			if err := os.WriteFile(e.CredentialOptions["file"], []byte(cred), 0600); err != nil {
				t.Fatal(err)
			}
			if !tc.credential {
				e.Credential, e.OAuth, e.CredentialOptions, e.APIKey = "", "", nil, "fixture-access"
			}
			fixture, err := json.Marshal(providerRegistry{
				Providers:         []providerEntry{e},
				ModelCapabilities: map[string]modelCapability{model: {Effort: tc.levels}},
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(regFile, fixture, 0600); err != nil {
				t.Fatal(err)
			}
			a := resolverApp(dir, LLMConfig{Provider: e.Name, Model: model, Retries: -1, TimeoutSeconds: 3})
			t.Cleanup(func() { stopAppBackground(t, a) })
			cc, _, err := a.resolveLLM()
			if err != nil {
				t.Fatal(err)
			}
			if (cc.Credential != nil) != tc.credential || (cc.ClaudeCode != nil) != (tc.profile && tc.credential) {
				t.Fatal("fixture resolved a different credential or profile path")
			}
			setup := a.configState().LLM
			if setup.Error != "" {
				t.Fatal(setup.Error)
			}

			type output struct {
				Effort string `json:"effort"`
			}
			type request struct {
				Output *output `json:"output_config"`
			}
			received := make(chan request, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req request
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
					w.WriteHeader(400)
					return
				}
				if tc.credential && r.Header.Get("Authorization") != "Bearer fixture-access" {
					t.Error("a request did not carry its fixture credential")
				}
				received <- req
				_, _ = io.WriteString(w, `{"content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn"}`)
			}))
			defer srv.Close()
			cc.Endpoint, cc.NoStream = srv.URL, true
			if _, err := llm.New(&cc).Chat(t.Context(), []llm.Message{{Role: "user", Content: "fixture"}}, llm.ChatOptions{}); err != nil {
				t.Fatal(err)
			}
			var req request
			select {
			case req = <-received:
			default:
				t.Fatal("no Messages request observed")
			}
			if tc.wire == "" {
				if req.Output != nil {
					t.Fatalf("unexpected output_config: %+v", req.Output)
				}
			} else if req.Output == nil || req.Output.Effort != tc.wire {
				t.Fatalf("wire output_config = %+v, want %q", req.Output, tc.wire)
			}
			stored, err := loadProvidersFile(regFile)
			if err != nil {
				t.Fatal(err)
			}
			if setup.ReasoningEffort != tc.saved || stored.Providers[0].ReasoningEffort != tc.saved {
				t.Errorf("stored or displayed preference changed from %q", tc.saved)
			}
			wantPlan := llm.PlanEffort(llm.DialectAnthropic, tc.saved, tc.levels).Summary()
			if tc.saved == "" && req.Output != nil {
				if !strings.Contains(setup.EffortPlan, req.Output.Effort) || !strings.Contains(setup.EffortPlan, "output_config.effort") {
					t.Errorf("setup says %q while Messages sends %q in output_config.effort", setup.EffortPlan, req.Output.Effort)
				}
			} else if setup.EffortPlan != wantPlan {
				t.Errorf("setup says %q, want %q", setup.EffortPlan, wantPlan)
			}
			if len(tc.levels) == 0 {
				if setup.EffortChoice != nil {
					t.Errorf("unexpected chooser %+v", setup.EffortChoice)
				}
			} else if c := setup.EffortChoice; c == nil || c.InForce != tc.wire {
				t.Errorf("composer shows %+v, want %q in force", c, tc.wire)
			}
		})
	}
}
