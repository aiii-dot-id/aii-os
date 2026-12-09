package app

import (
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/firewall"
)

type oauthRedirectTransport struct {
	mu          sync.Mutex
	redirectTo  string
	redirectSts int
	httpsCalls  atomic.Int32
	httpCalls   atomic.Int32
	httpBodies  []string
	v2Calls     atomic.Int32
	v2Bodies    []string
	v2Referers  []string
}

func (tr *oauthRedirectTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	var bodyBytes []byte
	if r.Body != nil {
		var err error
		bodyBytes, err = io.ReadAll(r.Body)
		_ = r.Body.Close()
		if err != nil {
			return nil, err
		}
	}
	if r.URL.Scheme == "http" {
		tr.httpCalls.Add(1)
		tr.mu.Lock()
		tr.httpBodies = append(tr.httpBodies, string(bodyBytes))
		tr.mu.Unlock()
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"access_token":"leaked-over-http","refresh_token":"rt-leaked","expires_in":3600,"device_code":"dc-leaked","user_code":"UC","verification_uri":"https://auth.example/verify","interval":1}`)),
			Request:    r,
		}, nil
	}
	tr.httpsCalls.Add(1)
	if strings.HasPrefix(r.URL.Path, "/v2/") {
		tr.v2Calls.Add(1)
		tr.mu.Lock()
		tr.v2Bodies = append(tr.v2Bodies, string(bodyBytes))
		tr.v2Referers = append(tr.v2Referers, r.Header.Get("Referer"))
		tr.mu.Unlock()
		payload := `{"access_token":"at-v2","refresh_token":"rt-v2","expires_in":3600}`
		if strings.Contains(r.URL.Path, "device") {
			payload = `{"device_code":"dc-v2","user_code":"UC-V2","verification_uri":"https://auth.example/verify","interval":1,"expires_in":60}`
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(payload)),
			Request:    r,
		}, nil
	}
	return &http.Response{
		StatusCode: tr.redirectSts,
		Header:     http.Header{"Location": []string{tr.redirectTo}},
		Body:       io.NopCloser(bytes.NewReader(nil)),
		Request:    r,
	}, nil
}

func (tr *oauthRedirectTransport) recordedHTTPBodies() []string {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	out := make([]string, len(tr.httpBodies))
	copy(out, tr.httpBodies)
	return out
}

func (tr *oauthRedirectTransport) recordedV2() (bodies, referers []string) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	bodies = append([]string(nil), tr.v2Bodies...)
	referers = append([]string(nil), tr.v2Referers...)
	return bodies, referers
}

type hermeticGuardRecorder struct {
	mu      sync.Mutex
	allowed map[string]bool
	seen    []string
}

func (g *hermeticGuardRecorder) check(_ context.Context, raw string) error {
	g.mu.Lock()
	g.seen = append(g.seen, raw)
	g.mu.Unlock()
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("hermetic guard parse: %w", err)
	}
	if g.allowed[strings.ToLower(u.Hostname())] {
		return nil
	}
	return fmt.Errorf("hermetic guard refused unexpected host %q", u.Hostname())
}

func (g *hermeticGuardRecorder) calls() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]string, len(g.seen))
	copy(out, g.seen)
	return out
}

func redirectSchemeTestApp(t *testing.T, tr http.RoundTripper, allowHosts ...string) (*App, *hermeticGuardRecorder) {
	t.Helper()
	dir := t.TempDir()
	cfg := defaultConfig()
	cfg.Identity = IdentityConfig{
		KeyPath:    filepath.Join(dir, "identity.sec"),
		LedgerPath: filepath.Join(dir, "ledger.jsonl"),
		DBPath:     filepath.Join(dir, "aii.db"),
	}
	cfg.SourcePath = filepath.Join(dir, "config.json")
	if _, err := saveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	allowed := map[string]bool{}
	for _, h := range allowHosts {
		allowed[strings.ToLower(h)] = true
	}
	rec := &hermeticGuardRecorder{allowed: allowed}
	a := New(cfg)
	a.oauthTransport = tr

	a.oauthGuard = rec.check
	a.signInTimeout = 20 * time.Second
	return a, rec
}

func TestConsentAuthorityRefusesMethodPreservingHTTPRedirectAtSameHostAndPort(t *testing.T) {
	cases := []struct {
		name        string
		baseURL     string
		redirectSts int
		redirectTo  string
		wantOK      bool
	}{
		{
			name:        "307 downgrade to http at same host and explicit port",
			baseURL:     "https://auth.example:8443",
			redirectSts: http.StatusTemporaryRedirect,
			redirectTo:  "http://auth.example:8443/downgraded",
			wantOK:      false,
		},
		{
			name:        "308 downgrade to http at same host and explicit port",
			baseURL:     "https://auth.example:8443",
			redirectSts: http.StatusPermanentRedirect,
			redirectTo:  "http://auth.example:8443/downgraded",
			wantOK:      false,
		},
		{
			name:        "307 downgrade to http at same host default port",
			baseURL:     "https://auth.example",
			redirectSts: http.StatusTemporaryRedirect,
			redirectTo:  "http://auth.example/downgraded",
			wantOK:      false,
		},
		{
			name:        "307 downgrade to http at same host explicit port 443",
			baseURL:     "https://auth.example",
			redirectSts: http.StatusTemporaryRedirect,
			redirectTo:  "http://auth.example:443/downgraded",
			wantOK:      false,
		},
		{
			name:        "307 downgrade to http at same host leading-zero port 0443",
			baseURL:     "https://auth.example",
			redirectSts: http.StatusTemporaryRedirect,
			redirectTo:  "http://auth.example:0443/downgraded",
			wantOK:      false,
		},
		{
			name:        "307 redirect to different port on same https host refused",
			baseURL:     "https://auth.example:8443",
			redirectSts: http.StatusTemporaryRedirect,
			redirectTo:  "https://auth.example:8444/v2/token",
			wantOK:      false,
		},
		{
			name:        "307 redirect to different https host refused",
			baseURL:     "https://auth.example:8443",
			redirectSts: http.StatusTemporaryRedirect,
			redirectTo:  "https://other.example:8443/v2/token",
			wantOK:      false,
		},
		{
			name:        "307 same-origin https redirect with explicit port allowed",
			baseURL:     "https://auth.example:8443",
			redirectSts: http.StatusTemporaryRedirect,
			redirectTo:  "https://auth.example:8443/v2/token",
			wantOK:      true,
		},
		{
			name:        "307 same-origin https default port to explicit 443 allowed",
			baseURL:     "https://auth.example",
			redirectSts: http.StatusTemporaryRedirect,
			redirectTo:  "https://auth.example:443/v2/token",
			wantOK:      true,
		},
		{
			name:        "307 same-origin https default port to leading-zero 0443 allowed with POST body",
			baseURL:     "https://auth.example",
			redirectSts: http.StatusTemporaryRedirect,
			redirectTo:  "https://auth.example:0443/v2/token",
			wantOK:      true,
		},
	}

	for _, tc := range cases {
		t.Run("code_exchange/"+tc.name, func(t *testing.T) {
			tr := &oauthRedirectTransport{
				redirectSts: tc.redirectSts,
				redirectTo:  tc.redirectTo,
			}
			a, guardRec := redirectSchemeTestApp(t, tr, "auth.example", "other.example")
			edit := dashboard.AuthProfileEdit{
				Name:         "gh",
				Provider:     "custom",
				ClientID:     "cid",
				ClientSecret: "super-secret-consent-key",
				Scopes:       []string{"repo"},
				Hosts:        []string{"auth.example:8443", "auth.example:443"},
				RedirectURI:  "https://dashboard.example/oauth/callback",
				AuthorizeURL: tc.baseURL + "/authorize",
				TokenURL:     tc.baseURL + "/token",
				DeviceURL:    tc.baseURL + "/device",
			}
			if err := a.SetAuthProfile(edit); err != nil {
				t.Fatalf("SetAuthProfile: %v", err)
			}
			authURL, err := a.SignInProfile("gh")
			if err != nil {
				t.Fatalf("SignInProfile: %v", err)
			}
			au, err := url.Parse(authURL)
			if err != nil {
				t.Fatalf("parse authorize URL: %v", err)
			}
			cb := au.Query().Get("redirect_uri") + "?code=consent-code-1&state=" + au.Query().Get("state")
			err = a.CompleteProfileSignIn("gh", cb)
			if tc.wantOK {
				if err != nil {
					t.Fatalf("expected same-origin https redirect to succeed, got %v", err)
				}
				if tr.httpsCalls.Load() != 2 || tr.v2Calls.Load() != 1 || tr.httpCalls.Load() != 0 {
					t.Fatalf("httpsCalls=%d v2Calls=%d httpCalls=%d, want 2, 1, 0", tr.httpsCalls.Load(), tr.v2Calls.Load(), tr.httpCalls.Load())
				}
				v2Bodies, v2Refs := tr.recordedV2()
				if len(v2Bodies) != 1 || !strings.Contains(v2Bodies[0], "code=consent-code-1") || !strings.Contains(v2Bodies[0], "client_secret=super-secret-consent-key") {
					t.Fatalf("same-origin 307 POST body not preserved at /v2/token: %q", v2Bodies)
				}
				if len(v2Refs) != 1 || v2Refs[0] != "" {
					t.Fatalf("same-origin redirect carried Referer %q, want empty", v2Refs)
				}
				if got := guardRec.calls(); len(got) != 1 || got[0] != tc.redirectTo {
					t.Fatalf("base guard calls = %q, want [%q]", got, tc.redirectTo)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected redirect to %s to be refused, but sign-in succeeded (httpCalls=%d bodies=%q)", tc.redirectTo, tr.httpCalls.Load(), tr.recordedHTTPBodies())
			}
			if !errors.Is(err, firewall.ErrEgressBlocked) {
				t.Fatalf("expected firewall.ErrEgressBlocked, got %v", err)
			}
			if tr.httpsCalls.Load() != 1 {
				t.Fatalf("initial https hop calls = %d, want 1", tr.httpsCalls.Load())
			}
			if tr.httpCalls.Load() != 0 || len(tr.recordedHTTPBodies()) != 0 {
				t.Fatalf("plain HTTP redirect received %d request(s) with bodies %q; want 0 requests and no body sent", tr.httpCalls.Load(), tr.recordedHTTPBodies())
			}
			if got := guardRec.calls(); len(got) != 0 {
				t.Fatalf("refused redirect should stop at authority pin before base guard, got base guard calls %q", got)
			}
		})
	}

	t.Run("device_start/307_downgrade_same_host_and_port", func(t *testing.T) {
		tr := &oauthRedirectTransport{
			redirectSts: http.StatusTemporaryRedirect,
			redirectTo:  "http://auth.example:8443/device-downgraded",
		}
		a, guardRec := redirectSchemeTestApp(t, tr, "auth.example")
		edit := dashboard.AuthProfileEdit{
			Name:         "devp",
			Provider:     "custom",
			ClientID:     "cid",
			ClientSecret: "device-secret-key",
			Scopes:       []string{"repo"},
			Hosts:        []string{"auth.example:8443"},
			RedirectURI:  "https://dashboard.example/oauth/callback",
			AuthorizeURL: "https://auth.example:8443/authorize",
			TokenURL:     "https://auth.example:8443/token",
			DeviceURL:    "https://auth.example:8443/device",
		}
		if err := a.SetAuthProfile(edit); err != nil {
			t.Fatalf("SetAuthProfile: %v", err)
		}
		_, err := a.DeviceSignInProfile("devp")
		if err == nil {
			t.Fatalf("expected device 307 downgrade to be refused, got nil (httpCalls=%d bodies=%q)", tr.httpCalls.Load(), tr.recordedHTTPBodies())
		}
		if !errors.Is(err, firewall.ErrEgressBlocked) {
			t.Fatalf("expected firewall.ErrEgressBlocked, got %v", err)
		}
		if tr.httpsCalls.Load() != 1 || tr.httpCalls.Load() != 0 || len(tr.recordedHTTPBodies()) != 0 {
			t.Fatalf("httpsCalls=%d httpCalls=%d bodies=%q; want 1, 0, empty", tr.httpsCalls.Load(), tr.httpCalls.Load(), tr.recordedHTTPBodies())
		}
		if got := guardRec.calls(); len(got) != 0 {
			t.Fatalf("refused device redirect called base guard %q; want 0", got)
		}
	})
}

func TestAuthorityClientRejectsMalformedEndpointAndPreservesDialGuard(t *testing.T) {
	a := &App{cfg: defaultConfig()}
	for _, bad := range []string{
		"http://auth.example/token",
		"https://:443/token",
		"https://auth.example:0/token",
		"https://auth.example:70000/token",
		"https://auth.example:/token",
		"https://user:pass@auth.example/token",
	} {
		if _, err := a.authorityClient(bad); err == nil {
			t.Errorf("authorityClient(%q) succeeded, want error", bad)
		}
	}

	var tcpAccepts atomic.Int32
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	ts.Config.ConnState = func(_ net.Conn, st http.ConnState) {
		if st == http.StateNew {
			tcpAccepts.Add(1)
		}
	}
	ts.StartTLS()
	defer ts.Close()

	prodApp := &App{cfg: defaultConfig()}
	prodClient, err := prodApp.authorityClient(ts.URL + "/token")
	if err != nil {
		t.Fatalf("authorityClient(prod): %v", err)
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, ts.URL+"/token", strings.NewReader("k=v"))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := prodClient.Do(req)
	if resp != nil {
		_ = resp.Body.Close()
	}
	if !errors.Is(err, firewall.ErrEgressBlocked) {
		t.Fatalf("production dial guard must refuse loopback with ErrEgressBlocked, got %v", err)
	}
	if tcpAccepts.Load() != 0 {
		t.Fatalf("production dial guard accepted %d TCP connections; want 0", tcpAccepts.Load())
	}

	tu, _ := url.Parse(ts.URL)
	var dialSeen atomic.Int32
	admitApp := &App{
		cfg: defaultConfig(),
		oauthGuard: func(_ context.Context, raw string) error {
			u, perr := url.Parse(raw)
			if perr == nil && strings.EqualFold(u.Host, tu.Host) {
				dialSeen.Add(1)
				return nil
			}
			return fmt.Errorf("hermetic guard refused %q", raw)
		},
	}
	admitClient, err := admitApp.authorityClient(ts.URL + "/token")
	if err != nil {
		t.Fatalf("authorityClient(admit): %v", err)
	}
	req2, err := http.NewRequestWithContext(context.Background(), http.MethodPost, ts.URL+"/token", strings.NewReader("k=v"))
	if err != nil {
		t.Fatal(err)
	}
	resp2, err := admitClient.Do(req2)
	if resp2 != nil {
		_ = resp2.Body.Close()
	}
	if errors.Is(err, firewall.ErrEgressBlocked) {
		t.Fatalf("admitted loopback https dial was wrongly refused as ErrEgressBlocked: %v", err)
	}
	var unknownAuth x509.UnknownAuthorityError
	if !errors.As(err, &unknownAuth) {
		t.Fatalf("admitted loopback https dial err = %T (%v), want x509.UnknownAuthorityError proving TCP+TLS reached server", err, err)
	}
	if dialSeen.Load() == 0 || tcpAccepts.Load() == 0 {
		t.Fatalf("admitted dial must pass URLDialGuard(base) and reach server TCP: dialSeen=%d tcpAccepts=%d", dialSeen.Load(), tcpAccepts.Load())
	}
}
