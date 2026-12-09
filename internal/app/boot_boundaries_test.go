package app

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/ring"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func TestStoreFailureAtBootKeepsOrReleasesTheClaim(t *testing.T) {
	for _, tc := range []struct {
		name  string
		cause error
		page  bool
	}{
		{"persistent", errors.New("fixture cannot prepare projection"), true},
		{"canceled", context.Canceled, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRestoreRig(t)
			a := New(r.cfg)
			defer stopApp(t, a)
			prior := openForStartup
			t.Cleanup(func() { openForStartup = prior })
			calls := 0
			openForStartup = func(context.Context, string, store.MirrorHead, store.EventSource) (*store.Store, error) {
				calls++
				return nil, tc.cause
			}
			err := startLiveForTest(a)
			if calls != 1 {
				t.Fatalf("fixture reached store admission %d times", calls)
			}
			reason, safe := a.SafeMode()
			if tc.page {
				if err != nil || !safe || !strings.Contains(reason, "prepare schema and replay") || !strings.Contains(reason, tc.cause.Error()) {
					t.Fatalf("persistent store failure did not hold its recovery page: %q %v", reason, err)
				}
			} else if !errors.Is(err, context.Canceled) || safe {
				t.Fatalf("canceled store admission did not return cancellation without a recovery page: %q %v", reason, err)
			}
			if a.live.Load() || fileExists(filepath.Join(r.dir, ".boot_completed")) {
				t.Fatal("failed store admission published a healthy boot")
			}
			competitor := &App{}
			release, err := competitor.claimIdentity(r.dir)
			if err == nil {
				defer release()
			}
			if tc.page && !errors.Is(err, errIdentityRunning) {
				t.Fatalf("the recovery page lost its claim: %v", err)
			}
			if !tc.page && err != nil {
				t.Fatalf("canceled admission retained its new claim: %v", err)
			}
		})
	}
}

func TestRingReplayUsesTheActivatedStore(t *testing.T) {
	r := newRestoreRig(t)
	const section = "boot-test"
	const content = "Fixture snapshot written before database exchange."
	seeded, err := store.NewForTest(r.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err = errors.Join(seeded.SaveRingSection(int(ring.Ring3), section, content), seeded.Close()); err != nil {
		t.Fatal(err)
	}
	r.cfg.Identity.DBFormat = "zstd"
	a := New(r.cfg)
	defer stopApp(t, a)
	prior := openForStartup
	t.Cleanup(func() { openForStartup = prior })
	var first *store.Store
	openForStartup = func(ctx context.Context, path string, h store.MirrorHead, src store.EventSource) (*store.Store, error) {
		s, err := prior(ctx, path, h, src)
		first = s
		return s, err
	}
	if err := startLiveForTest(a); err != nil {
		t.Fatal(err)
	}
	if a.rings == nil || a.rings.Section(ring.Ring3, section) != content {
		reason, _ := a.SafeMode()
		t.Fatalf("seeded ring section was not restored after store exchange: %s", reason)
	}
	if reason, safe := a.SafeMode(); safe || !a.live.Load() {
		t.Fatalf("ring replay failed on the activated store: %s", reason)
	}
	if first == nil || first == a.store || a.databaseState().Active != "zstd" {
		t.Fatal("fixture never exchanged the preliminary store")
	}
	if err := first.DB().PingContext(t.Context()); err == nil {
		t.Fatal("the preliminary database still accepts connections after the exchange")
	}
	if !fileExists(filepath.Join(r.dir, ".boot_completed")) {
		t.Fatal("healthy marker missing after format exchange")
	}
}

func TestBootedUpdateCheckerReadsTheCurrentEndpointAndRepo(t *testing.T) {
	const child = "AII_TEST_BOOT_CHECKER_RELOAD"
	if os.Getenv(child) != "1" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestBootedUpdateCheckerReadsTheCurrentEndpointAndRepo$", "-test.count=1")
		cmd.Env = append(os.Environ(), child+"=1")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("update checker reload fixture: %v\n%s", err, output)
		}
		return
	}
	firstCalls := make(chan string, 4)
	secondCalls := make(chan string, 4)
	endpoint := func(c chan<- string) *httptest.Server {
		return httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c <- r.Method + " " + r.URL.Path
			http.NotFound(w, r)
		}))
	}
	first := endpoint(firstCalls)
	defer first.Close()
	second := endpoint(secondCalls)
	defer second.Close()

	roots := x509.NewCertPool()
	roots.AddCert(first.Certificate())
	roots.AddCert(second.Certificate())
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	http.DefaultTransport = transport
	defer transport.CloseIdleConnections()
	r := newRestoreRig(t)
	r.cfg.Updates.APIURL, r.cfg.Updates.Repo = first.URL, "fixture/old"
	a := r.boot(t)
	defer stopApp(t, a)
	a.cfgMu.Lock()
	a.cfg.Updates.APIURL, a.cfg.Updates.Repo = second.URL, "fixture/new"
	a.cfgMu.Unlock()
	a.updateChecker.Check(t.Context())
	select {
	case path := <-secondCalls:
		if path != "GET /repos/fixture/new/releases/latest" {
			t.Fatalf("update check used a stale repository: %s", path)
		}
	default:
		t.Fatal("reloaded HTTPS endpoint received no update check")
	}
	select {
	case path := <-firstCalls:
		t.Fatalf("old HTTPS endpoint received a check: %s", path)
	default:
	}
}
