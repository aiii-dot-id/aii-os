package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	configdir "github.com/aiii-dot-id/aii-os/config"
	"github.com/aiii-dot-id/aii-os/internal/agentmemory"
	"github.com/aiii-dot-id/aii-os/internal/firewall"
	"github.com/aiii-dot-id/aii-os/internal/plugincatalog"
	"github.com/aiii-dot-id/aii-os/internal/publicname"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestMain(m *testing.M) {

	configdir.Config = withoutHostedWitness(configdir.Config)

	vulkanProbe = func() (string, []string, error) { return "", nil, errors.New("a test binary is not the Vulkan probe") }

	runsAsRoot = func() bool { return false }

	modalityGuard = func(context.Context, string) error { return firewall.ErrEgressBlocked }
	selectedModelDiscovery = func(*App, context.Context, providerEntry, string) ([]string, map[string]modelMeta, error) {
		return nil, nil, errors.New("native capability discovery is offline in test boot fixtures")
	}

	root, owner := os.Getenv(machineRootEnv), false
	if root == "" {
		var err error
		if root, err = os.MkdirTemp("", "aii-app-test-machine"); err != nil {
			fmt.Fprintln(os.Stderr, "the test binary's machine directory:", err)
			os.Exit(1)
		}
		owner = true
		os.Setenv(machineRootEnv, root)
	}
	machineDir, err := os.MkdirTemp(root, "machine")
	if err != nil {
		fmt.Fprintln(os.Stderr, "the test binary's machine directory:", err)
		os.Exit(1)
	}
	accountMachineDir = func() (string, error) { return machineDir, nil }
	accountRelaunch = func() func() error { return nil }

	publicname.PrepareOffByDefaultForTest()

	otherAgentStores = func() []agentmemory.Store { return nil }

	plugincatalog.DefaultCatalogURL = offlineCatalogURL

	catalogAsked := refusePublishedCatalog(http.DefaultTransport.(*http.Transport))

	requested := refusePlatformRequests(http.DefaultTransport.(*http.Transport))
	asked := watchPlatformDials()
	platformDials = asked
	code := m.Run()
	if owner {
		os.RemoveAll(root)
	} else {
		os.RemoveAll(machineDir)
	}

	if n := catalogAsked(); n > 0 {
		fmt.Fprintf(os.Stderr, "FAIL: this test binary asked the published catalog's host %d time(s), refused here. A test of the catalog names a catalog_url of its own. The first was said above when it happened.\n", n)
		if code == 0 {
			code = 1
		}
	}
	if n, _ := asked(); n+requested() > 0 {
		fmt.Fprintf(os.Stderr, "FAIL: this test binary asked for %d connection(s) to the platform's own servers or the hosted witness, refused here. A test that boots an app names genesistest.Ring5Server as its firewall_url and is on no witness or a witnesstest one (safebootConfig does); only the test seam asks the platform, and no test asks the hosted witness. The first was said above when it happened.\n", n+requested())
		if code == 0 {
			code = 1
		}
	}
	os.Exit(code)
}

func withoutHostedWitness(shipped []byte) []byte {
	hosted := []byte(`"url": "https://witness.aiii.id"`)
	if bytes.Count(shipped, hosted) != 1 {
		panic("the shipped config no longer names the hosted witness as this expects")
	}
	return bytes.Replace(shipped, hosted, []byte(`"url": ""`), 1)
}

