package plugincatalog

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt/packagetest"
)

func TestACatalogAddressWithAQueryIsAskedForByPath(t *testing.T) {
	const query = "k=1&k=2&e=a%2Fb&s=/x/y.md"
	var mu sync.Mutex
	var asked []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked = append(asked, r.URL.EscapedPath()+"?"+r.URL.RawQuery)
		mu.Unlock()
		_, _ = io.WriteString(w, "an index")
	}))
	t.Cleanup(srv.Close)
	plat, err := packagetest.NewRole("url-query-test", packagetest.KeyTypePlatformRelease)
	if err != nil {
		t.Fatal(err)
	}
	raw := srv.URL + "/c%20d/mine.md?" + query
	var cat Catalog
	cat.Open("", "", plat.Env, func() string { return raw })
	cat.fetch = func(ctx context.Context, u string, _ int64) ([]byte, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		resp, err := srv.Client().Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		return io.ReadAll(resp.Body)
	}
	_ = cat.Refresh(context.Background())
	_, _ = cat.FetchLine(context.Background(), "0.9")
	_, _ = cat.FetchBeside(context.Background(), "status.json", 1<<10)
	want := []string{
		"/c%20d/mine.md?" + query,
		"/c%20d/mine.md.sig?" + query,
		"/c%20d/aiios-plugins-0.9.md?" + query,
		"/c%20d/aiios-plugins-0.9.md.sig?" + query,
		"/c%20d/mine.md.status.json?" + query,
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(asked, "\n") != strings.Join(want, "\n") {
		t.Fatalf("the requests asked for\n%s\nwant\n%s", strings.Join(asked, "\n"), strings.Join(want, "\n"))
	}
}

func TestTheCatalogAddressRule(t *testing.T) {
	for _, c := range []struct {
		raw, want string
	}{
		{"", ""},
		{"https://catalog.example.test/aiios-plugins.md", ""},
		{"https://catalog.example.test/c%20d/mine.md?k=1&k=2&s=/x", ""},
		{"http://catalog.example.test/MARK.md", "must be an https URL, or empty for the platform's own catalog"},
		{"https://catalog.example.test/c.md#MARK", "must not hold a #fragment, which a server is never sent"},
		{"https://catalog.example.test/c.md#", "must not hold a #fragment, which a server is never sent"},
		{"https://catalog.example.test/%zzMARK.md", "must be an https URL, or empty for the platform's own catalog"},
		{"https://:443/MARK.md", "must be an https URL, or empty for the platform's own catalog"},
	} {
		err := CheckURL(c.raw)
		got := ""
		if err != nil {
			got = err.Error()
		}
		if got != c.want {
			t.Errorf("%q: got %q, want %q", c.raw, got, c.want)
		}
		if strings.Contains(got, "MARK") {
			t.Errorf("%q: the refusal says the value: %q", c.raw, got)
		}
	}
}

func TestAnAddressThatFailsTheRuleIsNeverRequested(t *testing.T) {
	plat, err := packagetest.NewRole("url-query-test", packagetest.KeyTypePlatformRelease)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ raw, reason string }{
		{"https://127.0.0.2:8443/c.md#MARKFRAG", "plugins.catalog_url must not hold a #fragment, which a server is never sent; nothing was fetched from it"},
		{"http://127.0.0.2:8443/MARKPATH/c.md", "plugins.catalog_url must be an https URL, or empty for the platform's own catalog; nothing was fetched from it"},
		{"https://:443/MARKPATH/c.md", "plugins.catalog_url must be an https URL, or empty for the platform's own catalog; nothing was fetched from it"},
	} {
		logs := logsink.CaptureForTest(t)
		var cat Catalog
		cat.Open("", "", plat.Env, func() string { return c.raw })
		calls := 0
		cat.fetch = func(context.Context, string, int64) ([]byte, error) {
			calls++
			return []byte("an index"), nil
		}
		refresh := cat.Refresh(context.Background())
		_, problem := cat.State()
		_, line := cat.FetchLine(context.Background(), "0.9")
		_, beside := cat.FetchBeside(context.Background(), "status.json", 1<<10)
		if calls != 0 {
			t.Fatalf("%s: the catalog fetched %d time(s) from an address that fails the rule", c.reason, calls)
		}
		for what, got := range map[string]string{"the refresh": errText(refresh), "the Plugins page's problem": problem,
			"an offered line's fetch": errText(line), "the fetch beside": errText(beside)} {
			if got != c.reason {
				t.Errorf("%s says %q, want %q", what, got, c.reason)
			}
		}
		if !logs.Contains(c.reason) || logs.Contains("MARK") {
			t.Errorf("the warning record does not give the reason, or says the value:\n%s", logs.String())
		}
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestEachFetchAsksForTheAddressItChecked(t *testing.T) {
	plat, err := packagetest.NewRole("url-query-test", packagetest.KeyTypePlatformRelease)
	if err != nil {
		t.Fatal(err)
	}
	for name, op := range map[string]func(*Catalog){
		"the current line's refresh": func(c *Catalog) { _ = c.Refresh(context.Background()) },
		"an offered line's fetch":    func(c *Catalog) { _, _ = c.FetchLine(context.Background(), "0.9") },
		"a file beside the catalog":  func(c *Catalog) { _, _ = c.FetchBeside(context.Background(), "status.json", 1<<10) },
	} {
		reads := 0
		var cat Catalog
		cat.Open("", "", plat.Env, func() string {
			reads++
			if reads == 1 {
				return "https://127.0.0.2:8443/first/mine.md"
			}
			return "https://127.0.0.2:8443/MARKSECOND/mine.md#MARKSECOND"
		})
		var asked []string
		cat.fetch = func(_ context.Context, u string, _ int64) ([]byte, error) {
			asked = append(asked, u)
			return []byte("an index"), nil
		}
		op(&cat)
		if len(asked) == 0 {
			t.Errorf("%s asked for nothing", name)
		}
		for _, u := range asked {
			if !strings.HasPrefix(u, "https://127.0.0.2:8443/first/") {
				t.Errorf("%s asked for %s, which it did not check", name, u)
			}
		}
	}
}
