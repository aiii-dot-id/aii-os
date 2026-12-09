package plugincatalog

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	neturl "net/url"
	"strings"
	"sync"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/packagefmt/packagetest"
)

const queryMarker = "tok-QUERYMARKER-7f3a"

func overLoopback(t *testing.T, servers ...*httptest.Server) {
	t.Helper()
	pool := x509.NewCertPool()
	for _, s := range servers {
		pool.AddCert(s.Certificate())
	}
	guard, transport := fetchGuard, fetchTransport
	fetchGuard = func(context.Context, string) error { return nil }
	fetchTransport = &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}
	t.Cleanup(func() { fetchGuard, fetchTransport = guard, transport })
}

func besideCatalog(t *testing.T, raw string) *Catalog {
	t.Helper()
	plat, err := packagetest.NewRole("query-leak-test", packagetest.KeyTypePlatformRelease)
	if err != nil {
		t.Fatal(err)
	}
	var cat Catalog
	cat.Open("", "", plat.Env, func() string { return raw })
	return &cat
}

func TestARedirectedCatalogFetchCarriesNoQueryOnward(t *testing.T) {
	var mu sync.Mutex
	var mirrorAsked string
	var onward http.Header
	elsewhere := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		onward = r.Header.Clone()
		mu.Unlock()
		_, _ = io.WriteString(w, "list")
	}))
	t.Cleanup(elsewhere.Close)
	mirror := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		mirrorAsked = r.URL.RawQuery
		mu.Unlock()
		http.Redirect(w, r, elsewhere.URL+"/moved/status.json", http.StatusFound)
	}))
	t.Cleanup(mirror.Close)
	overLoopback(t, mirror, elsewhere)
	cat := besideCatalog(t, mirror.URL+"/c/aiios-plugins.md?"+queryMarker)
	body, err := cat.FetchBeside(context.Background(), "status.json", 1<<10)
	if err != nil || string(body) != "list" {
		t.Fatalf("the redirected fetch: %q, %v", body, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(mirrorAsked, queryMarker) {
		t.Fatalf("the mirror was not sent the configured query: %q", mirrorAsked)
	}
	if onward == nil {
		t.Fatal("the redirect was not followed")
	}
	for k, vs := range onward {
		for _, v := range vs {
			if strings.Contains(v, queryMarker) {
				t.Fatalf("the redirected request carries the mirror's query in its %s header", k)
			}
		}
	}
}

func TestAFailedFetchBesideTheCatalogSaysNoQuery(t *testing.T) {
	gone := httptest.NewTLSServer(http.NotFoundHandler())
	address := gone.URL
	overLoopback(t, gone)
	gone.Close()
	cat := besideCatalog(t, address+"/c/aiios-plugins.md?"+queryMarker)
	_, err := cat.FetchBeside(context.Background(), "status.json", 1<<10)
	if err == nil {
		t.Fatal("a failed fetch was not said")
	}
	if strings.Contains(err.Error(), queryMarker) {
		t.Fatalf("the error carries the mirror's query: %v", err)
	}
	if !strings.Contains(err.Error(), address) {
		t.Fatalf("the error does not name where the fetch went (%s): %v", address, err)
	}
	var ue *neturl.Error
	if !errors.As(err, &ue) {
		t.Fatalf("the cause is no longer known by its type: %v", err)
	}
}
