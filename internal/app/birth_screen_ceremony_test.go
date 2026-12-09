package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/genesis"
	"github.com/aiii-dot-id/aii-os/internal/secretscreen"
)

func TestBirthCeremonyScreensFoundingCredentialBeforeWriting(t *testing.T) {
	const foundingSecret = "plain-founding-credential-77"

	for _, tc := range []struct {
		name          string
		returnedModel string
		wantRefused   bool
	}{
		{name: "exact_founding_secret_in_model_refused", returnedModel: foundingSecret, wantRefused: true},
		{name: "embedded_founding_secret_in_model_refused", returnedModel: "model-" + foundingSecret + "-v2", wantRefused: true},
		{name: "ordinary_model_births_cleanly", returnedModel: "ordinary-birth-model", wantRefused: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/models":
					fmt.Fprint(w, `{"data":[{"id":"requested-model"}]}`)
				case "/v1/chat/completions":
					fmt.Fprintf(w, `{"model":%q,"choices":[{"message":{"role":"assistant","content":"Ready."},"finish_reason":"stop"}]}`, tc.returnedModel)
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(provider.Close)

			a := birthApp(t, providerEntry{
				Name:         "Local",
				APIType:      "openai",
				URL:          provider.URL + "/v1",
				APIKey:       foundingSecret,
				DefaultModel: "requested-model",
				Default:      true,
			})
			a.cfg.Genesis.AgentMemory = &AgentMemoryConfig{Off: true}
			a.cfg.Certificate.ServerURL = "none"
			absentDir := filepath.Join(t.TempDir(), "absent-identity")
			a.cfg.Identity.KeyPath = filepath.Join(absentDir, "identity.key")
			a.cfg.Identity.LedgerPath = filepath.Join(absentDir, "ledger.jsonl")
			a.cfg.Identity.DBPath = filepath.Join(absentDir, "aii.db")
			t.Cleanup(func() { stopApp(t, a) })
			if _, err := saveConfig(a.cfg); err != nil {
				t.Fatal(err)
			}

			_, err := a.handleGenesis(t.Context(), &dashboard.GenesisRequest{
				Provider: "Local",
				Endpoint: provider.URL + "/v1",
				Model:    "requested-model",
			})
			if tc.wantRefused {
				var refused *genesis.BirthRefused
				if !errors.As(err, &refused) || !errors.Is(err, secretscreen.ErrRefused) || refused.Field != "model_id" || refused.Kind != secretscreen.KindHeld {
					t.Fatalf("handleGenesis with founding secret in model_id = %v; want *genesis.BirthRefused{model_id, held secret}", err)
				}
				if _, serr := os.Stat(absentDir); !os.IsNotExist(serr) {
					t.Fatalf("refused ceremony created formerly absent output directory %s (%v)", absentDir, serr)
				}
				return
			}
			if err != nil {
				t.Fatalf("clean birth ceremony failed: %v", err)
			}
			raw := birthPayload(t, a)
			var got struct {
				Ring0Content string `json:"ring0_content"`
				ModelID      string `json:"model_id"`
			}
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatalf("unmarshal birth payload: %v", err)
			}
			if got.Ring0Content == "" {
				t.Fatal("clean birth payload has empty ring0_content")
			}
			if got.ModelID != tc.returnedModel {
				t.Fatalf("clean birth model_id = %q, want %q", got.ModelID, tc.returnedModel)
			}
		})
	}
}
