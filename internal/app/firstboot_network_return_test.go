package app

import (
	"context"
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
	"github.com/aiii-dot-id/aii-os/internal/genesis/genesislive"
)

func newNetworkReturnApp(t *testing.T, url string) (*App, *Config) {
	t.Helper()
	dir := t.TempDir()
	cfg := &Config{
		Identity:  IdentityConfig{KeyPath: filepath.Join(dir, "id.sec"), LedgerPath: filepath.Join(dir, "ledger.jsonl"), DBPath: filepath.Join(dir, "aii.db")},
		Dashboard: DashboardConfig{Port: 0}, Tools: ToolsConfig{CWD: dir},
		SourcePath: filepath.Join(dir, "config.json"),
		Genesis:    GenesisConfig{ServerURL: url, FirewallURL: url, BootstrapURL: url, FetchAttempts: 1},
	}
	return New(cfg), cfg
}

// The server goes offline and comes back while the very same dashboard stays
// open. Do not call the birth handler to trigger recovery: the first evidence
// must be a new request from the runtime itself.
func TestFirstbootRecoversWhenTheFoundingHostReturns(t *testing.T) {
	live, err := genesislive.Fetch()
	if err != nil {
		t.Fatal(err)
	}
	bodies := map[string][]byte{
		"/genesis/bundle":          live.Ring0,
		"/v1/ring5/pubkey.bundle":  live.Ring5PubkeyBundle,
		"/v1/ring5/bundle":         live.Ring5Bundle,
		"/v1/ring5/manifest":       live.Ring5Manifest,
		"/bootstrap/pubkey.bundle": live.BootstrapKey,
		"/bootstrap":               live.BootstrapPacket,
	}
	first := ring5RetryFirst
	ring5RetryFirst = 40 * time.Millisecond
	t.Cleanup(func() { ring5RetryFirst = first })
	for _, tc := range []struct {
		name      string
		onlyRing5 bool
	}{
		{"whole host", false}, {"Ring 5 alone", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var online atomic.Bool
			var ring0Asks atomic.Int32
			seen := make(chan struct{})
			var once sync.Once
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, ok := bodies[r.URL.Path]
				if !ok {
					http.NotFound(w, r)
					return
				}
				if r.URL.Path == "/genesis/bundle" {
					ring0Asks.Add(1)
					w.Header().Set("X-Genesis-Token", "fixture-token")
				}
				if !online.Load() && (!tc.onlyRing5 || strings.HasPrefix(r.URL.Path, "/v1/ring5/")) {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				if r.URL.Path == "/bootstrap" && r.Header.Get("X-Genesis-Token") != "fixture-token" {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				if online.Load() && ((tc.onlyRing5 && r.URL.Path == "/v1/ring5/manifest") || (!tc.onlyRing5 && r.URL.Path == "/bootstrap")) {
					once.Do(func() { close(seen) })
				}
				_, _ = w.Write(body)
			}))
			defer srv.Close()
			a, cfg := newNetworkReturnApp(t, srv.URL)
			if err := a.startFirstboot(); err != nil {
				t.Fatal(err)
			}
			defer stopApp(t, a)
			page := a.dashboard
			if page == nil || page.Origin() == "" {
				t.Fatal("first boot did not open setup")
			}
			online.Store(true)
			select {
			case <-seen:
			case <-time.After(2 * time.Second):
				t.Fatal("the open setup never fetched its missing signed artifacts after connectivity returned")
			}
			// No provider is supplied. Reaching that refusal proves that all
			// three signed-artifact checks passed, without starting a birth.
			deadline := time.Now().Add(2 * time.Second)
			for {
				_, err := a.handleGenesis(context.Background(), &dashboard.GenesisRequest{})
				if err != nil && strings.Contains(err.Error(), "provider endpoint and model are required") {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("fetched responses never passed first boot verification: %v", err)
				}
				time.Sleep(5 * time.Millisecond)
			}
			if a.dashboard != page {
				t.Fatal("setup was replaced during recovery")
			}
			if tc.onlyRing5 && ring0Asks.Load() != 1 {
				t.Fatalf("Ring 5 recovery spent another Ring 0 download: %d", ring0Asks.Load())
			}
			for _, path := range []string{cfg.Identity.KeyPath, cfg.Identity.LedgerPath, cfg.Identity.DBPath} {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatalf("recovery touched %s: %v", filepath.Base(path), err)
				}
			}
		})
	}
}

// A disconnected host is retried, but an answer that fails verification or
// spends the host's allowance is terminal even if Ring 5 is also unreachable.
func TestFirstbootRecoveryDistinguishesAnOutageFromAnAnsweredRefusal(t *testing.T) {
	for _, tc := range []struct {
		name           string
		status         int
		retry, limited bool
	}{
		{"unavailable", http.StatusServiceUnavailable, true, false},
		{"rate limit", http.StatusTooManyRequests, false, true},
		{"not found", http.StatusNotFound, false, false},
		{"invalid signed bytes", http.StatusOK, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var ring0, bootstrap atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/genesis/bundle":
					ring0.Add(1)
					w.Header().Set("Retry-After", "73")
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte("invalid signed bytes"))
				case strings.HasPrefix(r.URL.Path, "/bootstrap"):
					bootstrap.Add(1)
					w.WriteHeader(http.StatusNotFound)
				default:
					w.WriteHeader(http.StatusServiceUnavailable)
				}
			}))
			defer srv.Close()
			a, cfg := newNetworkReturnApp(t, srv.URL)
			a.genesisClient = cfg.Genesis.client(t.Context())
			limited, retry := a.foundingArtifacts.fetchMissing(t.Context(), *cfg)
			if retry != tc.retry || (limited != nil) != tc.limited || ring0.Load() != 1 || bootstrap.Load() != 0 {
				t.Fatalf("retry=%v limit=%v ring0=%d bootstrap=%d", retry, limited, ring0.Load(), bootstrap.Load())
			}
			if limited != nil && limited.RetryAfter != 73*time.Second {
				t.Fatalf("lost server wait: %v", limited)
			}
		})
	}
}

func TestStoppingFirstbootCancelsItsFoundingRecovery(t *testing.T) {
	first := ring5RetryFirst
	ring5RetryFirst = 30 * time.Millisecond
	t.Cleanup(func() { ring5RetryFirst = first })
	var retrying atomic.Bool
	entered, canceled := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if retrying.Load() && r.URL.Path == "/genesis/bundle" {
			close(entered)
			<-r.Context().Done()
			close(canceled)
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	a, _ := newNetworkReturnApp(t, srv.URL)
	if err := a.startFirstboot(); err != nil {
		t.Fatal(err)
	}
	stop := sync.OnceFunc(func() { stopApp(t, a) })
	defer stop()
	retrying.Store(true)
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("no background fetch started")
	}
	stop()
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("stop left a background request on the network")
	}
	if a.currentFounding() != &a.foundingArtifacts {
		t.Fatal("a canceled fetch published a result")
	}
}
