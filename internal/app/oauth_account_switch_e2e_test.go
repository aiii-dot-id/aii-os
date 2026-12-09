package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/oauth"
	"github.com/coder/websocket"
)

func fixedExpiryJWT(t *testing.T, accountID string) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"exp": int64(4070908800),
		"https://api.openai.com/auth": map[string]any{
			"chatgpt_account_id": accountID,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return "eyJhbGciOiJub25lIn0." + base64.RawURLEncoding.EncodeToString(b) + ".sig"
}

func dialAppDashboardWS(t *testing.T, addr string) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	httpClient := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	conn, _, err := websocket.Dial(ctx, "wss://"+addr+"/ws?interaction_version=1", &websocket.DialOptions{
		HTTPClient: httpClient,
		HTTPHeader: http.Header{"Origin": []string{"https://" + addr}},
	})
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	return conn
}

func startAppDashboardWS(t *testing.T, a *App) (*dashboard.Server, string, *websocket.Conn) {
	t.Helper()
	h := &dashboard.WSHandler{
		GetStats:       func() (*dashboard.StatsResponse, error) { return &dashboard.StatsResponse{Born: true}, nil },
		GetProviders:   a.providerDirectory,
		SignInProvider: a.SignInProvider,
		CompleteSignIn: a.CompleteSignIn,
		CancelSignIn:   a.CancelSignIn,
		OAuthCallback:  a.OAuthCallback,
		HandleGenesis:  a.handleGenesis,
		GetConfig:      func() *dashboard.ConfigState { return a.configState() },
	}
	srv := dashboard.New("127.0.0.1", 0, h)
	a.dashboard = srv
	addr, err := srv.Start(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		a.bgMu.Lock()
		a.stopping = true
		bgCancel := a.bgCancel
		a.bgMu.Unlock()
		if bgCancel != nil {
			bgCancel()
		}
		a.bgWG.Wait()
		_ = srv.Shutdown(context.Background())
	})
	return srv, addr, dialAppDashboardWS(t, addr)
}

func wsSendJSON(t *testing.T, conn *websocket.Conn, v any) {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := conn.Write(ctx, websocket.MessageText, raw); err != nil {
		t.Fatalf("ws write: %v", err)
	}
}

func wsReadUntil(t *testing.T, conn *websocket.Conn, match func(map[string]any) bool) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("ws read: %v", err)
		}
		var m map[string]any
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatalf("ws decode: %v", err)
		}
		if match(m) {
			return m
		}
	}
}

