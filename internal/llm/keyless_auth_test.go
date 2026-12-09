package llm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

type authTransportPath struct {
	name         string
	staticHeader string
	staticValue  func(string) string
	invoke       func(ctx context.Context, endpoint, apiKey string, creds CredentialSource) error
	reply        func(w http.ResponseWriter)
}

func allAuthTransportPaths() []authTransportPath {
	bearerVal := func(k string) string { return "Bearer " + k }
	rawVal := func(k string) string { return k }
	chatMsg := []Message{{Role: "user", Content: "ping"}}
	return []authTransportPath{
		{
			name:         "openai-whole",
			staticHeader: "Authorization",
			staticValue:  bearerVal,
			invoke: func(ctx context.Context, endpoint, apiKey string, creds CredentialSource) error {
				c := New(&ClientConfig{Entry: "test-entry", Endpoint: endpoint + "/v1", APIKey: apiKey, Credential: creds, Model: "m1", Provider: "openai", NoStream: true, Retries: -1})
				_, err := c.Chat(ctx, chatMsg, ChatOptions{})
				return err
			},
			reply: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
			},
		},
		{
			name:         "openai-stream",
			staticHeader: "Authorization",
			staticValue:  bearerVal,
			invoke: func(ctx context.Context, endpoint, apiKey string, creds CredentialSource) error {
				c := New(&ClientConfig{Entry: "test-entry", Endpoint: endpoint + "/v1", APIKey: apiKey, Credential: creds, Model: "m1", Provider: "openai", Retries: -1})
				_, err := c.Chat(ctx, chatMsg, ChatOptions{})
				return err
			},
			reply: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "text/event-stream")
				io.WriteString(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
			},
		},
		{
			name:         "embeddings",
			staticHeader: "Authorization",
			staticValue:  bearerVal,
			invoke: func(ctx context.Context, endpoint, apiKey string, creds CredentialSource) error {
				c := New(&ClientConfig{Entry: "test-entry", Endpoint: endpoint + "/v1", APIKey: apiKey, Credential: creds, Model: "m1", Provider: "openai", Retries: -1})
				_, err := c.Embed(ctx, "embed-1", []string{"hi"})
				return err
			},
			reply: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, `{"model":"embed-1","data":[{"index":0,"embedding":[1]}]}`)
			},
		},
		{
			name:         "responses",
			staticHeader: "Authorization",
			staticValue:  bearerVal,
			invoke: func(ctx context.Context, endpoint, apiKey string, creds CredentialSource) error {
				c := New(&ClientConfig{Entry: "test-entry", Endpoint: endpoint + "/v1", APIKey: apiKey, Credential: creds, Model: "m1", Provider: "responses", Retries: -1})
				_, err := c.Chat(ctx, chatMsg, ChatOptions{})
				return err
			},
			reply: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "text/event-stream")
				io.WriteString(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"r1\",\"model\":\"m1\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"ok\"}]}]}}\n\n")
			},
		},
		{
			name:         "anthropic",
			staticHeader: "X-Api-Key",
			staticValue:  rawVal,
			invoke: func(ctx context.Context, endpoint, apiKey string, creds CredentialSource) error {
				c := New(&ClientConfig{Entry: "test-entry", Endpoint: endpoint, APIKey: apiKey, Credential: creds, Model: "claude-fixture", Provider: "anthropic", NoStream: true, Headers: anthropicHeaders(), Retries: -1})
				_, err := c.Chat(ctx, chatMsg, ChatOptions{})
				return err
			},
			reply: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, `{"content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`)
			},
		},
		{
			name:         "gemini-whole",
			staticHeader: "X-Goog-Api-Key",
			staticValue:  rawVal,
			invoke: func(ctx context.Context, endpoint, apiKey string, creds CredentialSource) error {
				c := New(&ClientConfig{Entry: "test-entry", Endpoint: endpoint + "/v1beta", APIKey: apiKey, Credential: creds, Model: "gemini-fixture", Provider: "gemini", NoStream: true, Retries: -1})
				_, err := c.Chat(ctx, chatMsg, ChatOptions{})
				return err
			},
			reply: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, geminiOK)
			},
		},
		{
			name:         "gemini-stream",
			staticHeader: "X-Goog-Api-Key",
			staticValue:  rawVal,
			invoke: func(ctx context.Context, endpoint, apiKey string, creds CredentialSource) error {
				c := New(&ClientConfig{Entry: "test-entry", Endpoint: endpoint + "/v1beta", APIKey: apiKey, Credential: creds, Model: "gemini-fixture", Provider: "gemini", Retries: -1})
				_, err := c.Chat(ctx, chatMsg, ChatOptions{})
				return err
			},
			reply: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "text/event-stream")
				io.WriteString(w, sse(geminiOK))
			},
		},
		{
			name:         "gemini-embed",
			staticHeader: "X-Goog-Api-Key",
			staticValue:  rawVal,
			invoke: func(ctx context.Context, endpoint, apiKey string, creds CredentialSource) error {
				c := New(&ClientConfig{Entry: "test-entry", Endpoint: endpoint + "/v1beta", APIKey: apiKey, Credential: creds, Model: "gemini-fixture", Provider: "gemini", Retries: -1})
				_, err := c.Embed(ctx, "embed-1", []string{"hi"})
				return err
			},
			reply: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, `{"embeddings":[{"values":[1]}]}`)
			},
		},
	}
}

