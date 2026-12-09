package broker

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
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
)

type brokerRefreshRedirectTransport struct {
	mu          sync.Mutex
	redirectTo  string
	redirectSts int
	httpsCalls  atomic.Int32
	httpCalls   atomic.Int32
	httpBodies  []string
	v2Calls     atomic.Int32
	v2Bodies    []string
	v2Referers  []string
	apiCalls    atomic.Int32
}

func (tr *brokerRefreshRedirectTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	var bodyBytes []byte
	if r.Body != nil {
		var err error
		bodyBytes, err = io.ReadAll(r.Body)
		_ = r.Body.Close()
		if err != nil {
			return nil, err
		}
	}
	if r.URL.Hostname() == "api.example" {
		tr.apiCalls.Add(1)
		if r.Header.Get("Authorization") != "Bearer at-refreshed-v2" {
			return &http.Response{
				StatusCode: http.StatusUnauthorized,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"error":"unauthorized"}`)),
				Request:    r,
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"ok":true}`)),
			Request:    r,
		}, nil
	}
	if r.URL.Scheme == "http" {
		tr.httpCalls.Add(1)
		tr.mu.Lock()
		tr.httpBodies = append(tr.httpBodies, string(bodyBytes))
		tr.mu.Unlock()
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"access_token":"at-refreshed-v2","expires_in":3600}`)),
			Request:    r,
		}, nil
	}
	tr.httpsCalls.Add(1)
	if r.URL.Path == "/v2/token" {
		tr.v2Calls.Add(1)
		tr.mu.Lock()
		tr.v2Bodies = append(tr.v2Bodies, string(bodyBytes))
		tr.v2Referers = append(tr.v2Referers, r.Header.Get("Referer"))
		tr.mu.Unlock()
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"access_token":"at-refreshed-v2","expires_in":3600}`)),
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

func (tr *brokerRefreshRedirectTransport) recordedHTTPBodies() []string {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	out := make([]string, len(tr.httpBodies))
	copy(out, tr.httpBodies)
	return out
}

func (tr *brokerRefreshRedirectTransport) recordedV2() (bodies, referers []string) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	bodies = append([]string(nil), tr.v2Bodies...)
	referers = append([]string(nil), tr.v2Referers...)
	return bodies, referers
}

