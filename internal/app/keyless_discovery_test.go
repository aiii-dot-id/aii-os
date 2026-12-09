package app

import (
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
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/llm"
	"github.com/aiii-dot-id/aii-os/internal/oauth"
)

type stubDiscoveryCredSource struct {
	mu        sync.Mutex
	sequence  []oauth.Credential
	index     int
	staleGens []uint64
	staleErr  error
}

func (s *stubDiscoveryCredSource) Credential(context.Context) (oauth.Credential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.index >= len(s.sequence) {
		return s.sequence[len(s.sequence)-1], nil
	}
	cr := s.sequence[s.index]
	s.index++
	return cr, nil
}

func (s *stubDiscoveryCredSource) Stale(_ context.Context, gen uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.staleGens = append(s.staleGens, gen)
	return s.staleErr
}

func (s *stubDiscoveryCredSource) DiscoveryQuery() map[string]string { return nil }
func (s *stubDiscoveryCredSource) BaseURL() string                   { return "" }
func (s *stubDiscoveryCredSource) Dialect() string                   { return "" }

func (s *stubDiscoveryCredSource) staleCalls() []uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]uint64, len(s.staleGens))
	copy(out, s.staleGens)
	return out
}

func writeTokenFileErr(path, token string) error {
	b, err := json.Marshal(map[string]any{
		"access_token": token,
		"expires_at":   time.Now().Add(time.Hour).Unix(),
	})
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o600)
}