func TestADefaultConfigInATestIsOnNoWitness(t *testing.T) {
	if got := defaultConfig().Witness.URL; got != "" {
		t.Errorf("a test's defaultConfig is on the witness %q", got)
	}
	shipped, err := ReadConfig(filepath.Join("..", "..", "config", "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if shipped.Witness.URL != "https://witness.aiii.id" {
		t.Errorf("the shipped file names %q", shipped.Witness.URL)
	}
}

const offlineCatalogURL = "https://127.0.0.1:1/aiios-plugins-test.md"

func TestNoTestAppFetchesThePublishedCatalog(t *testing.T) {
	u, err := url.Parse(plugincatalog.DefaultCatalogURL)
	if err != nil {
		t.Fatal(err)
	}
	if ip := net.ParseIP(u.Hostname()); ip == nil || !ip.IsLoopback() {
		t.Fatalf("a test app with no catalog_url fetches %s", plugincatalog.DefaultCatalogURL)
	}
	if err := firewall.FetchGuard(t.Context(), plugincatalog.DefaultCatalogURL); !errors.Is(err, firewall.ErrEgressBlocked) {
		t.Fatalf("the fetch guard lets %s through (%v)", plugincatalog.DefaultCatalogURL, err)
	}
}

const publishedCatalogHost = "raw.githubusercontent.com"

var errPublishedCatalog = errors.New("a test asked the published catalog's host")

const catalogControlHeader = "X-Aii-Test-Catalog-Control"

var catalogControlRefusals atomic.Int64

func refusePublishedCatalog(tr *http.Transport) func() int64 {
	var n atomic.Int64
	var first sync.Once
	prev := tr.Proxy
	tr.Proxy = func(r *http.Request) (*url.URL, error) {

		if !strings.EqualFold(strings.TrimSuffix(r.URL.Hostname(), "."), publishedCatalogHost) {
			if prev == nil {
				return nil, nil
			}
			return prev(r)
		}
		if r.Header.Get(catalogControlHeader) == "1" {
			catalogControlRefusals.Add(1)
		} else {
			n.Add(1)
			first.Do(func() { fmt.Fprintln(os.Stderr, "A REFUSED REQUEST: "+r.URL.String()) })
		}
		return nil, errPublishedCatalog
	}
	return n.Load
}

func TestARequestToThePublishedCatalogIsRefusedBeforeItConnects(t *testing.T) {
	for _, host := range []string{publishedCatalogHost, publishedCatalogHost + "."} {
		before := catalogControlRefusals.Load()
		client := firewall.GuardedClient(0, func(context.Context, string) error { return nil }, nil)
		tr, ok := client.Transport.(*http.Transport)
		if !ok {
			t.Fatalf("the guarded client's transport is %T, not a clone of the default", client.Transport)
		}
		tr.DialContext = func(context.Context, string, string) (net.Conn, error) {
			return nil, errors.New("the control dials nothing")
		}
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://"+host+"/aiii-dot-id/plugin-catalog/main/aiios-plugins-0.2.md", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set(catalogControlHeader, "1")
		resp, err := client.Do(req)
		if resp != nil {
			resp.Body.Close()
		}
		if !errors.Is(err, errPublishedCatalog) {
			t.Fatalf("a request to %s was not refused here: %v", host, err)
		}
		if got := catalogControlRefusals.Load(); got != before+1 {
			t.Fatalf("the refusal of %s was not counted: %d, want %d", host, got, before+1)
		}
	}
}

const machineRootEnv = "AII_APP_TEST_MACHINE_ROOT"

var platformServers = map[string]bool{"genesis.aiii.id": true, "firewall.aiii.id": true, "bootstrap.aiii.id": true, "witness.aiii.id": true}

func watchPlatformDials() func() (int64, string) {
	return watchDials(http.DefaultTransport.(*http.Transport), platformServers, func(first string) {
		fmt.Fprintln(os.Stderr, "A REFUSED DIAL: "+first)
	})
}

var platformDials func() (int64, string)

type platformControl struct{}

var platformControlRefusals atomic.Int64

func refusePlatformRequests(tr *http.Transport) func() int64 {
	var n atomic.Int64
	var first sync.Once
	prev := tr.Proxy
	tr.Proxy = func(r *http.Request) (*url.URL, error) {
		host := strings.ToLower(strings.TrimSuffix(r.URL.Hostname(), "."))
		if !platformServers[host] {
			if prev == nil {
				return nil, nil
			}
			return prev(r)
		}
		if r.Context().Value(platformControl{}) != nil {
			platformControlRefusals.Add(1)
		} else {
			n.Add(1)
			first.Do(func() { fmt.Fprintln(os.Stderr, "A REFUSED DIAL: "+dialSeen(r.URL.Host)) })
		}
		return nil, errPlatformDial
	}
	return n.Load
}

var errPlatformDial = errors.New("this test binary does not dial the platform's servers")

func watchDials(tr *http.Transport, servers map[string]bool, say func(first string)) func() (int64, string) {
	var mu sync.Mutex
	var n int64
	var first string
	dial := tr.DialContext
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if host, _, err := net.SplitHostPort(addr); err == nil && servers[host] {
			mu.Lock()
			defer mu.Unlock()
			if n++; n == 1 {
				first = dialSeen(addr)
				say(first)
			}
			return nil, errPlatformDial
		}
		return dial(ctx, network, addr)
	}
	return func() (int64, string) {
		mu.Lock()
		defer mu.Unlock()
		return n, first
	}
}