type scriptedCredSource struct {
	mu        sync.Mutex
	sequence  []Credential
	index     int
	staleGens []uint64
	staleErr  error
}

func (s *scriptedCredSource) Credential(context.Context) (Credential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.index >= len(s.sequence) {
		return s.sequence[len(s.sequence)-1], nil
	}
	cr := s.sequence[s.index]
	s.index++
	return cr, nil
}

func (s *scriptedCredSource) Stale(_ context.Context, gen uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.staleGens = append(s.staleGens, gen)
	return s.staleErr
}

func (s *scriptedCredSource) staleCalls() []uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]uint64, len(s.staleGens))
	copy(out, s.staleGens)
	return out
}

func TestKeylessStaticOmitsAuthHeaders(t *testing.T) {
	authHeaders := []string{"Authorization", "X-Api-Key", "X-Goog-Api-Key"}
	for _, path := range allAuthTransportPaths() {
		t.Run(path.name, func(t *testing.T) {
			var count atomic.Int32
			var mu sync.Mutex
			var gotHeaders []http.Header
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				count.Add(1)
				io.Copy(io.Discard, r.Body)
				mu.Lock()
				gotHeaders = append(gotHeaders, r.Header.Clone())
				mu.Unlock()
				path.reply(w)
			}))
			defer srv.Close()

			if err := path.invoke(context.Background(), srv.URL, "", nil); err != nil {
				t.Fatalf("keyless %s failed: %v", path.name, err)
			}
			if got := count.Load(); got != 1 {
				t.Fatalf("requests = %d, want 1", got)
			}
			for _, hName := range authHeaders {
				if vals, present := gotHeaders[0][hName]; present {
					t.Errorf("%s sent %s header %q on keyless static entry; want header absent", path.name, hName, vals)
				}
			}
		})
	}
}

func TestStaticKeyCarriesExpectedAuthHeader(t *testing.T) {
	allHeaders := []string{"Authorization", "X-Api-Key", "X-Goog-Api-Key"}
	for _, path := range allAuthTransportPaths() {
		t.Run(path.name, func(t *testing.T) {
			var count atomic.Int32
			var mu sync.Mutex
			var got http.Header
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				count.Add(1)
				io.Copy(io.Discard, r.Body)
				mu.Lock()
				got = r.Header.Clone()
				mu.Unlock()
				path.reply(w)
			}))
			defer srv.Close()

			if err := path.invoke(context.Background(), srv.URL, "dummy-key", nil); err != nil {
				t.Fatalf("keyed %s failed: %v", path.name, err)
			}
			if count.Load() != 1 {
				t.Fatalf("requests = %d, want 1", count.Load())
			}
			want := path.staticValue("dummy-key")
			if got.Get(path.staticHeader) != want {
				t.Errorf("%s %s = %q, want %q", path.name, path.staticHeader, got.Get(path.staticHeader), want)
			}
			for _, hName := range allHeaders {
				if hName == path.staticHeader {
					continue
				}
				if vals, present := got[hName]; present {
					t.Errorf("%s unexpectedly sent %s=%q", path.name, hName, vals)
				}
			}
		})
	}
}