func writeTokenFile(t *testing.T, path, token string) {
	t.Helper()
	if err := writeTokenFileErr(path, token); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoveryKeylessAndKeyedStaticHeaders(t *testing.T) {
	authHeaders := []string{"Authorization", "X-Api-Key", "X-Goog-Api-Key"}

	for _, tc := range []struct {
		name       string
		apiType    string
		headers    map[string]string
		wantHeader string
		wantValue  string
		body       string
	}{
		{"openai", "openai", nil, "Authorization", "Bearer dummy-key", `{"data":[{"id":"m1"}]}`},
		{"anthropic", "anthropic", map[string]string{"anthropic-version": "2023-06-01"}, "X-Api-Key", "dummy-key", `{"data":[{"id":"m1"}]}`},
		{"gemini", "gemini", nil, "X-Goog-Api-Key", "dummy-key", `{"models":[{"name":"models/m1","supportedGenerationMethods":["generateContent"]}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var seen []http.Header
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				seen = append(seen, r.Header.Clone())
				mu.Unlock()
				if r.URL.Path == "/props" {
					io.WriteString(w, `{"default_generation_settings":{"n_ctx":4096}}`)
					return
				}
				io.WriteString(w, tc.body)
			}))
			defer srv.Close()

			a := New(&Config{})
			entry := providerEntry{
				Name:    "test-" + tc.name,
				APIType: tc.apiType,
				URL:     srv.URL + "/v1",
				Headers: tc.headers,
				Local:   tc.apiType == "openai",
			}

			if _, meta, err := a.discoverMetaForEntry(context.Background(), entry, ""); err != nil {
				t.Fatalf("keyless discoverMetaForEntry failed: %v", err)
			} else if tc.apiType == "openai" && meta["m1"].Context != 4096 {
				t.Fatalf("keyless local window context = %d, want 4096", meta["m1"].Context)
			}
			if _, _, err := a.discoverMetaAt(context.Background(), entry, "", srv.URL+"/v1/models", "m1"); err != nil {
				t.Fatalf("keyless explicit capability_list failed: %v", err)
			}
			mu.Lock()
			keylessCount := len(seen)
			for i, h := range seen {
				for _, hn := range authHeaders {
					if vals, present := h[hn]; present {
						t.Errorf("keyless request %d sent %s=%q; want absent", i, hn, vals)
					}
				}
			}
			mu.Unlock()
			if keylessCount == 0 {
				t.Fatal("expected at least one keyless request")
			}

			if _, _, err := a.discoverMetaForEntry(context.Background(), entry, "dummy-key"); err != nil {
				t.Fatalf("keyed discoverMetaForEntry failed: %v", err)
			}
			if _, _, err := a.discoverMetaAt(context.Background(), entry, "dummy-key", srv.URL+"/v1/models", "m1"); err != nil {
				t.Fatalf("keyed explicit capability_list failed: %v", err)
			}
			mu.Lock()
			keyedReqs := seen[keylessCount:]
			mu.Unlock()
			if len(keyedReqs) == 0 {
				t.Fatal("expected at least one keyed request")
			}
			for i, h := range keyedReqs {
				if h.Get(tc.wantHeader) != tc.wantValue {
					t.Errorf("keyed request %d %s = %q, want %q", i, tc.wantHeader, h.Get(tc.wantHeader), tc.wantValue)
				}
			}
		})
	}
}

func TestDiscoveryWhitespaceStaticKeyRefused(t *testing.T) {
	var count atomic.Int32
	var mu sync.Mutex
	var auths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		mu.Lock()
		auths = append(auths, r.Header.Get("Authorization"))
		mu.Unlock()
		switch r.URL.Path {
		case "/props":
			io.WriteString(w, `{"default_generation_settings":{"n_ctx":8192}}`)
		default:
			io.WriteString(w, `{"data":[{"id":"m1"}]}`)
		}
	}))
	defer srv.Close()

	checkInvalid := func(t *testing.T, label, entryName, badKey, wantFault string, err error) {
		t.Helper()
		if !errors.Is(err, llm.ErrInvalidAPIKey) {
			t.Fatalf("%s: err = %v, want llm.ErrInvalidAPIKey", label, err)
		}
		msg := err.Error()
		if !strings.Contains(msg, entryName) {
			t.Fatalf("%s: err %q does not name provider %q", label, msg, entryName)
		}
		if !strings.Contains(msg, wantFault) {
			t.Fatalf("%s: err %q does not name fault %q", label, msg, wantFault)
		}
		if strings.Contains(msg, "dummy") || strings.Contains(msg, badKey) {
			t.Fatalf("%s: err %q leaked key bytes", label, msg)
		}
	}

	badKeys := []struct {
		label string
		key   string
		fault string
	}{
		{"whitespace_only", "   ", "contains only whitespace"},
		{"trailing_lf", "dummy-key\n", "contains a control character"},
		{"trailing_crlf", "dummy-key\r\n", "contains a control character"},
		{"interior_nul", "dummy\x00key", "contains a control character"},
		{"surrounding_spaces", " dummy-key ", "has leading and trailing whitespace"},
		{"leading_space", " dummy-key", "has leading whitespace"},
		{"trailing_space", "dummy-key ", "has trailing whitespace"},
	}

	a := New(&Config{})
	entry := providerEntry{Name: "local-test", APIType: "openai", URL: srv.URL + "/v1", Local: true, Models: []string{"m1"}}
	anthEntry := providerEntry{Name: "anth-test", APIType: "anthropic", URL: srv.URL, Headers: map[string]string{"anthropic-version": "2023-06-01"}}
	gemEntry := providerEntry{Name: "gem-test", APIType: "gemini", URL: srv.URL + "/v1beta"}
	otherEntry := providerEntry{Name: "local-other", APIType: "openai", URL: "http://127.0.0.1:1/v1", Local: true}
	reg := &providerRegistry{Providers: []providerEntry{entry, otherEntry}}

	for _, bk := range badKeys {
		_, _, err := a.discoverMetaForEntry(context.Background(), entry, bk.key)
		checkInvalid(t, "discoverMetaForEntry/openai/"+bk.label, entry.Name, bk.key, bk.fault, err)

		_, _, err = a.discoverMetaForEntry(context.Background(), anthEntry, bk.key)
		checkInvalid(t, "discoverMetaForEntry/anthropic/"+bk.label, anthEntry.Name, bk.key, bk.fault, err)

		_, _, err = a.discoverMetaForEntry(context.Background(), gemEntry, bk.key)
		checkInvalid(t, "discoverMetaForEntry/gemini/"+bk.label, gemEntry.Name, bk.key, bk.fault, err)

		_, _, err = a.discoverMetaAt(context.Background(), entry, bk.key, srv.URL+"/v1/models", "m1")
		checkInvalid(t, "discoverMetaAt/"+bk.label, entry.Name, bk.key, bk.fault, err)

		_, err = a.discoverForProvider(context.Background(), reg, entry.Name, "", bk.key)
		checkInvalid(t, "discoverForProvider/same-origin/"+bk.label, entry.Name, bk.key, bk.fault, err)

		_, err = a.discoverForProvider(context.Background(), reg, otherEntry.Name, srv.URL+"/v1", bk.key)
		checkInvalid(t, "discoverForProvider/off-origin/"+bk.label, otherEntry.Name, bk.key, bk.fault, err)

		body, err := localRoute(context.Background(), entry.Name, srv.URL+"/props", bk.key)
		if body != nil {
			t.Fatalf("localRoute/%s body = %q, want nil", bk.label, body)
		}
		checkInvalid(t, "localRoute/"+bk.label, entry.Name, bk.key, bk.fault, err)

		existing := map[string]modelMeta{"m1": {MaxOut: 512}}
		gotMeta, err := askLocalWindows(context.Background(), entry, bk.key, []string{"m1"}, existing)
		checkInvalid(t, "askLocalWindows/"+bk.label, entry.Name, bk.key, bk.fault, err)
		if gotMeta["m1"].Context != 0 || gotMeta["m1"].MaxOut != 512 {
			t.Fatalf("askLocalWindows/%s mutated metadata: got %+v", bk.label, gotMeta["m1"])
		}

		badEntry := entry
		badEntry.APIKey = bk.key
		st := a.probeOne(badEntry)
		if st.state != probeKeyRefused || !strings.Contains(st.reason, badEntry.Name) || !strings.Contains(st.reason, bk.fault) || strings.Contains(st.reason, "dummy") {
			t.Fatalf("probeOne/%s = (%q, %q); want probeKeyRefused naming entry+fault without key", bk.label, st.state, st.reason)
		}

		_, err = a.entryTransport(entry, bk.key)
		checkInvalid(t, "entryTransport/"+bk.label, entry.Name, bk.key, bk.fault, err)
	}
	if got := count.Load(); got != 0 {
		t.Fatalf("handler received %d requests across all invalid static key cases, want 0", got)
	}

	gotMeta, err := askLocalWindows(context.Background(), entry, "", []string{"m1"}, map[string]modelMeta{"m1": {MaxOut: 512}})
	if err != nil {
		t.Fatalf("askLocalWindows with absent key failed: %v", err)
	}
	if gotMeta["m1"].Context != 8192 || gotMeta["m1"].MaxOut != 512 {
		t.Fatalf("askLocalWindows with absent key got %+v, want Context=8192 MaxOut=512", gotMeta["m1"])
	}
	if count.Load() != 1 {
		t.Fatalf("absent localRoute requests = %d, want 1", count.Load())
	}

	tokPath := filepath.Join(t.TempDir(), "tok.json")
	writeTokenFile(t, tokPath, "file-tok-1")
	credEntry := providerEntry{
		Name:       "cred-with-unused-static",
		APIType:    "openai",
		URL:        srv.URL + "/v1",
		APIKey:     " dummy-key\n",
		Credential: "file:" + tokPath,
	}
	if models, _, err := a.discoverMetaForEntry(context.Background(), credEntry, " dummy-key\n"); err != nil || len(models) != 1 || models[0] != "m1" {
		t.Fatalf("valid CredentialSource with unused malformed static key failed: models=%v err=%v", models, err)
	}
	mu.Lock()
	lastAuth := auths[len(auths)-1]
	mu.Unlock()
	if lastAuth != "Bearer file-tok-1" {
		t.Fatalf("valid CredentialSource sent %q, want \"Bearer file-tok-1\"", lastAuth)
	}
}

func TestDiscoveryRequiredCredentialSourceSplitControls(t *testing.T) {
	for _, explicitList := range []bool{false, true} {
		label := "models"
		if explicitList {
			label = "capability_list"
		}
		t.Run("stub/"+label, func(t *testing.T) {
			runDiscoveryStubSplit(t, explicitList)
		})
	}
	t.Run("file_source_end_to_end", runDiscoveryFileSourceSplit)
}

func runDiscoveryStubSplit(t *testing.T, explicitList bool) {
	t.Helper()
	atFor := func(base string) string {
		if explicitList {
			return base + "/v1/models"
		}
		return ""
	}

	for _, tc := range []struct {
		name  string
		token string
	}{
		{"initial_empty", ""},
		{"initial_whitespace", "  \t "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var count atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				count.Add(1)
				io.WriteString(w, `{"data":[{"id":"m1"}]}`)
			}))
			defer srv.Close()

			e := providerEntry{Name: "p", APIType: "openai", URL: srv.URL + "/v1", Credential: "stub"}
			src := &stubDiscoveryCredSource{sequence: []oauth.Credential{{Token: tc.token, Gen: 1}}}
			_, _, err := discoverMetaWithCredential(context.Background(), e, atFor(srv.URL), "", src)
			if !errors.Is(err, errCredentialUnavailable) || !errors.Is(err, llm.ErrEmptyCredential) {
				t.Fatalf("err = %v, want errCredentialUnavailable + ErrEmptyCredential", err)
			}
			if count.Load() != 0 {
				t.Fatalf("requests = %d, want 0", count.Load())
			}
			if stale := src.staleCalls(); len(stale) != 0 {
				t.Fatalf("Stale calls = %v, want 0", stale)
			}
		})
	}

	for _, tc := range []struct {
		name    string
		refresh string
	}{
		{"stale_empty_refresh", ""},
		{"stale_whitespace_refresh", "   "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var count atomic.Int32
			var mu sync.Mutex
			var auths []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				count.Add(1)
				mu.Lock()
				auths = append(auths, r.Header.Get("Authorization"))
				mu.Unlock()
				w.WriteHeader(http.StatusUnauthorized)
			}))
			defer srv.Close()

			e := providerEntry{Name: "p", APIType: "openai", URL: srv.URL + "/v1", Credential: "stub"}
			src := &stubDiscoveryCredSource{sequence: []oauth.Credential{
				{Token: "tok-1", Gen: 1},
				{Token: tc.refresh, Gen: 2},
			}}
			_, _, err := discoverMetaWithCredential(context.Background(), e, atFor(srv.URL), "", src)
			if !errors.Is(err, errCredentialUnavailable) || !errors.Is(err, llm.ErrEmptyCredential) {
				t.Fatalf("err = %v, want errCredentialUnavailable + ErrEmptyCredential", err)
			}
			if count.Load() != 1 {
				t.Fatalf("requests = %d, want 1", count.Load())
			}
			if len(auths) != 1 || auths[0] != "Bearer tok-1" {
				t.Fatalf("auths = %q, want [\"Bearer tok-1\"]", auths)
			}
			if stale := src.staleCalls(); len(stale) != 1 || stale[0] != 1 {
				t.Fatalf("Stale calls = %v, want [1]", stale)
			}
		})
	}

	t.Run("stale_valid_refresh", func(t *testing.T) {
		var count atomic.Int32
		var mu sync.Mutex
		var auths []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := count.Add(1)
			mu.Lock()
			auths = append(auths, r.Header.Get("Authorization"))
			mu.Unlock()
			if n == 1 {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			io.WriteString(w, `{"data":[{"id":"m1"}]}`)
		}))
		defer srv.Close()

		e := providerEntry{Name: "p", APIType: "openai", URL: srv.URL + "/v1", Credential: "stub"}
		src := &stubDiscoveryCredSource{sequence: []oauth.Credential{
			{Token: "tok-1", Gen: 1},
			{Token: "tok-2", Gen: 2},
		}}
		models, _, err := discoverMetaWithCredential(context.Background(), e, atFor(srv.URL), "", src)
		if err != nil || len(models) != 1 || models[0] != "m1" {
			t.Fatalf("valid refresh got models=%v err=%v", models, err)
		}
		if count.Load() != 2 {
			t.Fatalf("requests = %d, want 2", count.Load())
		}
		if len(auths) != 2 || auths[0] != "Bearer tok-1" || auths[1] != "Bearer tok-2" {
			t.Fatalf("auths = %q, want [\"Bearer tok-1\" \"Bearer tok-2\"]", auths)
		}
		if stale := src.staleCalls(); len(stale) != 1 || stale[0] != 1 {
			t.Fatalf("Stale calls = %v, want [1]", stale)
		}
	})
}

func runDiscoveryFileSourceSplit(t *testing.T) {
	t.Helper()

	t.Run("initial_whitespace_file", func(t *testing.T) {
		var count atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			count.Add(1)
			io.WriteString(w, `{"data":[{"id":"m1"}]}`)
		}))
		defer srv.Close()

		tokPath := filepath.Join(t.TempDir(), "tok.json")
		writeTokenFile(t, tokPath, "   ")
		a := New(&Config{})
		e := providerEntry{Name: "file-ws", APIType: "openai", URL: srv.URL + "/v1", Credential: "file:" + tokPath}
		if _, _, err := a.discoverMetaAt(context.Background(), e, "", "", ""); !errors.Is(err, errCredentialUnavailable) {
			t.Fatalf("err = %v, want errCredentialUnavailable", err)
		}
		if count.Load() != 0 {
			t.Fatalf("requests = %d, want 0", count.Load())
		}
	})

	t.Run("stale_whitespace_file", func(t *testing.T) {
		tokPath := filepath.Join(t.TempDir(), "tok.json")
		writeTokenFile(t, tokPath, "tok-1")
		var count atomic.Int32
		var mu sync.Mutex
		var auths []string
		var rewriteErr error
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			count.Add(1)
			rerr := writeTokenFileErr(tokPath, "   ")
			mu.Lock()
			auths = append(auths, r.Header.Get("Authorization"))
			if rewriteErr == nil && rerr != nil {
				rewriteErr = rerr
			}
			mu.Unlock()
			w.WriteHeader(http.StatusUnauthorized)
		}))
		defer srv.Close()

		a := New(&Config{})
		e := providerEntry{Name: "file-stale-ws", APIType: "openai", URL: srv.URL + "/v1", Credential: "file:" + tokPath}
		_, _, err := a.discoverMetaAt(context.Background(), e, "", "", "")
		mu.Lock()
		gotErr := rewriteErr
		gotAuths := append([]string(nil), auths...)
		mu.Unlock()
		if gotErr != nil {
			t.Fatalf("handler token rewrite error: %v", gotErr)
		}
		if !errors.Is(err, errCredentialUnavailable) {
			t.Fatalf("err = %v, want errCredentialUnavailable", err)
		}
		if count.Load() != 1 || len(gotAuths) != 1 || gotAuths[0] != "Bearer tok-1" {
			t.Fatalf("requests=%d auths=%q, want 1 request with [\"Bearer tok-1\"]", count.Load(), gotAuths)
		}
	})

	orderedRefreshReceiver := func(onFirst func() error) (*httptest.Server, func() ([]string, error)) {
		var mu sync.Mutex
		var auths []string
		var firstErr error
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			auth := r.Header.Get("Authorization")
			mu.Lock()
			auths = append(auths, auth)
			n := len(auths)
			mu.Unlock()
			if n == 1 {
				if auth != "Bearer tok-1" {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if onFirst != nil {
					if err := onFirst(); err != nil {
						mu.Lock()
						firstErr = err
						mu.Unlock()
					}
				}
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if auth != "Bearer tok-2" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			io.WriteString(w, `{"data":[{"id":"m1"}]}`)
		}))
		return srv, func() ([]string, error) {
			mu.Lock()
			defer mu.Unlock()
			return append([]string(nil), auths...), firstErr
		}
	}

	t.Run("stale_valid_file", func(t *testing.T) {
		tokPath := filepath.Join(t.TempDir(), "tok.json")
		writeTokenFile(t, tokPath, "tok-1")
		srv, snapshot := orderedRefreshReceiver(func() error {
			return writeTokenFileErr(tokPath, "tok-2")
		})
		defer srv.Close()

		a := New(&Config{})
		e := providerEntry{Name: "file-stale-ok", APIType: "openai", URL: srv.URL + "/v1", Credential: "file:" + tokPath}
		models, _, err := a.discoverMetaAt(context.Background(), e, "", "", "")
		gotAuths, rewriteErr := snapshot()
		if rewriteErr != nil {
			t.Fatalf("handler token rewrite error: %v", rewriteErr)
		}
		if err != nil || len(models) != 1 || models[0] != "m1" {
			t.Fatalf("valid file refresh got models=%v err=%v", models, err)
		}
		if len(gotAuths) != 2 || gotAuths[0] != "Bearer tok-1" || gotAuths[1] != "Bearer tok-2" {
			t.Fatalf("auths = %q, want [\"Bearer tok-1\" \"Bearer tok-2\"]", gotAuths)
		}
	})

	t.Run("stale_replayed_old_token_rejected", func(t *testing.T) {
		srv, snapshot := orderedRefreshReceiver(nil)
		defer srv.Close()

		e := providerEntry{Name: "replay-old", APIType: "openai", URL: srv.URL + "/v1", Credential: "stub"}
		src := &stubDiscoveryCredSource{sequence: []oauth.Credential{
			{Token: "tok-1", Gen: 1},
			{Token: "tok-1", Gen: 2},
		}}
		_, _, err := discoverMetaWithCredential(context.Background(), e, "", "", src)
		gotAuths, _ := snapshot()
		if !errors.Is(err, errCredentialRejected) {
			t.Fatalf("replayed old bearer err = %v, want errCredentialRejected", err)
		}
		if len(gotAuths) != 2 || gotAuths[0] != "Bearer tok-1" || gotAuths[1] != "Bearer tok-1" {
			t.Fatalf("auths = %q, want [\"Bearer tok-1\" \"Bearer tok-1\"]", gotAuths)
		}
	})
}

func TestSetProviderAndRestoreRefuseMalformedAPIKeyPreservingSavedCredential(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		io.WriteString(w, `{"data":[{"id":"m1"}]}`)
	}))
	defer srv.Close()

	a := newProvidersApp(t)
	if err := a.setProvider(providerEntry{
		Name: "Alpha", APIType: "openai", URL: srv.URL + "/v1",
		APIKey: "saved-secret", DefaultModel: "m1", Models: []string{"m1"}, Default: true,
	}, false); err != nil {
		t.Fatalf("seed provider: %v", err)
	}

	savedKey := func(t *testing.T) string {
		t.Helper()
		reg, err := a.loadProviders()
		if err != nil {
			t.Fatalf("loadProviders: %v", err)
		}
		for _, e := range reg.Providers {
			if e.Name == "Alpha" {
				return e.APIKey
			}
		}
		t.Fatal("Alpha missing from providers.json")
		return ""
	}

	badKeys := []struct {
		label string
		key   string
		fault string
	}{
		{"padded", " dummy-key ", "leading and trailing whitespace"},
		{"spaces_only", "   ", "contains only whitespace"},
		{"newline", "dummy-key\n", "control character"},
	}

	for _, bk := range badKeys {
		for _, clearKey := range []bool{false, true} {
			err := a.setProviderInfo(dashboard.ProviderEdit{
				ProviderInfo: dashboard.ProviderInfo{
					Name: "Alpha", APIType: "openai", Endpoint: srv.URL + "/v1",
					DefaultModel: "m1", Chat: true, Default: true,
				},
				APIKey:   bk.key,
				ClearKey: clearKey,
			})
			if !errors.Is(err, llm.ErrInvalidAPIKey) {
				t.Fatalf("setProviderInfo(%s, clear=%v): err = %v, want llm.ErrInvalidAPIKey", bk.label, clearKey, err)
			}
			msg := err.Error()
			if !strings.Contains(msg, "Alpha") || !strings.Contains(msg, bk.fault) {
				t.Fatalf("setProviderInfo(%s): err %q missing provider or fault %q", bk.label, msg, bk.fault)
			}
			if strings.Contains(msg, "dummy-key") {
				t.Fatalf("setProviderInfo(%s): err %q leaked secret text", bk.label, msg)
			}
			if got := savedKey(t); got != "saved-secret" {
				t.Fatalf("setProviderInfo(%s, clear=%v): saved key mutated to %q, want saved-secret", bk.label, clearKey, got)
			}
		}

		if _, err := a.upsertBirthProvider(&dashboard.GenesisRequest{
			Provider: "Alpha", Endpoint: srv.URL + "/v1", Model: "m1", APIKey: bk.key,
		}); !errors.Is(err, llm.ErrInvalidAPIKey) {
			t.Fatalf("upsertBirthProvider(%s): err = %v, want llm.ErrInvalidAPIKey", bk.label, err)
		}
		if got := savedKey(t); got != "saved-secret" {
			t.Fatalf("upsertBirthProvider(%s): saved key mutated to %q, want saved-secret", bk.label, got)
		}
	}
	if got := hits.Load(); got != 0 {
		t.Fatalf("refused saves made %d upstream requests, want 0", got)
	}

	if err := a.setProviderInfo(dashboard.ProviderEdit{
		ProviderInfo: dashboard.ProviderInfo{
			Name: "Alpha", APIType: "openai", Endpoint: srv.URL + "/v1",
			DefaultModel: "m1", Chat: true, Default: true,
		},
		APIKey:   "",
		ClearKey: false,
	}); err != nil {
		t.Fatalf("setProviderInfo(empty keep): %v", err)
	}
	if got := savedKey(t); got != "saved-secret" {
		t.Fatalf("empty keep saved key = %q, want saved-secret", got)
	}

	if err := a.setProviderInfo(dashboard.ProviderEdit{
		ProviderInfo: dashboard.ProviderInfo{
			Name: "Alpha", APIType: "openai", Endpoint: srv.URL + "/v1",
			DefaultModel: "m1", Chat: true, Default: true,
		},
		APIKey: "clean-key",
	}); err != nil {
		t.Fatalf("setProviderInfo(clean): %v", err)
	}
	if got := savedKey(t); got != "clean-key" {
		t.Fatalf("clean saved key = %q, want clean-key", got)
	}

	if _, err := a.upsertBirthProvider(&dashboard.GenesisRequest{
		Provider: "Alpha", Endpoint: srv.URL + "/v1", Model: "m1", APIKey: "birth-clean-key",
	}); err != nil {
		t.Fatalf("upsertBirthProvider(clean): %v", err)
	}
	if got := savedKey(t); got != "birth-clean-key" {
		t.Fatalf("clean upsertBirthProvider key = %q, want birth-clean-key", got)
	}
}