func TestBrokerOAuthRefreshRefusesMethodPreservingHTTPRedirectAtSameHostAndPort(t *testing.T) {
	cases := []struct {
		name        string
		tokenURL    string
		redirectSts int
		redirectTo  string
		wantOK      bool
	}{
		{
			name:        "307 downgrade to http at same host and explicit port",
			tokenURL:    "https://auth.example:8443/token",
			redirectSts: http.StatusTemporaryRedirect,
			redirectTo:  "http://auth.example:8443/downgraded",
			wantOK:      false,
		},
		{
			name:        "308 downgrade to http at same host and explicit port",
			tokenURL:    "https://auth.example:8443/token",
			redirectSts: http.StatusPermanentRedirect,
			redirectTo:  "http://auth.example:8443/downgraded",
			wantOK:      false,
		},
		{
			name:        "307 downgrade to http at same host explicit port 443",
			tokenURL:    "https://auth.example/token",
			redirectSts: http.StatusTemporaryRedirect,
			redirectTo:  "http://auth.example:443/downgraded",
			wantOK:      false,
		},
		{
			name:        "307 downgrade to http at same host leading-zero port 0443",
			tokenURL:    "https://auth.example/token",
			redirectSts: http.StatusTemporaryRedirect,
			redirectTo:  "http://auth.example:0443/downgraded",
			wantOK:      false,
		},
		{
			name:        "307 downgrade to http at same host default port",
			tokenURL:    "https://auth.example/token",
			redirectSts: http.StatusTemporaryRedirect,
			redirectTo:  "http://auth.example/downgraded",
			wantOK:      false,
		},
		{
			name:        "307 redirect to different port on same https host refused",
			tokenURL:    "https://auth.example:8443/token",
			redirectSts: http.StatusTemporaryRedirect,
			redirectTo:  "https://auth.example:8444/v2/token",
			wantOK:      false,
		},
		{
			name:        "307 redirect to different https host refused",
			tokenURL:    "https://auth.example:8443/token",
			redirectSts: http.StatusTemporaryRedirect,
			redirectTo:  "https://other.example:8443/v2/token",
			wantOK:      false,
		},
		{
			name:        "307 same-origin https redirect with explicit port allowed",
			tokenURL:    "https://auth.example:8443/token",
			redirectSts: http.StatusTemporaryRedirect,
			redirectTo:  "https://auth.example:8443/v2/token",
			wantOK:      true,
		},
		{
			name:        "307 same-origin https default port to explicit 443 allowed",
			tokenURL:    "https://auth.example/token",
			redirectSts: http.StatusTemporaryRedirect,
			redirectTo:  "https://auth.example:443/v2/token",
			wantOK:      true,
		},
		{
			name:        "307 same-origin https default port to leading-zero 0443 allowed with POST body",
			tokenURL:    "https://auth.example/token",
			redirectSts: http.StatusTemporaryRedirect,
			redirectTo:  "https://auth.example:0443/v2/token",
			wantOK:      true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tr := &brokerRefreshRedirectTransport{
				redirectSts: tc.redirectSts,
				redirectTo:  tc.redirectTo,
			}
			dir := t.TempDir()
			profilesDir := filepath.Join(dir, "profiles")
			tokenFile := filepath.Join(profilesDir, "acct.json")
			secretFile := filepath.Join(dir, "acct.secret")
			if err := os.WriteFile(secretFile, []byte("refresh-client-secret\n"), 0o600); err != nil {
				t.Fatal(err)
			}

			writeTokens(t, tokenFile, "at-expired", "rt-super-secret", time.Now().Add(-time.Minute))

			var guardMu sync.Mutex
			var authGuardCalls []string
			guard := func(_ context.Context, raw string) error {
				u, err := url.Parse(raw)
				if err != nil {
					return fmt.Errorf("hermetic guard parse: %w", err)
				}
				host := strings.ToLower(u.Hostname())
				if host != "api.example" {
					guardMu.Lock()
					authGuardCalls = append(authGuardCalls, raw)
					guardMu.Unlock()
				}
				switch host {
				case "auth.example", "api.example", "other.example":
					return nil
				default:
					return fmt.Errorf("hermetic guard refused unexpected host %q", host)
				}
			}

			h := newHost(t, newStore(t), Config{
				Grants: map[string]Grant{
					"p": {Hosts: []string{"api.example:443"}, CredentialHandles: []string{"acct"}},
				},
				AuthProfiles: map[string]AuthProfile{
					"acct": {
						Scheme:           SchemeOAuth2,
						Provider:         "custom",
						ClientID:         "cid",
						ClientSecretFile: secretFile,
						TokenURL:         tc.tokenURL,
						Hosts:            []string{"api.example:443"},
						TokenFile:        tokenFile,
					},
				},
				ProfilesDir: profilesDir,
				Guard:       guard,
				Transport:   tr,
			})
			b := h.Bind("p", packagefmt.TierT2, []string{"net.outbound:api.example:443"})
			m := dispatch(t, b, netParams("https://api.example/v1/items", `{"auth_profile":"acct"}`))
			guardMu.Lock()
			seen := append([]string(nil), authGuardCalls...)
			guardMu.Unlock()
			if tc.wantOK {
				wantResult(t, m, statusSucceeded, "")
				if tr.httpsCalls.Load() != 2 || tr.v2Calls.Load() != 1 || tr.apiCalls.Load() != 1 || tr.httpCalls.Load() != 0 {
					t.Fatalf("httpsCalls=%d v2Calls=%d apiCalls=%d httpCalls=%d, want 2, 1, 1, 0", tr.httpsCalls.Load(), tr.v2Calls.Load(), tr.apiCalls.Load(), tr.httpCalls.Load())
				}
				v2Bodies, v2Refs := tr.recordedV2()
				if len(v2Bodies) != 1 || !strings.Contains(v2Bodies[0], "refresh_token=rt-super-secret") || !strings.Contains(v2Bodies[0], "client_secret=refresh-client-secret") {
					t.Fatalf("same-origin 307 refresh POST body not preserved at /v2/token: %q", v2Bodies)
				}
				if len(v2Refs) != 1 || v2Refs[0] != "" {
					t.Fatalf("same-origin refresh redirect carried Referer %q, want empty", v2Refs)
				}
				if len(seen) != 1 || seen[0] != tc.redirectTo {
					t.Fatalf("base guard calls for authority = %q, want [%q]", seen, tc.redirectTo)
				}
				return
			}
			if tr.httpCalls.Load() != 0 || len(tr.recordedHTTPBodies()) != 0 {
				t.Fatalf("plain HTTP refresh redirect received %d request(s) with bodies %q; want 0 requests and no body sent", tr.httpCalls.Load(), tr.recordedHTTPBodies())
			}
			wantResult(t, m, statusDenied, reasonAuthUnavailable)
			if tr.httpsCalls.Load() != 1 {
				t.Fatalf("initial https refresh hop calls = %d, want 1", tr.httpsCalls.Load())
			}
			if tr.apiCalls.Load() != 0 {
				t.Fatalf("API was called %d times after refused refresh; want 0", tr.apiCalls.Load())
			}
			if len(seen) != 0 {
				t.Fatalf("refused refresh redirect called base guard %q; want 0", seen)
			}
		})
	}
}