func TestWhitespaceStaticKeyRefusedBeforeRequest(t *testing.T) {
	badCases := []struct {
		label string
		key   string
		fault string
	}{
		{"single_space", " ", "contains only whitespace"},
		{"multi_space", "   ", "contains only whitespace"},
		{"tabs_newlines", "\t\n ", "contains only whitespace"},
		{"trailing_lf", "dummy-key\n", "contains a control character"},
		{"trailing_crlf", "dummy-key\r\n", "contains a control character"},
		{"interior_nul", "dummy\x00key", "contains a control character"},
		{"interior_tab", "dummy\tkey", "contains a control character"},
		{"surrounding_spaces", " dummy-key ", "has leading and trailing whitespace"},
		{"leading_space", " dummy-key", "has leading whitespace"},
		{"trailing_space", "dummy-key ", "has trailing whitespace"},
	}

	for _, path := range allAuthTransportPaths() {
		t.Run(path.name, func(t *testing.T) {
			var count atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				count.Add(1)
				io.Copy(io.Discard, r.Body)
				path.reply(w)
			}))
			defer srv.Close()

			for _, bc := range badCases {
				err := path.invoke(context.Background(), srv.URL, bc.key, nil)
				if !errors.Is(err, ErrInvalidAPIKey) {
					t.Errorf("%s/%s: err = %v, want ErrInvalidAPIKey", path.name, bc.label, err)
					continue
				}
				msg := err.Error()
				wantMsg := fmt.Sprintf("credential: provider %q: invalid API key: %s", "test-entry", bc.fault)
				if msg != wantMsg {
					t.Errorf("%s/%s: err = %q, want exact %q (must name provider and fault without leaking key bytes)", path.name, bc.label, msg, wantMsg)
				}
				if strings.Contains(msg, "dummy") || (strings.TrimSpace(bc.key) != "" && strings.Contains(msg, bc.key)) {
					t.Errorf("%s/%s: err %q leaked key bytes", path.name, bc.label, msg)
				}
			}
			if got := count.Load(); got != 0 {
				t.Fatalf("%s sent %d requests for invalid static keys, want 0", path.name, got)
			}

			validCreds := &scriptedCredSource{sequence: []Credential{{Token: "tok-valid", Gen: 1}}}
			if err := path.invoke(context.Background(), srv.URL, " dummy-key\n", validCreds); err != nil {
				t.Fatalf("%s with valid CredentialSource and unused malformed static key failed: %v", path.name, err)
			}
			if got := count.Load(); got != 1 {
				t.Fatalf("%s valid CredentialSource requests = %d, want 1", path.name, got)
			}
		})
	}
}

func TestRequiredCredentialSourceSplitControls(t *testing.T) {
	for _, path := range allAuthTransportPaths() {
		t.Run(path.name, func(t *testing.T) {
			runCredentialSourceSplitForPath(t, path)
		})
	}
}

func runCredentialSourceSplitForPath(t *testing.T, path authTransportPath) {
	t.Helper()

	for _, tc := range []struct {
		name  string
		token string
	}{
		{"initial_empty", ""},
		{"initial_whitespace", " \t\n "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var count atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				count.Add(1)
				io.Copy(io.Discard, r.Body)
				path.reply(w)
			}))
			defer srv.Close()

			src := &scriptedCredSource{sequence: []Credential{{Token: tc.token, Gen: 1}}}
			err := path.invoke(context.Background(), srv.URL, "", src)
			if !errors.Is(err, ErrEmptyCredential) {
				t.Fatalf("err = %v, want ErrEmptyCredential", err)
			}
			if got := count.Load(); got != 0 {
				t.Fatalf("handler received %d requests, want 0", got)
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
				io.Copy(io.Discard, r.Body)
				mu.Lock()
				auths = append(auths, r.Header.Get("Authorization"))
				mu.Unlock()
				w.WriteHeader(http.StatusUnauthorized)
				io.WriteString(w, `{"error":"expired"}`)
			}))
			defer srv.Close()

			src := &scriptedCredSource{sequence: []Credential{
				{Token: "tok-1", Gen: 1},
				{Token: tc.refresh, Gen: 2},
			}}
			err := path.invoke(context.Background(), srv.URL, "", src)
			if !errors.Is(err, ErrEmptyCredential) {
				t.Fatalf("err = %v, want ErrEmptyCredential", err)
			}
			if got := count.Load(); got != 1 {
				t.Fatalf("handler received %d requests, want 1", got)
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
			io.Copy(io.Discard, r.Body)
			mu.Lock()
			auths = append(auths, r.Header.Get("Authorization"))
			mu.Unlock()
			if n == 1 {
				w.WriteHeader(http.StatusUnauthorized)
				io.WriteString(w, `{"error":"expired"}`)
				return
			}
			path.reply(w)
		}))
		defer srv.Close()

		src := &scriptedCredSource{sequence: []Credential{
			{Token: "tok-1", Gen: 1},
			{Token: "tok-2", Gen: 2},
		}}
		if err := path.invoke(context.Background(), srv.URL, "", src); err != nil {
			t.Fatalf("valid refresh failed: %v", err)
		}
		if got := count.Load(); got != 2 {
			t.Fatalf("handler received %d requests, want 2", got)
		}
		if len(auths) != 2 || auths[0] != "Bearer tok-1" || auths[1] != "Bearer tok-2" {
			t.Fatalf("auths = %q, want [\"Bearer tok-1\" \"Bearer tok-2\"]", auths)
		}
		if stale := src.staleCalls(); len(stale) != 1 || stale[0] != 1 {
			t.Fatalf("Stale calls = %v, want [1]", stale)
		}
	})
}