var testOnAStack = regexp.MustCompile(`internal/app\.(Test[A-Za-z0-9_]+)`)

func dialSeen(addr string) string {
	buf := make([]byte, 16<<20)
	stacks := string(buf[:runtime.Stack(buf, true)])
	var tests []string
	for _, m := range testOnAStack.FindAllStringSubmatch(stacks, -1) {
		if m[1] != "TestMain" && !slices.Contains(tests, m[1]) {
			tests = append(tests, m[1])
		}
	}
	return fmt.Sprintf("%s, with these tests on a stack: %s. Every goroutine at that dial:\n%s", addr, strings.Join(tests, ", "), stacks)
}

func TestThePlatformGuardRefusesAndNamesWhatDialled(t *testing.T) {
	var reached atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached.Add(1) }))
	defer srv.Close()
	host, _, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	tr := &http.Transport{}
	defer tr.CloseIdleConnections()
	var said string
	asked := watchDials(tr, map[string]bool{host: true}, func(first string) { said = first })
	if n, first := asked(); n != 0 || first != "" {
		t.Fatalf("before any dial the guard reads %d %q", n, first)
	}
	if _, err := (&http.Client{Transport: tr}).Get(srv.URL); !errors.Is(err, errPlatformDial) {
		t.Errorf("the dial was not refused: %v", err)
	}
	if got := reached.Load(); got != 0 {
		t.Errorf("the server was reached %d times", got)
	}
	n, first := asked()
	if n != 1 {
		t.Fatalf("the guard counted %d dials", n)
	}
	if said != first {
		t.Errorf("what the guard said as it happened is not what it kept: %q", said)
	}
	for _, want := range []string{srv.Listener.Addr().String(), "with these tests on a stack: TestThePlatformGuardRefusesAndNamesWhatDialled.", "net/http.(*Client).Get", "net/http.(*Transport).dial"} {
		if !strings.Contains(first, want) {
			t.Errorf("the guard does not say %q in:\n%s", want, first)
		}
	}
}

func TestARefusedDialIsSaidBesideAFailingTest(t *testing.T) {
	if mode := os.Getenv(dialChildEnv); mode != "" {
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		defer srv.Close()
		host, _, _ := net.SplitHostPort(srv.Listener.Addr().String())
		if strings.Contains(mode, "dial") {
			platformServers[host] = true
			if _, err := http.Get(srv.URL); !errors.Is(err, errPlatformDial) {
				t.Errorf("the dial was not refused: %v", err)
			}
		}
		if strings.Contains(mode, "fail") {
			t.Error("this test fails on its own")
		}
		return
	}
	for _, c := range []struct {
		mode        string
		wantDial    bool
		wantOwnFail bool
	}{{"dial", true, false}, {"fail", false, true}, {"dial and fail", true, true}} {
		cmd := exec.Command(os.Args[0], "-test.run", "^TestARefusedDialIsSaidBesideAFailingTest$", "-test.count=1")
		cmd.Env = append(os.Environ(), dialChildEnv+"="+c.mode)
		out, err := cmd.CombinedOutput()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			t.Errorf("%s: the binary ended %v, want exit 1:\n%s", c.mode, err, out)
		}
		said := strings.Contains(string(out), "A REFUSED DIAL: ") && strings.Contains(string(out), "TestARefusedDialIsSaidBesideAFailingTest.")
		counted := strings.Contains(string(out), "FAIL: this test binary asked for 1 connection(s)")
		if said != c.wantDial || counted != c.wantDial {
			t.Errorf("%s: said=%v counted=%v, want %v:\n%s", c.mode, said, counted, c.wantDial, out)
		}
		if own := strings.Contains(string(out), "this test fails on its own"); own != c.wantOwnFail {
			t.Errorf("%s: its own failure shown=%v, want %v:\n%s", c.mode, own, c.wantOwnFail, out)
		}
	}
}

const dialChildEnv = "AII_APP_TEST_DIAL_CHILD"