func TestBrokerOAuthRefreshRejectsMalformedAuthorityAndPreservesDialGuard(t *testing.T) {
	for _, bad := range []string{
		"http://auth.example/token",
		"https://:443/token",
		"https://auth.example:0/token",
		"https://auth.example:70000/token",
		"https://auth.example:/token",
		"https://user:pass@auth.example/token",
	} {
		t.Run(bad, func(t *testing.T) {
			dir := t.TempDir()
			profilesDir := filepath.Join(dir, "profiles")
			tokenFile := filepath.Join(profilesDir, "acct.json")
			writeTokens(t, tokenFile, "at-expired", "rt-0", time.Now().Add(-time.Minute))
			h := newHost(t, newStore(t), Config{
				Grants: map[string]Grant{"p": {Hosts: []string{"api.example:443"}, CredentialHandles: []string{"acct"}}},
				AuthProfiles: map[string]AuthProfile{
					"acct": {
						Scheme:    SchemeOAuth2,
						Provider:  "custom",
						ClientID:  "cid",
						TokenURL:  bad,
						Hosts:     []string{"api.example:443"},
						TokenFile: tokenFile,
					},
				},
				ProfilesDir: profilesDir,
				Guard:       func(context.Context, string) error { return nil },
			})
			b := h.Bind("p", packagefmt.TierT2, []string{"net.outbound:api.example:443"})
			m := dispatch(t, b, netParams("https://api.example/v1/items", `{"auth_profile":"acct"}`))
			wantResult(t, m, statusDenied, reasonAuthInvalid)
		})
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

	dir1 := t.TempDir()
	profilesDir1 := filepath.Join(dir1, "profiles")
	tokenFile1 := filepath.Join(profilesDir1, "acct.json")
	writeTokens(t, tokenFile1, "at-expired", "rt-0", time.Now().Add(-time.Minute))
	prof1 := AuthProfile{
		Scheme:    SchemeOAuth2,
		Provider:  "custom",
		ClientID:  "cid",
		TokenURL:  ts.URL + "/token",
		Hosts:     []string{"api.example:443"},
		TokenFile: tokenFile1,
	}
	h1 := newHost(t, newStore(t), Config{
		Grants:       map[string]Grant{"p": {Hosts: []string{"api.example:443"}, CredentialHandles: []string{"acct"}}},
		AuthProfiles: map[string]AuthProfile{"acct": prof1},
		ProfilesDir:  profilesDir1,
	})
	params1, _, err := prof1.Contract(oauthTestCatalog())
	if err != nil {
		t.Fatalf("Contract: %v", err)
	}
	src1, out1 := h1.profileSource("acct", prof1, params1)
	if out1 != nil {
		t.Fatalf("profileSource(prod) outcome = %+v", out1)
	}
	_, tokErr1 := src1.Credential(context.Background())
	if !errors.Is(tokErr1, firewall.ErrEgressBlocked) {
		t.Fatalf("production dial floor token refresh err = %v, want firewall.ErrEgressBlocked", tokErr1)
	}
	if tcpAccepts.Load() != 0 {
		t.Fatalf("production dial floor accepted %d TCP connections; want 0", tcpAccepts.Load())
	}

	b1 := h1.Bind("p", packagefmt.TierT2, []string{"net.outbound:api.example:443"})
	m1 := dispatch(t, b1, netParams("https://api.example/v1/items", `{"auth_profile":"acct"}`))
	wantResult(t, m1, statusDenied, reasonAuthUnavailable)
	if tcpAccepts.Load() != 0 {
		t.Fatalf("production dial floor after dispatch accepted %d TCP connections; want 0", tcpAccepts.Load())
	}

	tu, _ := url.Parse(ts.URL)
	var dialSeen atomic.Int32
	dir2 := t.TempDir()
	profilesDir2 := filepath.Join(dir2, "profiles")
	tokenFile2 := filepath.Join(profilesDir2, "acct.json")
	writeTokens(t, tokenFile2, "at-expired", "rt-0", time.Now().Add(-time.Minute))
	prof2 := AuthProfile{
		Scheme:    SchemeOAuth2,
		Provider:  "custom",
		ClientID:  "cid",
		TokenURL:  ts.URL + "/token",
		Hosts:     []string{"api.example:443"},
		TokenFile: tokenFile2,
	}
	h2 := newHost(t, newStore(t), Config{
		Grants:       map[string]Grant{"p": {Hosts: []string{"api.example:443"}, CredentialHandles: []string{"acct"}}},
		AuthProfiles: map[string]AuthProfile{"acct": prof2},
		ProfilesDir:  profilesDir2,
		Guard: func(_ context.Context, raw string) error {
			u, perr := url.Parse(raw)
			if perr == nil && strings.EqualFold(u.Host, tu.Host) {
				dialSeen.Add(1)
				return nil
			}
			return fmt.Errorf("hermetic guard refused %q", raw)
		},
	})
	params2, _, err := prof2.Contract(oauthTestCatalog())
	if err != nil {
		t.Fatalf("Contract(admit): %v", err)
	}
	src2, out2 := h2.profileSource("acct", prof2, params2)
	if out2 != nil {
		t.Fatalf("profileSource(admit) outcome = %+v", out2)
	}
	_, tokErr2 := src2.Credential(context.Background())
	if errors.Is(tokErr2, firewall.ErrEgressBlocked) {
		t.Fatalf("admitted loopback https refresh was wrongly refused as ErrEgressBlocked: %v", tokErr2)
	}
	var unknownAuth x509.UnknownAuthorityError
	if !errors.As(tokErr2, &unknownAuth) {
		t.Fatalf("admitted loopback https refresh err = %T (%v), want x509.UnknownAuthorityError proving TCP+TLS reached server", tokErr2, tokErr2)
	}
	if dialSeen.Load() == 0 || tcpAccepts.Load() == 0 {
		t.Fatalf("admitted refresh dial must pass URLDialGuard(base) and reach server TCP: dialSeen=%d tcpAccepts=%d", dialSeen.Load(), tcpAccepts.Load())
	}
}