func TestOAuthAccountSwitchEndToEndOverDashboardWS(t *testing.T) {
	t.Run("owned_to_owned_claude_manual_over_ws", func(t *testing.T) {
		a := newProvidersApp(t)
		fixtureSignInContext(t, a)
		dir, _ := os.Getwd()
		a.cfg.Identity.LedgerPath = filepath.Join(dir, "data", "ledger.jsonl")
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)

		var reg providerRegistry
		if err := json.Unmarshal(embeddedProviders, &reg); err != nil {
			t.Fatal(err)
		}
		var entry providerEntry
		for _, c := range reg.Providers {
			if c.OAuth == "anthropic-claude" {
				entry = c
				break
			}
		}
		if entry.Name == "" {
			t.Fatal("missing shipped anthropic-claude provider")
		}
		contract := reg.OAuth[entry.OAuth]
		required := entry.CredentialOptions["required_scope"]

		tokA := "claude-access-acct-A"
		tokB := "claude-access-acct-B"
		tokenServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/token" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{
				"access_token":  tokB,
				"refresh_token": "claude-refresh-acct-B",
				"expires_in":    3600,
				"scope":         required,
			})
		}))
		defer tokenServer.Close()

		probe := bindDiscoveryToLoopback(t, &entry)
		contract.AuthorizeURL = "https://authority.example/authorize"
		contract.TokenURL = tokenServer.URL + "/token"
		reg.OAuth = map[string]oauth.Provider{entry.OAuth: contract}
		reg.Providers = []providerEntry{entry}
		if _, err := saveProvidersFile(a.providersPath(), &reg); err != nil {
			t.Fatal(err)
		}
		a.oauthTransport = tokenServer.Client().Transport
		a.oauthGuard = func(context.Context, string) error { return nil }

		owned, err := a.ownedCredentialPath(entry.Credential, contract.CredentialFile)
		if err != nil {
			t.Fatal(err)
		}
		if err := oauth.WriteTokenFile(owned, &oauth.Tokens{
			Access:  tokA,
			Refresh: "claude-refresh-acct-A",
			Expires: time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC),
		}); err != nil {
			t.Fatal(err)
		}

		loaded, err := a.loadProviders()
		if err != nil {
			t.Fatal(err)
		}
		p0 := loaded.Providers[0]
		srcA, err := a.credentialSource(p0.Credential, p0.CredentialOptions, p0.signIn)
		if err != nil {
			t.Fatal(err)
		}
		credA, err := srcA.Credential(context.Background())
		if err != nil || credA.Token != tokA {
			t.Fatalf("initial live credential = (%q, %v), want %q", credA.Token, err, tokA)
		}

		_, _, conn := startAppDashboardWS(t, a)
		wsSendJSON(t, conn, map[string]any{
			"type": "provider_signin", "request_id": "req-claude-1", "provider": entry.Name,
		})
		reply := wsReadUntil(t, conn, func(m map[string]any) bool {
			return m["type"] == "provider_signin" && m["request_id"] == "req-claude-1"
		})
		authURL, _ := reply["signin_url"].(string)
		if authURL == "" {
			t.Fatalf("missing signin_url in reply: %v", reply)
		}
		state := stateOf(t, authURL)

		wsSendJSON(t, conn, map[string]any{
			"type": "provider_signin_complete", "request_id": "req-claude-2", "provider": entry.Name,
			"input": "code-B#" + state,
		})
		wsReadUntil(t, conn, func(m map[string]any) bool {
			if m["type"] != "providers" {
				return false
			}
			list, _ := m["providers"].([]any)
			for _, item := range list {
				pm, _ := item.(map[string]any)
				si, _ := pm["signin"].(map[string]any)
				if pm["name"] == entry.Name && si != nil && si["status"] == "connected" {
					return true
				}
			}
			return false
		})

		rawAfter, err := os.ReadFile(owned)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(rawAfter, []byte(tokB)) || bytes.Contains(rawAfter, []byte(tokA)) {
			t.Fatalf("owned file did not switch cleanly to Account B: containsB=%v containsA=%v", bytes.Contains(rawAfter, []byte(tokB)), bytes.Contains(rawAfter, []byte(tokA)))
		}
		loaded2, err := a.loadProviders()
		if err != nil {
			t.Fatal(err)
		}
		p2 := loaded2.Providers[0]
		srcB, err := a.credentialSource(p2.Credential, p2.CredentialOptions, p2.signIn)
		if err != nil {
			t.Fatal(err)
		}
		credB, err := srcB.Credential(context.Background())
		if err != nil || credB.Token != tokB {
			t.Fatalf("post-switch live credential = (%q, %v), want %q", credB.Token, err, tokB)
		}
		if probe.hits("/v1/models") == 0 {
			t.Fatalf("expected loopback discovery GET /v1/models, observed %v", probe.observed())
		}
	})

	t.Run("borrowed_cli_to_owned_codex_callback_over_ws", func(t *testing.T) {
		f := newSignInFixture(t, "codex")
		jwtA := fixedExpiryJWT(t, "acct-A")
		jwtB := fixedExpiryJWT(t, "acct-B")
		home := os.Getenv("HOME")
		borrowedPath := filepath.Join(home, ".codex", "auth.json")
		borrowedBytes := []byte(`{"tokens":{"access_token":"` + jwtA + `","account_id":"acct-A"}}`)
		if err := os.MkdirAll(filepath.Dir(borrowedPath), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(borrowedPath, borrowedBytes, 0o600); err != nil {
			t.Fatal(err)
		}

		authority := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			json.NewEncoder(w).Encode(map[string]any{
				"access_token":  jwtB,
				"refresh_token": "rt-acct-B",
				"id_token":      "id-acct-B",
				"expires_in":    3600,
			})
		}))
		defer authority.Close()
		f.a.oauthTransport = authority.Client().Transport
		f.a.oauthGuard = func(context.Context, string) error { return nil }
		reg, err := f.a.loadProviders()
		if err != nil {
			t.Fatal(err)
		}
		reg.Providers[0].CredentialOptions["oauth_token_url"] = authority.URL
		if _, err := saveProvidersFile(f.a.providersPath(), reg); err != nil {
			t.Fatal(err)
		}

		loadedBefore, err := f.a.loadProviders()
		if err != nil {
			t.Fatal(err)
		}
		pb := loadedBefore.Providers[0]
		srcBefore, err := f.a.credentialSource(pb.Credential, pb.CredentialOptions, pb.signIn)
		if err != nil {
			t.Fatal(err)
		}
		credBefore, err := srcBefore.Credential(context.Background())
		if err != nil || credBefore.Token != jwtA || credBefore.Headers["ChatGPT-Account-ID"] != "acct-A" {
			t.Fatalf("borrowed initial credential = (%q, %v, %v), want acct-A", credBefore.Token, credBefore.Headers, err)
		}

		_, _, conn := startAppDashboardWS(t, f.a)
		wsSendJSON(t, conn, map[string]any{"type": "provider_signin", "request_id": "req-cb-1", "provider": f.name})
		reply := wsReadUntil(t, conn, func(m map[string]any) bool {
			return m["type"] == "provider_signin" && m["request_id"] == "req-cb-1"
		})
		authURL, _ := reply["signin_url"].(string)
		wsSendJSON(t, conn, map[string]any{
			"type": "provider_signin_complete", "request_id": "req-cb-2", "provider": f.name,
			"input": f.redirect + "?code=cb-B&state=" + stateOf(t, authURL),
		})
		wsReadUntil(t, conn, func(m map[string]any) bool {
			if m["type"] != "providers" {
				return false
			}
			list, _ := m["providers"].([]any)
			for _, item := range list {
				pm, _ := item.(map[string]any)
				si, _ := pm["signin"].(map[string]any)
				if pm["name"] == f.name && si != nil && si["status"] == "connected" {
					return true
				}
			}
			return false
		})

		ownedPath, err := f.a.ownedCredentialPath("codex")
		if err != nil {
			t.Fatal(err)
		}
		ownedAfter, err := os.ReadFile(ownedPath)
		if err != nil {
			t.Fatalf("owned file not created: %v", err)
		}
		if !bytes.Contains(ownedAfter, []byte(jwtB)) || bytes.Contains(ownedAfter, []byte(jwtA)) {
			t.Fatalf("owned file wrong content: containsB=%v containsA=%v", bytes.Contains(ownedAfter, []byte(jwtB)), bytes.Contains(ownedAfter, []byte(jwtA)))
		}
		borrowedAfter, err := os.ReadFile(borrowedPath)
		if err != nil || !bytes.Equal(borrowedAfter, borrowedBytes) {
			t.Fatalf("borrowed CLI file was modified: err=%v equal=%v", err, bytes.Equal(borrowedAfter, borrowedBytes))
		}
		loadedAfter, err := f.a.loadProviders()
		if err != nil {
			t.Fatal(err)
		}
		pa := loadedAfter.Providers[0]
		srcAfter, err := f.a.credentialSource(pa.Credential, pa.CredentialOptions, pa.signIn)
		if err != nil {
			t.Fatal(err)
		}
		credAfter, err := srcAfter.Credential(context.Background())
		if err != nil || credAfter.Token != jwtB || credAfter.Headers["ChatGPT-Account-ID"] != "acct-B" {
			t.Fatalf("post-switch credential = (%q, %v, %v), want acct-B", credAfter.Token, credAfter.Headers, err)
		}
		if f.probe.hits("/models") == 0 {
			t.Fatalf("expected loopback discovery GET /models, observed %v", f.probe.observed())
		}
	})

	t.Run("borrowed_cli_to_owned_codex_device_over_ws", func(t *testing.T) {
		a := newProvidersApp(t)
		fixtureSignInContext(t, a)
		dir, _ := os.Getwd()
		a.cfg.Identity.LedgerPath = filepath.Join(dir, "data", "ledger.jsonl")
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)

		jwtA := fixedExpiryJWT(t, "acct-A")
		jwtB := fixedExpiryJWT(t, "acct-B")
		borrowedPath := filepath.Join(home, ".codex", "auth.json")
		borrowedBytes := []byte(`{"tokens":{"access_token":"` + jwtA + `","account_id":"acct-A"}}`)
		if err := os.MkdirAll(filepath.Dir(borrowedPath), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(borrowedPath, borrowedBytes, 0o600); err != nil {
			t.Fatal(err)
		}

		verifier := "device-switch-verifier"
		sum := sha256.Sum256([]byte(verifier))
		var polls atomic.Int32
		authority := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/start":
				fmt.Fprint(w, `{"device_auth_id":"dev-auth-1","usercode":"DEV-B","interval":"1"}`)
			case "/poll":
				if polls.Add(1) == 1 {
					w.WriteHeader(http.StatusForbidden)
					return
				}
				json.NewEncoder(w).Encode(map[string]string{
					"authorization_code": "dev-code-B",
					"code_verifier":      verifier,
					"code_challenge":     base64.RawURLEncoding.EncodeToString(sum[:]),
				})
			case "/token":
				json.NewEncoder(w).Encode(map[string]any{
					"access_token":  jwtB,
					"refresh_token": "rt-dev-B",
					"id_token":      "id-dev-B",
					"expires_in":    3600,
				})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer authority.Close()

		const name = "ChatGPT (Plus/Pro)"
		reg := providerRegistry{
			OAuth: map[string]oauth.Provider{
				"openai-chatgpt": {
					SignIn:               "openai_device",
					ClientID:             "app_test",
					DeviceURL:            authority.URL + "/start",
					DevicePollURL:        authority.URL + "/poll",
					TokenURL:             authority.URL + "/token",
					VerificationURI:      "https://auth.example/device",
					DeviceRedirectURI:    "https://auth.example/device/callback",
					DeviceExpiresSeconds: 900,
				},
			},
			Providers: []providerEntry{{
				OAuth: "openai-chatgpt", Name: name, APIType: "openai",
				Credential: "codex",
				CredentialOptions: map[string]string{
					"oauth_account_claim":  `["https://api.openai.com/auth","chatgpt_account_id"]`,
					"account_header":       "ChatGPT-Account-ID",
					"query_client_version": "1.0.0",
				},
			}},
		}
		probe := bindDiscoveryToLoopback(t, &reg.Providers[0])
		if _, err := saveProvidersFile(a.providersPath(), &reg); err != nil {
			t.Fatal(err)
		}
		a.oauthTransport = authority.Client().Transport
		a.oauthGuard = func(context.Context, string) error { return nil }

		_, _, conn := startAppDashboardWS(t, a)
		wsSendJSON(t, conn, map[string]any{"type": "provider_signin", "request_id": "req-dev-1", "provider": name})
		wsReadUntil(t, conn, func(m map[string]any) bool {
			if m["type"] != "providers" {
				return false
			}
			list, _ := m["providers"].([]any)
			for _, item := range list {
				pm, _ := item.(map[string]any)
				si, _ := pm["signin"].(map[string]any)
				if pm["name"] == name && si != nil && si["status"] == "connected" {
					return true
				}
			}
			return false
		})

		ownedPath, err := a.ownedCredentialPath("codex")
		if err != nil {
			t.Fatal(err)
		}
		ownedAfter, err := os.ReadFile(ownedPath)
		if err != nil {
			t.Fatalf("owned file not written after device switch: %v", err)
		}
		if !bytes.Contains(ownedAfter, []byte(jwtB)) || bytes.Contains(ownedAfter, []byte(jwtA)) {
			t.Fatalf("owned file wrong content after device switch: containsB=%v containsA=%v", bytes.Contains(ownedAfter, []byte(jwtB)), bytes.Contains(ownedAfter, []byte(jwtA)))
		}
		borrowedAfter, err := os.ReadFile(borrowedPath)
		if err != nil || !bytes.Equal(borrowedAfter, borrowedBytes) {
			t.Fatalf("borrowed CLI file modified during device switch: err=%v equal=%v", err, bytes.Equal(borrowedAfter, borrowedBytes))
		}
		loadedAfter, err := a.loadProviders()
		if err != nil {
			t.Fatal(err)
		}
		pd := loadedAfter.Providers[0]
		srcAfter, err := a.credentialSource(pd.Credential, pd.CredentialOptions, pd.signIn)
		if err != nil {
			t.Fatal(err)
		}
		credAfter, err := srcAfter.Credential(context.Background())
		if err != nil || credAfter.Token != jwtB || credAfter.Headers["ChatGPT-Account-ID"] != "acct-B" {
			t.Fatalf("post-device-switch credential = (%q, %v, %v), want acct-B", credAfter.Token, credAfter.Headers, err)
		}
		if probe.hits("/models") == 0 {
			t.Fatalf("expected loopback discovery GET /models, observed %v", probe.observed())
		}
	})

	t.Run("failed_and_cancelled_over_ws_keep_account_a", func(t *testing.T) {
		for _, mode := range []string{"failed", "cancelled"} {
			t.Run(mode, func(t *testing.T) {
				f := newSignInFixture(t, "codex")
				jwtA := fixedExpiryJWT(t, "acct-A")
				jwtB := fixedExpiryJWT(t, "acct-B")
				ownedPath, err := f.a.ownedCredentialPath("codex")
				if err != nil {
					t.Fatal(err)
				}
				if err := oauth.WriteTokenFile(ownedPath, &oauth.Tokens{
					Access: jwtA, Refresh: "rt-A", Expires: time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC),
				}); err != nil {
					t.Fatal(err)
				}
				beforeBytes, err := os.ReadFile(ownedPath)
				if err != nil {
					t.Fatal(err)
				}

				entered, release := make(chan struct{}, 1), make(chan struct{})
				var releaseOnce sync.Once
				unlock := func() { releaseOnce.Do(func() { close(release) }) }
				authority := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					_ = r.ParseForm()
					isCodeExchange := r.FormValue("grant_type") == "authorization_code" || r.FormValue("code") == "neg"
					if !isCodeExchange {
						w.WriteHeader(http.StatusBadRequest)
						json.NewEncoder(w).Encode(map[string]any{"error": "invalid_grant"})
						return
					}
					entered <- struct{}{}
					if mode == "cancelled" {
						select {
						case <-release:
						case <-r.Context().Done():
							return
						}
						json.NewEncoder(w).Encode(map[string]any{"access_token": jwtB, "refresh_token": "rt-B", "expires_in": 3600})
						return
					}
					w.WriteHeader(http.StatusBadRequest)
					json.NewEncoder(w).Encode(map[string]any{"error": "invalid_grant"})
				}))
				defer authority.Close()
				defer unlock()
				f.a.oauthTransport = authority.Client().Transport
				f.a.oauthGuard = func(context.Context, string) error { return nil }
				reg, err := f.a.loadProviders()
				if err != nil {
					t.Fatal(err)
				}
				reg.Providers[0].CredentialOptions["oauth_token_url"] = authority.URL
				if _, err := saveProvidersFile(f.a.providersPath(), reg); err != nil {
					t.Fatal(err)
				}

				_, addr, conn := startAppDashboardWS(t, f.a)
				wsSendJSON(t, conn, map[string]any{"type": "provider_signin", "request_id": "req-neg-1", "provider": f.name})
				reply := wsReadUntil(t, conn, func(m map[string]any) bool {
					return m["type"] == "provider_signin" && m["request_id"] == "req-neg-1"
				})
				authURL, _ := reply["signin_url"].(string)
				state := stateOf(t, authURL)

				wsSendJSON(t, conn, map[string]any{
					"type": "provider_signin_complete", "request_id": "req-neg-2", "provider": f.name,
					"input": f.redirect + "?code=neg&state=" + state,
				})
				<-entered
				if mode == "cancelled" {

					conn2 := dialAppDashboardWS(t, addr)
					wsSendJSON(t, conn2, map[string]any{"type": "provider_signin_cancel", "request_id": "req-neg-3", "provider": f.name})
					wsReadUntil(t, conn2, func(m map[string]any) bool {
						if m["type"] != "providers" {
							return false
						}
						list, _ := m["providers"].([]any)
						for _, item := range list {
							pm, _ := item.(map[string]any)
							si, _ := pm["signin"].(map[string]any)
							if pm["name"] == f.name && si != nil && si["status"] == "cancelled" {
								return true
							}
						}
						return false
					})
					unlock()
					wsReadUntil(t, conn, func(m map[string]any) bool {
						return m["type"] == "error" && m["request_id"] == "req-neg-2"
					})
				} else {
					wsReadUntil(t, conn, func(m map[string]any) bool {
						return m["type"] == "error" && m["request_id"] == "req-neg-2"
					})
				}

				afterBytes, err := os.ReadFile(ownedPath)
				if err != nil || !bytes.Equal(afterBytes, beforeBytes) {
					t.Fatalf("%s modified owned Account A bytes: err=%v equal=%v", mode, err, bytes.Equal(afterBytes, beforeBytes))
				}
				loaded, err := f.a.loadProviders()
				if err != nil {
					t.Fatal(err)
				}
				pn := loaded.Providers[0]
				src, err := f.a.credentialSource(pn.Credential, pn.CredentialOptions, pn.signIn)
				if err != nil {
					t.Fatal(err)
				}
				cred, err := src.Credential(context.Background())
				if err != nil || cred.Token != jwtA || cred.Headers["ChatGPT-Account-ID"] != "acct-A" {
					t.Fatalf("%s changed live credential: (%q, %v, %v)", mode, cred.Token, cred.Headers, err)
				}
				if f.probe.hits("/models") == 0 {
					t.Fatalf("%s: expected loopback discovery GET /models, observed %v", mode, f.probe.observed())
				}
			})
		}
	})

	t.Run("birth_quota_vs_throttle_over_ws", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			body    string
			wantCls string
		}{
			{"quota_429", `{"error":{"type":"insufficient_quota","message":"quota exceeded"}}`, "provider_quota_limited"},
			{"throttle_429", `{"error":{"type":"rate_limit_error","message":"too many requests"}}`, "provider_rate_limited"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				a := newProvidersApp(t)
				dir, _ := os.Getwd()
				a.cfg.Identity.LedgerPath = filepath.Join(dir, "data", "ledger.jsonl")
				a.ring0Content = "Ring 0 test constitution"
				a.ring5Content = "Ring 5 test firewall"
				a.bootstrapText = "Founding prompt"

				modelSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					if strings.HasSuffix(r.URL.Path, "/models") {
						fmt.Fprint(w, `{"data":[{"id":"test-model","context_length":128000}]}`)
						return
					}
					w.WriteHeader(http.StatusTooManyRequests)
					fmt.Fprint(w, tc.body)
				}))
				defer modelSrv.Close()

				u, _ := url.Parse(modelSrv.URL)
				const provName = "Claude (Pro/Max)"
				reg := providerRegistry{
					Providers: []providerEntry{{
						Name: provName, APIType: "openai", URL: modelSrv.URL + "/v1",
						APIKey: "test-key", DefaultModel: "test-model", Models: []string{"test-model"},
						ContextLength: 128000, MaxOutputTokens: 4096,
					}},
				}
				if _, err := saveProvidersFile(a.providersPath(), &reg); err != nil {
					t.Fatal(err)
				}
				a.cfg.LLM = LLMConfig{Provider: provName, Model: "test-model", TimeoutSeconds: 5, Retries: -1}
				_ = u

				_, _, conn := startAppDashboardWS(t, a)
				wsSendJSON(t, conn, map[string]any{
					"type": "genesis",
					"genesis": map[string]any{
						"provider": provName,
						"endpoint": modelSrv.URL + "/v1",
						"model":    "test-model",
						"api_key":  "test-key",
					},
				})
				errFrame := wsReadUntil(t, conn, func(m map[string]any) bool { return m["type"] == "error" })
				if errFrame["turn_failure"] != tc.wantCls {
					t.Fatalf("birth turn_failure = %v, want %q (frame=%v)", errFrame["turn_failure"], tc.wantCls, errFrame)
				}
				if errFrame["turn_provider"] != provName {
					t.Fatalf("birth turn_provider = %v, want %q (frame=%v)", errFrame["turn_provider"], provName, errFrame)
				}
			})
		}
	})
}
