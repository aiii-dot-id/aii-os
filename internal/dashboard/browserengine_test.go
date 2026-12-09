package dashboard

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
	"github.com/aiii-dot-id/aii-os/internal/browsertest"
)

/*
Cross-engine browser harness.

WHY THIS EXISTS. The first browser test drove Chrome with --dump-dom and
scraped the printed DOM for a marker. That works, and it can only ever
test one engine: --dump-dom is a Chrome flag. Firefox has no equivalent,
so "also run it on Firefox" is not a matter of adding a binary name — the
RESULT CHANNEL itself was Chrome-specific.

So the result channel moves into the page. The page runs its assertions
and POSTs "OK" or "FAIL: ..." back to the test server; the harness waits
on that. The only browser capability required is fetch(), which every
engine in scope has had for years. That makes the harness engine-agnostic
by construction rather than by a per-browser special case, and it is why
adding Safari later is a table entry and not a rewrite.

WHAT IS AND IS NOT COVERED HERE. Engines, not brands:

  Blink   Chrome, Edge, Opera, Brave, and every Electron shell
  Gecko   Firefox, Firefox ESR
  WebKit  Safari (macOS, and EVERY iOS browser including iOS Chrome)

Edge IS Blink. Running Chrome covers Edge's engine; what it does not cover
is Edge's chrome-level behaviour, which is not what these tests assert.
The harness still probes for an Edge binary and will use it when present.

WEBKIT RUNS WHERE PLAYWRIGHT'S WEBKIT BUILD IS INSTALLED. Safari cannot be
started headless with a URL, and does not exist for Linux, so WebKit is
driven through Playwright's build of it: the engine webkit-playwright,
found by browsertest when AII_PLAYWRIGHT_DIR names a folder holding
node_modules/playwright-core and its WebKit build (about 300 MB, for the
iPhone shell's engine). A host without it skips the engine, named, as it
does any missing browser, and TestBrowserEngineCoverage says WebKit was
not run.

To install it, with node 26 or later, in a folder of its own on a disk with
the room (on the Mac, the external drive):

    npm install playwright-core@1.64.1
    PLAYWRIGHT_BROWSERS_PATH=./browsers npx playwright-core install webkit

then run the tests with AII_PLAYWRIGHT_DIR set to that folder, and
AII_BROWSER_ENGINES=webkit-playwright for WebKit alone.
*/

type browserEngine struct {
	name string

	args func(profileDir, url string) []string

	sizeArgs func(w, h int) []string

	prepare func(profileDir string) error

	home func(dir string) []string

	term bool

	singleton bool
	channel   func(cmd *exec.Cmd, output string) (connect func(exited <-chan struct{}, running func() bool) (sizeHolder, error), release func(), err error)
	opens     bool

	netLog                  func(path string) []string
	onFirstExitWhileRunning func(running func() bool)
	beforeSettledCheck      func()
	checkRunningOverride    func() (bool, error)
	groupPollInterval       time.Duration
	settledCh               <-chan time.Time
}

var browserEngines = []browserEngine{
	{
		name: "blink-chrome",
		args: func(profileDir, url string) []string {
			return []string{
				"--headless=new", "--no-sandbox", "--disable-gpu",
				"--no-first-run", "--no-default-browser-check",
				"--disable-extensions", "--disable-background-networking",

				"--force-prefers-reduced-motion",
				"--user-data-dir=" + profileDir, url,
			}
		},
		sizeArgs: func(w, h int) []string {
			return []string{fmt.Sprintf("--window-size=%d,%d", w, h)}
		},
		channel:   devtoolsPort,
		opens:     true,
		netLog:    chromiumNetLog,
		singleton: true,
	},
	{
		name: "blink-edge",
		args: func(profileDir, url string) []string {
			return []string{
				"--headless=new", "--no-sandbox", "--disable-gpu",
				"--no-first-run", "--no-default-browser-check",
				"--force-prefers-reduced-motion",
				"--user-data-dir=" + profileDir, url,
			}
		},
		sizeArgs: func(w, h int) []string {
			return []string{fmt.Sprintf("--window-size=%d,%d", w, h)}
		},
		channel:   devtoolsPort,
		opens:     true,
		netLog:    chromiumNetLog,
		singleton: true,
	},
	{
		name: "gecko-firefox",
		args: func(profileDir, url string) []string {

			return []string{"--headless", "-no-remote", "-profile", profileDir, url}
		},
		sizeArgs: func(w, h int) []string {
			return []string{"-width", strconv.Itoa(w), "-height", strconv.Itoa(h)}
		},
		channel: webDriverBiDi,
		opens:   true,
		prepare: func(profileDir string) error {

			prefs := strings.Join([]string{
				`user_pref("browser.shell.checkDefaultBrowser", false);`,
				`user_pref("browser.startup.homepage_override.mstone", "ignore");`,
				`user_pref("toolkit.telemetry.reportingpolicy.firstRun", false);`,
				`user_pref("datareporting.policy.firstRunURL", "");`,
				`user_pref("browser.aboutwelcome.enabled", false);`,
				`user_pref("network.dns.offline-localhost", false);`,

				`user_pref("ui.prefersReducedMotion", 1);`,
			}, "\n")
			return os.WriteFile(filepath.Join(profileDir, "user.js"), []byte(prefs), 0o644)
		},

		home: func(dir string) []string {
			return []string{
				"HOME=" + dir,
				"CFFIXED_USER_HOME=" + dir,
				"XDG_CONFIG_HOME=" + filepath.Join(dir, ".config"),
				"XDG_CACHE_HOME=" + filepath.Join(dir, ".cache"),
				"XDG_DATA_HOME=" + filepath.Join(dir, ".local", "share"),
				"XDG_STATE_HOME=" + filepath.Join(dir, ".local", "state"),
				"TMPDIR=" + filepath.Join(dir, "tmp"),
			}
		},
	},
	{

		name: "webkit-playwright",
		args: func(profileDir, url string) []string {
			return []string{"--profile", profileDir, url}
		},
		sizeArgs: func(w, h int) []string {
			return []string{"--size", fmt.Sprintf("%dx%d", w, h)}
		},
		channel: playwrightSays,

		term: true,

		home: func(dir string) []string {
			return []string{
				"HOME=" + dir,
				"CFFIXED_USER_HOME=" + dir,
				"XDG_CONFIG_HOME=" + filepath.Join(dir, ".config"),
				"XDG_CACHE_HOME=" + filepath.Join(dir, ".cache"),
				"XDG_DATA_HOME=" + filepath.Join(dir, ".local", "share"),
				"XDG_STATE_HOME=" + filepath.Join(dir, ".local", "state"),
				"TMPDIR=" + filepath.Join(dir, "tmp"),
			}
		},
	},
}

type resolvedEngine struct {
	engine browserEngine
	path   string
}

func resolveEnginesOrErr(rawEnv string, find func(string) (string, []string)) ([]resolvedEngine, error) {
	named := browsertest.ParseEngines(rawEnv)
	if len(named) == 0 {
		var found []resolvedEngine
		for _, candidate := range browserEngines {
			if resolved, _ := find(candidate.name); resolved != "" {
				found = append(found, resolvedEngine{engine: candidate, path: resolved})
			}
		}
		return found, nil
	}

	byName := make(map[string]browserEngine, len(browserEngines))
	knownNames := make([]string, 0, len(browserEngines))
	for _, candidate := range browserEngines {
		byName[candidate.name] = candidate
		knownNames = append(knownNames, candidate.name)
	}

	resolvedByName := make(map[string]string, len(named))
	var problems []string
	for _, name := range named {
		candidate, ok := byName[name]
		if !ok {
			problems = append(problems, fmt.Sprintf("%s: unknown browser engine (known: %s)", name, strings.Join(knownNames, ", ")))
			continue
		}
		resolved, looked := find(candidate.name)
		if resolved == "" {
			reason := strings.TrimSpace(strings.Join(looked, ", "))
			if reason == "" {
				reason = "resolver returned no search locations"
			}
			problems = append(problems, fmt.Sprintf("%s: did not resolve (%s)", candidate.name, reason))
			continue
		}
		resolvedByName[candidate.name] = resolved
	}
	if len(problems) > 0 {
		return nil, fmt.Errorf("AII_BROWSER_ENGINES=%q: named browser engine did not resolve: %s", rawEnv, strings.Join(problems, "; "))
	}

	var found []resolvedEngine
	for _, candidate := range browserEngines {
		if resolved, ok := resolvedByName[candidate.name]; ok {
			found = append(found, resolvedEngine{engine: candidate, path: resolved})
		}
	}
	return found, nil
}

func resolveEnginesWith(t testing.TB, rawEnv string, find func(string) (string, []string)) []resolvedEngine {
	t.Helper()
	engines, err := resolveEnginesOrErr(rawEnv, find)
	if err != nil {
		t.Fatalf("%v", err)
	}
	return engines
}

func resolveEngines(t testing.TB) []resolvedEngine {
	t.Helper()
	return resolveEnginesWith(t, os.Getenv("AII_BROWSER_ENGINES"), browsertest.Find)
}

func skipWithoutEngines(t testing.TB) {
	t.Helper()
	var where []string
	for _, e := range browserEngines {
		_, looked := browsertest.Find(e.name)
		where = append(where, e.name+": "+browsertest.Looked(e.name, looked))
	}
	t.Skip("no browser engine available; looked for " + strings.Join(where, "; "))
}

const harnessJS = `
let reported = false;
const __rigFetch = fetch; // bound at load: no test clobber of window.fetch can break the report channel
export function report(text) {
  if (reported) return;
  reported = true;
  try {
    __rigFetch('/__result', { method: 'POST', body: text, keepalive: true }).catch(() => {
      if (navigator.sendBeacon) navigator.sendBeacon('/__result', text);
    });
  } catch (e) {
    try { if (navigator.sendBeacon) navigator.sendBeacon('/__result', text); } catch (e2) {}
  }
}
export function assert(ok, message) { if (!ok) throw new Error(message); }
const failure = (e) => 'FAIL: ' + ((e && e.message) || String(e));
// run reports OK only when the body has FINISHED without throwing. A body
// that returns a promise is awaited: the earlier shape called body(),
// reported OK at once, and a later rejection was dropped because a report
// had already been sent — so an async page could not fail, whatever it
// should have caught). assert is also handed to the body, so pages may
// take it as a parameter or import it; both are the same function.
//
// The body runs once the page's stylesheets have loaded. A module can run
// before a stylesheet the page links has arrived (measured on Linux's WebKit,
// not applied answers every layout question wrongly. With none pending the
// body runs at once, as it always did; a sheet that never loads is waited
// for only until the deadline, and then the body runs and says what it sees.
export function run(body) {
  const go = () => {
    let r;
    try { r = body(assert); } catch (e) { report(failure(e)); return; }
    if (r && typeof r.then === 'function') { r.then(() => report('OK'), (e) => report(failure(e))); }
    else report('OK');
  };
  const loading = () => [...document.querySelectorAll('link[rel="stylesheet"]')].some(l => !l.sheet);
  if (!loading()) return go();
  until(() => !loading()).then(go);
}
// until waits for a CONDITION, with a deadline — never for a duration.
//
// A fixed delay is a guess about a machine. It holds on a quiet desktop and
// breaks in the gate, where the race suite, two engines and the packaging
// build run at once: the same page then needs more time than the number
// somebody typed, and the assertion fires before the act it is about has
// happened. That is the whole of the browser flakiness this rig has
// is what every browser-testing framework fixed by waiting on state instead
// of on the clock: Playwright's web-first assertions and expect.poll,
// Selenium's explicit waits. Their linters ban the sleep outright
// (playwright/no-wait-for-timeout, ui-testing/no-hard-wait); ours is
// TestBrowserPagesWaitForConditionsNotDurations.
//
// IT RESOLVES AT THE DEADLINE INSTEAD OF REJECTING, deliberately: the
// caller's own assertion then runs against what is really there and fails
// in the page's own words ("a pasted link did not perform the select...")
// rather than in the waiter's. A real defect reads exactly as it did
// before; only the false failure goes away.
//
// THE DEADLINE IS THE PAGE'S OWN RUNNING TIME, NOT THE CLOCK'S. In the gate a
// page's whole event loop froze for about three seconds while several Firefox
// instances started on a loaded host: no timer and no fetch callback ran, and
// the rows it was waiting for were drawn on its first turn after the freeze, at
// 3.2 s, past a 3 s deadline that had run out while the page could do nothing
// poll therefore counts at most 100 ms, however long the gap before it: time
// the page could not run is not time it was given. The time excused that way is
// running long tasks of its own, with the condition never coming, still reaches
// the caller's assertion within about four times its deadline, well inside the
// harness's budget for the whole page. The freeze measured in the gate, three
// seconds in a three-second wait, is within the nine seconds that allows.
export function until(cond, ms) {
  const budget = ms || 5000;
  let used = 0, excused = 0, last = performance.now();
  return new Promise(resolve => {
    const tick = () => {
      const now = performance.now(), gap = now - last;
      used += Math.min(gap, 100);
      excused += gap - Math.min(gap, 100);
      last = now;
      if (cond() || used > budget || excused > 3 * budget) return resolve();
      setTimeout(tick, 15);
    };
    tick();
  });
}
// when is until for a page written in callbacks rather than await.
export function when(cond, then, ms) { until(cond, ms).then(then); }
window.addEventListener('error', ev => report('FAIL: uncaught ' + ((ev.error && ev.error.message) || ev.message)));
window.addEventListener('unhandledrejection', ev => report('FAIL: rejected ' + String(ev.reason)));
`

func runPageInEngines(t *testing.T, page string, modules map[string][]byte) {
	t.Helper()
	runPageInEnginesWithHeaders(t, page, modules, nil)
}

func runPageInEnginesAtHost(t *testing.T, host, page string, modules map[string][]byte) {
	t.Helper()
	engines := resolveEngines(t)
	if len(engines) == 0 {
		skipWithoutEngines(t)
	}
	for _, found := range engines {
		found := found
		t.Run(found.engine.name, func(t *testing.T) {
			runPageInOneEngineAtHost(t, found.engine, found.path, host, page, modules, nil, 0, 0, 0)
		})
	}
}

func withEngineHTTPProxy(base browserEngine, proxyHost string, proxyPort int) browserEngine {
	out := base
	proxyAddr := net.JoinHostPort(proxyHost, strconv.Itoa(proxyPort))
	proxyURL := "http://" + proxyAddr
	switch base.name {
	case "blink-chrome", "blink-edge":
		baseArgs := base.args
		out.args = func(profileDir, url string) []string {
			return append([]string{"--proxy-server=" + proxyURL}, baseArgs(profileDir, url)...)
		}
	case "gecko-firefox":
		basePrepare := base.prepare
		out.prepare = func(profileDir string) error {
			if basePrepare != nil {
				if err := basePrepare(profileDir); err != nil {
					return err
				}
			}
			f, err := os.OpenFile(filepath.Join(profileDir, "user.js"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
			if err != nil {
				return err
			}
			defer f.Close()
			_, err = fmt.Fprintf(f, "\nuser_pref(\"network.proxy.type\", 1);\nuser_pref(\"network.proxy.http\", %q);\nuser_pref(\"network.proxy.http_port\", %d);\nuser_pref(\"network.proxy.no_proxies_on\", \"\");\n", proxyHost, proxyPort)
			return err
		}
	case "webkit-playwright":
		baseArgs := base.args
		out.args = func(profileDir, url string) []string {
			return append([]string{"--proxy", proxyURL}, baseArgs(profileDir, url)...)
		}
	}
	return out
}

func runPageInEnginesWithHeaders(t *testing.T, page string, modules map[string][]byte, headers map[string]string) {
	t.Helper()

	engines := resolveEngines(t)
	if len(engines) == 0 {
		skipWithoutEngines(t)
	}

	for _, found := range engines {
		found := found
		t.Run(found.engine.name, func(t *testing.T) {
			runPageInOneEngine(t, found.engine, found.path, page, modules, headers, 0, 0, 0)
		})
	}
}

func runPageInOneEngine(t testing.TB, engine browserEngine, path string, page string, modules map[string][]byte, headers map[string]string, w, h int, inertFor time.Duration) {
	t.Helper()
	runPageInOneEngineAtHost(t, engine, path, "", page, modules, headers, w, h, inertFor)
}

func runPageInOneEngineAtHost(t testing.TB, engine browserEngine, path, host, page string, modules map[string][]byte, headers map[string]string, w, h int, inertFor time.Duration) {
	t.Helper()
	first := runPageOnceAtHost(t, engine, path, host, page, modules, headers, w, h, inertFor)
	if first == nil {
		return
	}
	if len(first.required) == 0 {
		t.Fatalf("%s (%s): %s", engine.name, path, first)
	}
	t.Logf("%s (%s): the first attempt was lost to a network change: %s\nIt runs once more in a fresh browser.", engine.name, path, first)
	if second := runPageOnceAtHost(t, engine, path, host, page, modules, headers, w, h, inertFor); second != nil {
		t.Fatalf("%s (%s): the second attempt, in a fresh browser, was lost too: %s", engine.name, path, second)
	}
	t.Logf("%s (%s): the second attempt, in a fresh browser, passed.", engine.name, path)
}

func runPageOnceAtHost(t testing.TB, engine browserEngine, path, host, page string, modules map[string][]byte, headers map[string]string, w, h int, inertFor time.Duration) *lostPage {
	t.Helper()
	results := make(chan string, 4)

	token := rand.Text()
	begin := "/__attempt/" + token

	var served servedLog
	defer func() {
		if t.Failed() {
			t.Logf("%s (%s): the page's server answered:\n%s", engine.name, path, served.String())
		}
	}()
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w := &statusWriter{ResponseWriter: rw, status: http.StatusOK}
		defer served.add(r.Method, r.URL.Path, w)
		if r.URL.Path == begin {
			http.SetCookie(w, &http.Cookie{Name: attemptCookie, Value: token, Path: "/", HttpOnly: true})
			http.Redirect(w, r, "/", http.StatusFound)
			return
		}
		if r.URL.Path == "/__result" {
			if c, err := r.Cookie(attemptCookie); err != nil || c.Value != token {
				w.WriteHeader(http.StatusForbidden)
				return
			}

			body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
			select {
			case results <- string(body):
			default:
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.URL.Path == "/__harness.js" {
			w.Header().Set("Content-Type", "text/javascript")
			fmt.Fprint(w, harnessJS)
			return
		}

		module, ok := modules[r.URL.Path+"?"+r.URL.RawQuery]
		if !ok || r.URL.RawQuery == "" {
			module, ok = modules[r.URL.Path]
		}
		if ok {
			w.Header().Set("Content-Type", "text/javascript")
			if strings.HasSuffix(r.URL.Path, ".css") {
				w.Header().Set("Content-Type", "text/css")
			}
			w.Write(module)
			return
		}

		if strings.HasSuffix(r.URL.Path, ".js") {
			if real, err := staticFS.ReadFile("static" + r.URL.Path); err == nil {
				w.Header().Set("Content-Type", "text/javascript")
				w.Write(real)
				return
			}
		}

		if r.URL.Path == "/tokens/tokens.css" || ((strings.HasPrefix(r.URL.Path, "/components/") || strings.HasPrefix(r.URL.Path, "/views/") || strings.HasPrefix(r.URL.Path, "/shell/")) && strings.HasSuffix(r.URL.Path, ".css")) {
			if real, err := staticFS.ReadFile("static" + r.URL.Path); err == nil {
				w.Header().Set("Content-Type", "text/css")
				w.Write(real)
				return
			}
		}
		for k, v := range headers {
			w.Header().Set(k, v)
		}

		if w.Header().Get("Content-Type") == "" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
		}
		fmt.Fprint(w, page)
	}))
	defer server.Close()
	startURL := server.URL + begin
	runEngine := engine
	if host != "" {
		proxyHost, portStr, err := net.SplitHostPort(server.Listener.Addr().String())
		if err != nil {
			t.Fatalf("split listener addr: %v", err)
		}
		port, err := strconv.Atoi(portStr)
		if err != nil {
			t.Fatalf("parse listener port: %v", err)
		}
		runEngine = withEngineHTTPProxy(engine, proxyHost, port)
		startURL = "http://" + net.JoinHostPort(host, portStr) + begin
	}
	lost := runServerOnce(t, runEngine, path, startURL, results, w, h, inertFor)
	if lost != nil {
		lost.served = served.String()
	}
	return lost
}

const attemptCookie = "aii_rig_attempt"

var browserBudget = 180 * time.Second

func runServerInOneEngine(t testing.TB, engine browserEngine, path, startURL string, results <-chan string, w, h int, inertFor time.Duration) {
	t.Helper()
	if lost := runServerOnce(t, engine, path, startURL, results, w, h, inertFor); lost != nil {
		t.Fatalf("%s (%s): %s", engine.name, path, lost)
	}
}

func removeRunDir(t testing.TB, root string, remove func(string) error, lstat func(string) (os.FileInfo, error)) {
	runDirs.Lock()
	runDirs.names = append(runDirs.names, root)
	runDirs.Unlock()
	if err := remove(root); err != nil {
		t.Logf("BROWSER RUN DIRECTORY NOT REMOVED: %s: %v", root, err)
		return
	}
	switch _, err := lstat(root); {
	case err == nil:
		t.Logf("BROWSER RUN DIRECTORY PRESENT WHEN LOOKED FOR AFTER ITS REMOVAL: %s", root)
	case !errors.Is(err, os.ErrNotExist):
		t.Logf("BROWSER RUN DIRECTORY NOT LOOKED FOR AFTER ITS REMOVAL: %s: %v", root, err)
	}
}

var runDirs struct {
	sync.Mutex
	names []string
}

func runDirsLeft(lstat func(string) (os.FileInfo, error)) []string {
	runDirs.Lock()
	defer runDirs.Unlock()
	var out []string
	for _, root := range runDirs.names {
		switch _, err := lstat(root); {
		case err == nil:
			out = append(out, "BROWSER RUN DIRECTORY PRESENT AT THE PACKAGE'S END: "+root)
		case !errors.Is(err, os.ErrNotExist):
			out = append(out, fmt.Sprintf("BROWSER RUN DIRECTORY NOT LOOKED FOR AT THE PACKAGE'S END: %s: %v", root, err))
		}
	}
	return out
}

var browserRootDir string

func runServerOnce(t testing.TB, engine browserEngine, path, startURL string, results <-chan string, w, h int, inertFor time.Duration) *lostPage {
	t.Helper()
	root, err := os.MkdirTemp(browserRootDir, "aii-browser-*")
	if err != nil {
		t.Fatalf("browser dir: %v", err)
	}
	defer removeRunDir(t, root, removeBrowserRunDirAll, os.Lstat)
	profileDir, home := filepath.Join(root, "profile"), filepath.Join(root, "home")
	var ownTemp string
	if engine.singleton {
		var done func()
		ownTemp, done = chromeLaunchTemp(t)
		defer done()
	}
	for _, dir := range []string{profileDir, home} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatalf("browser dir: %v", err)
		}
	}
	if err := prepareBrowserHome(engine, home); err != nil {
		t.Fatalf("browser home: %v", err)
	}

	if engine.prepare != nil {
		if err := engine.prepare(profileDir); err != nil {
			t.Fatalf("profile prepare: %v", err)
		}
	}

	sized := (w > 0 || h > 0) && engine.channel != nil
	launchURL := startURL
	if sized && engine.opens {
		launchURL = "about:blank"
	}
	var netLogPath string
	var netLogArgs []string
	if engine.netLog != nil {
		netLogPath = filepath.Join(root, "net.json")
		netLogArgs = engine.netLog(netLogPath)
	}
	launchArgs := append(netLogArgs, engine.args(profileDir, launchURL)...)
	if w > 0 || h > 0 {
		if engine.sizeArgs == nil {
			t.Skipf("engine %s cannot be sized at launch; the %dx%d page cannot run here", engine.name, w, h)
		}
		launchArgs = append(engine.sizeArgs(w, h), launchArgs...)
	} else if engine.sizeArgs != nil {

		launchArgs = append(engine.sizeArgs(800, 600), launchArgs...)
	}

	cmd := exec.Command(path, launchArgs...)
	cmd.Env = browserLaunchEnv(engine, home, ownTemp, os.Environ())
	outputPath := filepath.Join(root, "output.log")
	output, err := os.Create(outputPath)
	if err != nil {
		t.Fatalf("browser output: %v", err)
	}
	defer func() { _ = output.Close() }()
	cmd.Stdout, cmd.Stderr = output, output
	var connect func(<-chan struct{}, func() bool) (sizeHolder, error)
	if sized {
		var release func()
		if connect, release, err = engine.channel(cmd, outputPath); err != nil {
			t.Fatalf("%s: its channel: %v", engine.name, err)
		}

		defer release()
	}
	browser, err := startBrowserGroup(cmd)
	_ = output.Close()
	if err != nil {
		t.Fatalf("%s failed to start: %v", engine.name, err)
	}
	exited := browser.exited
	browser.term = engine.term
	defer func() {
		if err := browser.stop(); err != nil {
			t.Errorf("%s cleanup: %v", engine.name, err)
		}
		if browser.ended == endedByKill {
			t.Errorf("%s: THE BROWSER DID NOT END WITHIN %s OF SIGTERM: its group was killed, and a browser it started may outlive it", engine.name, browserTermBudget)
		}
	}()

	var holder sizeHolder
	if connect != nil {
		if holder, err = connect(exited, browser.running); err != nil {
			t.Fatalf("%s (%s): its channel: %v\nthe browser said:\n%s", engine.name, path, err, browserSaid(outputPath))
		}
		defer holder.close()
		if engine.opens {
			if err := holder.open(startURL, w, h); err != nil {
				t.Fatalf("%s (%s): the page could not be opened at %dx%d: %v\nthe browser said:\n%s", engine.name, path, w, h, err, browserSaid(outputPath))
			}
		}
	}

	held := func(reported string) {
		if holder == nil {
			return
		}
		if err := heldSize(holder, engine.name, w, h); err != nil {
			t.Fatalf("%s (%s)\nthe page reported: %s", err, path, reported)
		}
	}

	verdict := func(result string) {
		held(result)
		if inertFor > 0 {
			t.Fatalf("%s (%s): a page expected to be INERT reported %q — it ran", engine.name, path, result)
		}

		if measured, ok := strings.CutPrefix(result, "OK\n"); ok {
			t.Logf("%s measured:\n%s", engine.name, measured)
		} else if result != "OK" {
			t.Fatalf("%s (%s): %s\nthe browser said:\n%s", engine.name, path, result, browserSaid(outputPath))
		}
	}

	budget := time.NewTimer(max(browserBudget, inertFor+time.Second))
	defer budget.Stop()
	var settled <-chan time.Time
	if inertFor > 0 {
		if engine.settledCh != nil {
			settled = engine.settledCh
		} else {
			settled = time.After(inertFor)
		}
	}
	failGroupGone := func() {
		select {
		case result := <-results:
			verdict(result)
			return
		default:
		}
		status := "process group empty"
		select {
		case <-exited:
			status = browser.exitStatus()
		case <-time.After(2 * time.Second):
		}
		t.Fatalf("%s (%s) exited (%s) before the page reported; it said:\n%s", engine.name, path, status, browserSaid(outputPath))
	}
	failIfGroupGone := func() bool {
		if browser.running() {
			return false
		}
		failGroupGone()
		return true
	}
	gone := (<-chan struct{})(exited)
	var groupPoll *time.Ticker
	var groupTick <-chan time.Time
	defer func() {
		if groupPoll != nil {
			groupPoll.Stop()
		}
	}()
	for {
		select {
		case result := <-results:
			verdict(result)
			return nil
		case <-settled:
			if engine.beforeSettledCheck != nil {
				engine.beforeSettledCheck()
			}
			select {
			case result := <-results:
				verdict(result)
				return nil
			default:
			}
			checkRunning := browser.checkRunning
			if engine.checkRunningOverride != nil {
				checkRunning = engine.checkRunningOverride
			}
			alive, err := checkRunning()
			if err != nil {
				t.Fatalf("%s (%s): could not verify browser group was still running at inert deadline: %v\nthe browser said:\n%s", engine.name, path, err, browserSaid(outputPath))
			}
			if !alive {
				failGroupGone()
				return nil
			}
			held("nothing, as an inert page should")
			return nil
		case <-gone:
			if failIfGroupGone() {
				return nil
			}
			gone = nil
			interval := engine.groupPollInterval
			if interval <= 0 {
				interval = 50 * time.Millisecond
			}
			groupPoll = time.NewTicker(interval)
			groupTick = groupPoll.C
			if engine.onFirstExitWhileRunning != nil {
				engine.onFirstExitWhileRunning(browser.running)
			}
		case <-groupTick:
			if failIfGroupGone() {
				return nil
			}
		case <-budget.C:
			select {
			case result := <-results:
				verdict(result)
				return nil
			default:
			}
			if inertFor > 0 {
				t.Fatalf("%s (%s): the run's budget ended before its inert window did", engine.name, path)
			}

			procState := "still running"
			select {
			case <-exited:
				procState = "had exited"
			default:
			}
			groupState := "empty"
			if browser.running() {
				groupState = "not empty"
			}
			if required, other := lostToNetworkChange(netLogPath, startURL); len(required)+len(other) > 0 {
				return &lostPage{required: required, other: other, process: procState, group: groupState, files: raiseBrowserFiles(), said: browserSaid(outputPath)}
			}
			t.Fatalf("%s (%s): page never reported a result within the timeout; the browser process %s and its process group was %s; %sthe browser said:\n%s", engine.name, path, procState, groupState, raiseBrowserFiles(), browserSaid(outputPath))
		}
	}
}

type servedLog struct {
	mu    sync.Mutex
	lines []string
	more  int
}

const servedLogMax = 200

func (l *servedLog) add(method, path string, w *statusWriter) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.lines) >= servedLogMax {
		l.more++
		return
	}
	l.lines = append(l.lines, fmt.Sprintf("%s %s %d (%d bytes)", method, path, w.status, w.n))
}

func (l *servedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.lines) == 0 {
		return "(nothing: no request reached it)"
	}
	out := strings.Join(l.lines, "\n")
	if l.more > 0 {
		out += fmt.Sprintf("\n(and %d more)", l.more)
	}
	return out
}

type statusWriter struct {
	http.ResponseWriter
	status, n int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	n, err := w.ResponseWriter.Write(b)
	w.n += n
	return n, err
}

func browserSaid(path string) string {
	out, err := os.ReadFile(path)
	if err != nil {
		return "(its output could not be read: " + err.Error() + ")"
	}
	const tail = 4 << 10
	if len(out) > tail {
		out = out[len(out)-tail:]
	}
	if said := strings.TrimSpace(string(out)); said != "" {
		return said
	}
	return "(nothing)"
}

func prepareBrowserHome(engine browserEngine, home string) error {
	if engine.home != nil {
		for _, dir := range []string{"Downloads", filepath.Join("Library", "Application Support"), "tmp"} {
			if err := os.MkdirAll(filepath.Join(home, dir), 0o700); err != nil {
				return err
			}
		}
	}
	if runtime.GOOS == "windows" {
		return browsertest.PrepareWindowsHome(home)
	}
	return nil
}

func browserEnv(engine browserEngine, home string, parent []string) []string {
	return browserEnvForOS(runtime.GOOS, engine, home, parent)
}

func browserEnvForOS(goos string, engine browserEngine, home string, parent []string) []string {
	env := headlessBrowserEnv(parent)
	var own []string
	if engine.home != nil {
		own = append(own, engine.home(home)...)
	}
	if goos == "windows" {
		own = append(own, browsertest.WindowsHomeEnv(home)...)
	}
	return browsertest.ReplaceEnvCaseInsensitive(env, own)
}

func browserLaunchEnv(engine browserEngine, home, ownTemp string, parent []string) []string {
	return browserLaunchEnvForOS(runtime.GOOS, engine, home, ownTemp, parent)
}

func browserLaunchEnvForOS(goos string, engine browserEngine, home, ownTemp string, parent []string) []string {
	env := append(browserEnvForOS(goos, engine, home, parent), "MOZ_HEADLESS=1", "DBUS_SESSION_BUS_ADDRESS=disabled:")
	if ownTemp == "" {
		return env
	}
	overrides := []string{"TMPDIR=" + ownTemp}
	if goos == "windows" {
		overrides = append(overrides, "TEMP="+ownTemp, "TMP="+ownTemp)
	}
	return browsertest.ReplaceEnvCaseInsensitive(env, overrides)
}

func headlessBrowserEnv(parent []string) []string {
	out := make([]string, 0, len(parent))
	for _, entry := range parent {
		key, _, hasEq := strings.Cut(entry, "=")
		if hasEq && strings.EqualFold(key, "WAYLAND_DISPLAY") {
			continue
		}
		out = append(out, entry)
	}
	return out
}

func TestHeadlessBrowserEnvironmentDoesNotBorrowWayland(t *testing.T) {
	parent := []string{"PATH=/fixture", "WAYLAND_DISPLAY=wayland-0", "AII_RACE_SCOPE_CHAIN=owned", "FONTCONFIG_FILE=/fixture/fonts", "WAYLAND_DISPLAY_EXTRA=keep"}
	got := headlessBrowserEnv(parent)
	if strings.Join(got, "|") != "PATH=/fixture|AII_RACE_SCOPE_CHAIN=owned|FONTCONFIG_FILE=/fixture/fonts|WAYLAND_DISPLAY_EXTRA=keep" {
		t.Fatalf("headless environment leaked the display or lost unrelated settings: %v", got)
	}
	if parent[1] != "WAYLAND_DISPLAY=wayland-0" {
		t.Fatal("changed the parent's environment")
	}
}

func TestTheFirefoxUnderTestKeepsAHomeOfItsOwn(t *testing.T) {
	engine := func(name string) browserEngine {
		for _, e := range browserEngines {
			if e.name == name {
				return e
			}
		}
		t.Fatalf("no engine %s", name)
		return browserEngine{}
	}
	parent := []string{"PATH=/fixture", "HOME=/account", "XDG_CONFIG_HOME=/account/.config", "CFFIXED_USER_HOME=/account", "TMPDIR=/account/tmp", "LANG=C.UTF-8"}
	home := filepath.Join(t.TempDir(), "run-home")
	sep := string(filepath.Separator)

	got := browserEnvForOS("linux", engine("gecko-firefox"), home, parent)
	set := map[string]string{}
	for _, entry := range got {
		key, value, _ := strings.Cut(entry, "=")
		if _, twice := set[key]; twice {
			t.Fatalf("%s is set twice: %v", key, got)
		}
		set[key] = value
	}
	for _, key := range []string{"HOME", "CFFIXED_USER_HOME", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "TMPDIR"} {
		if v := set[key]; v != home && !strings.HasPrefix(v, home+sep) {
			t.Errorf("Firefox's %s is %q, not beneath its own home %s", key, v, home)
		}
	}
	if set["PATH"] != "/fixture" || set["LANG"] != "C.UTF-8" {
		t.Errorf("the home took unrelated settings with it: %v", got)
	}
	if chrome := browserEnvForOS("linux", engine("blink-chrome"), home, parent); strings.Join(chrome, "|") != strings.Join(parent, "|") {
		t.Errorf("Chrome's Unix environment changed: %v", chrome)
	}
}

func TestBrowserEnvIsolatesWindowsProfileAndMatchesKeysCaseInsensitively(t *testing.T) {
	parent := []string{
		"Path=C:\\Windows\\System32",
		"UserProfile=C:\\Users\\account",
		"USERPROFILE=C:\\Users\\duplicate",
		"AppData=C:\\Users\\account\\AppData\\Roaming",
		"LocalAppData=C:\\Users\\account\\AppData\\Local",
		"Temp=C:\\Users\\account\\Temp",
		"tmp=C:\\Users\\account\\Tmp",
		"wayland_display=wayland-0",
		"KEEP_ME=ok",
	}
	home := filepath.Join(t.TempDir(), "win-home")
	sep := string(filepath.Separator)

	for _, engine := range browserEngines {
		t.Run(engine.name, func(t *testing.T) {
			got := browserEnvForOS("windows", engine, home, parent)
			seen := map[string]string{}
			for _, entry := range got {
				key, val, _ := strings.Cut(entry, "=")
				upper := strings.ToUpper(key)
				if _, dup := seen[upper]; dup {
					t.Fatalf("case-insensitive duplicate key %s in %v", key, got)
				}
				seen[upper] = val
			}
			if _, leaked := seen["WAYLAND_DISPLAY"]; leaked {
				t.Errorf("mixed-case wayland_display was not stripped: %v", got)
			}
			for _, key := range []string{"USERPROFILE", "APPDATA", "LOCALAPPDATA", "TEMP", "TMP"} {
				v, ok := seen[key]
				if !ok {
					t.Errorf("missing %s in Windows browser env", key)
					continue
				}
				if v != home && !strings.HasPrefix(v, home+sep) {
					t.Errorf("%s = %q is outside isolated home %q", key, v, home)
				}
			}
			if seen["PATH"] != `C:\Windows\System32` || seen["KEEP_ME"] != "ok" {
				t.Errorf("unrelated settings lost or altered: %v", got)
			}
		})
	}
}

func TestABrowserRunLeavesNothingBehind(t *testing.T) {
	tmp, err := os.MkdirTemp(browsertest.ChromeTempParent(), "aiil")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmp) })
	t.Setenv("TMPDIR", tmp)
	t.Setenv("TEMP", tmp)
	t.Setenv("TMP", tmp)
	was := chromeTempRoot
	chromeTempRoot = tmp
	t.Cleanup(func() { chromeTempRoot = was })
	page := `<script type="module">import { run } from './__harness.js'; run(() => {});</script>`
	ran := false
	for _, found := range resolveEngines(t) {
		if found.engine.home == nil && !found.engine.singleton && runtime.GOOS != "windows" {
			continue
		}
		ran = true
		t.Run(found.engine.name, func(t *testing.T) {
			runPageInOneEngine(t, found.engine, found.path, page, nil, nil, 0, 0, 0)
			for _, when := range []string{"when the run ended", "after " + leftWithin.String()} {
				if when != "when the run ended" {
					time.Sleep(leftWithin)
				}
				var left []string
				err := filepath.WalkDir(tmp, func(path string, _ os.DirEntry, err error) error {
					if path != tmp {
						left = append(left, strings.TrimPrefix(path, tmp+string(filepath.Separator)))
					}
					return err
				})
				if err != nil || len(left) != 0 {
					t.Fatalf("%s, the run had left %v behind in the temporary directory (%v)", when, left, err)
				}
			}
		})
	}
	if !ran {
		t.Skip("no engine that keeps a home or a temporary directory of its own is installed")
	}
}

var chromeTempRoot = browsertest.ChromeTempParent()

func chromeLaunchTemp(t testing.TB) (string, func()) {
	dir, err := browsertest.ChromeTemp(chromeTempRoot)
	if err != nil {
		t.Fatalf("chrome temp: %v", err)
	}
	return dir, func() { removeRunDir(t, dir, removeBrowserRunDirAll, os.Lstat) }
}

func TestEachChromeLaunchHasATemporaryDirectoryOfItsOwn(t *testing.T) {
	var chrome *resolvedEngine
	for _, found := range resolveEngines(t) {
		if found.engine.name == "blink-chrome" {
			chrome = &found
		}
	}
	if chrome == nil {
		t.Skip("blink-chrome is not installed here")
	}
	type launch struct {
		browser *browserGroup
		profile string
		temp    string
		port    string
		done    func()
		stopped bool
	}
	socketIn := func(dir string) (string, error) {
		found, err := filepath.Glob(filepath.Join(dir, "com.google.Chrome.*", "SingletonSocket"))
		if err != nil || len(found) != 1 {
			return "", fmt.Errorf("%d singleton sockets in %s (%v)", len(found), dir, err)
		}
		return found[0], nil
	}
	answers := func(path string) error {
		c, err := net.DialTimeout("unix", path, 5*time.Second)
		if err == nil {
			_ = c.Close()
		}
		return err
	}
	devtoolsAnswers := func(port string) error {
		client := &http.Client{Timeout: 5 * time.Second}
		resp, err := client.Get("http://127.0.0.1:" + port + "/json/version")
		if err != nil {
			return err
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("DevTools /json/version returned %d", resp.StatusCode)
		}
		return nil
	}
	var runs [2]launch
	for i := range runs {
		root := t.TempDir()
		profile := filepath.Join(root, "profile")
		home := filepath.Join(root, "home")
		for _, dir := range []string{profile, home} {
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if runtime.GOOS == "windows" {
			if err := browsertest.PrepareWindowsHome(home); err != nil {
				t.Fatalf("prepare isolated Windows home: %v", err)
			}
		}
		temp, done := chromeLaunchTemp(t)
		cmd := exec.Command(chrome.path, append([]string{"--remote-debugging-port=0"}, chrome.engine.args(profile, "about:blank")...)...)
		cmd.Env = browserLaunchEnv(chrome.engine, home, temp, os.Environ())
		browser, err := startBrowserGroup(cmd)
		if err != nil {
			done()
			t.Fatal(err)
		}
		runs[i] = launch{browser: browser, profile: profile, temp: temp, done: done}
		r := &runs[i]
		t.Cleanup(func() {
			if !r.stopped {
				_ = r.browser.stop()
				r.done()
			}
		})
		port, _, err := browsertest.ReadDevToolsActivePort(profile, browser.exited, browser.running, 60*time.Second)
		if err != nil {
			t.Fatalf("chrome %d did not start within 60 s: %v", i+1, err)
		}
		runs[i].port = port
	}
	if runtime.GOOS == "windows" {
		if runs[0].port == runs[1].port {
			t.Fatalf("BOTH CHROMES REPORTED THE SAME DEVTOOLS PORT %q", runs[0].port)
		}
		for i, r := range runs {
			if err := devtoolsAnswers(r.port); err != nil {
				t.Fatalf("CHROME %d'S DEVTOOLS ENDPOINT DOES NOT ANSWER: %v", i+1, err)
			}
		}
	} else {
		for i, r := range runs {
			sock, err := socketIn(r.temp)
			if err != nil {
				t.Fatalf("CHROME %d DOES NOT KEEP ITS SOCKET IN ITS OWN DIRECTORY: %v", i+1, err)
			}
			if err := answers(sock); err != nil {
				t.Fatalf("CHROME %d'S SOCKET DOES NOT ANSWER: %v", i+1, err)
			}
		}
	}
	runs[0].stopped = true
	if err := runs[0].browser.stop(); err != nil {
		t.Fatal(err)
	}
	runs[0].done()
	if _, err := os.Lstat(runs[0].temp); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("THE FIRST CHROME'S DIRECTORY WAS NOT REMOVED WITH ITS RUN: %v", err)
	}
	if !runs[1].browser.running() {
		t.Fatal("THE SECOND CHROME ENDED WITH THE FIRST")
	}
	if runtime.GOOS == "windows" {
		if _, err := os.Lstat(runs[1].temp); err != nil {
			t.Fatalf("THE SECOND CHROME'S DIRECTORY WAS TOUCHED: %v", err)
		}
		if err := devtoolsAnswers(runs[1].port); err != nil {
			t.Fatalf("THE SECOND CHROME'S DEVTOOLS ENDPOINT NO LONGER ANSWERS: %v", err)
		}
	} else {
		sock, err := socketIn(runs[1].temp)
		if err != nil {
			t.Fatalf("THE SECOND CHROME'S DIRECTORY WAS TOUCHED: %v", err)
		}
		if err := answers(sock); err != nil {
			t.Fatalf("THE SECOND CHROME'S SOCKET NO LONGER ANSWERS: %v", err)
		}
	}
}

func sameLaunchTempPath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func verifyDistinctLaunchTemps(got, want [2]string) error {
	for i := range want {
		if !sameLaunchTempPath(got[i], want[i]) {
			return fmt.Errorf("launch %d observed temp dir %q, want %q", i+1, got[i], want[i])
		}
	}
	if sameLaunchTempPath(got[0], got[1]) {
		return fmt.Errorf("both launches shared temp dir %q", got[0])
	}
	return nil
}

func parseObservedTemp(raw []byte) (string, error) {
	var found string
	matches := 0
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimRight(line, "\r")
		if value, ok := strings.CutPrefix(line, tempProbeOutputPrefix); ok {
			found = value
			matches++
		}
	}
	if matches != 1 || found == "" {
		return "", fmt.Errorf("expected exactly one non-empty %q line in temp-probe stdout, got %d matches (output=%q)", tempProbeOutputPrefix, matches, strings.TrimSpace(string(raw)))
	}
	return found, nil
}

func runTempProbeChild(t *testing.T, chromeEngine browserEngine, home, ownTemp, mode string, extra ...string) (string, error) {
	t.Helper()
	outPath := filepath.Join(t.TempDir(), "observed-temp.txt")
	outFile, err := os.Create(outPath)
	if err != nil {
		return "", fmt.Errorf("create temp-probe output file: %w", err)
	}
	cmd := exec.Command(os.Args[0], standInArgs(mode, extra...)...)
	cmd.Env = browserLaunchEnv(chromeEngine, home, ownTemp, os.Environ())
	cmd.Stdout = outFile
	b, startErr := startBrowserGroup(cmd)
	closeErr := outFile.Close()
	if startErr != nil {
		return "", fmt.Errorf("start temp-probe child: %w", startErr)
	}
	if closeErr != nil {
		_ = b.stop()
		return "", fmt.Errorf("close parent temp-probe output handle: %w", closeErr)
	}
	select {
	case <-b.exited:
	case <-time.After(30 * time.Second):
		_ = b.stop()
		return "", errors.New("temp-probe child did not exit within 30 s")
	}
	status := b.exitStatus()
	stopErr := b.stop()
	raw, readErr := os.ReadFile(outPath)
	var observed string
	var parseErr error
	if readErr == nil {
		observed, parseErr = parseObservedTemp(raw)
	}
	if stopErr != nil {
		return observed, fmt.Errorf("stop temp-probe child: %w", stopErr)
	}
	if status != "exit status 0" {
		return observed, fmt.Errorf("temp-probe child exited %q, want %q", status, "exit status 0")
	}
	if readErr != nil {
		return "", fmt.Errorf("read temp-probe stdout: %w", readErr)
	}
	if parseErr != nil {
		return "", parseErr
	}
	return observed, nil
}

func TestEachChromeLaunchReceivesItsOwnEffectiveTempDir(t *testing.T) {
	var chromeEngine browserEngine
	found := false
	for _, e := range browserEngines {
		if e.name == "blink-chrome" {
			chromeEngine = e
			found = true
			break
		}
	}
	if !found {
		t.Fatal("blink-chrome engine definition missing")
	}

	t.Run("distinct_launches", func(t *testing.T) {
		var homes, temps, observed [2]string
		var dones [2]func()
		for i := range temps {
			homes[i] = filepath.Join(t.TempDir(), "home")
			if err := os.Mkdir(homes[i], 0o700); err != nil {
				t.Fatal(err)
			}
			if runtime.GOOS == "windows" {
				if err := browsertest.PrepareWindowsHome(homes[i]); err != nil {
					t.Fatalf("prepare Windows home: %v", err)
				}
			}
			temps[i], dones[i] = chromeLaunchTemp(t)
			done := dones[i]
			t.Cleanup(done)
			var err error
			observed[i], err = runTempProbeChild(t, chromeEngine, homes[i], temps[i], "print-temp")
			if err != nil {
				t.Fatalf("launch %d temp probe failed: %v", i+1, err)
			}
		}
		if err := verifyDistinctLaunchTemps(observed, temps); err != nil {
			t.Fatalf("real launches did not receive distinct dedicated temp dirs: %v", err)
		}

		failedObserved, failErr := runTempProbeChild(t, chromeEngine, homes[0], temps[0], "print-temp-exit", "7")
		if !sameLaunchTempPath(failedObserved, temps[0]) {
			t.Fatalf("nonzero-exit control observed %q, want %q before exit", failedObserved, temps[0])
		}
		if failErr == nil || !strings.Contains(failErr.Error(), "exit status 7") {
			t.Fatalf("nonzero-exit control returned %v, want exit status 7 failure", failErr)
		}

		sharedObserved, err := runTempProbeChild(t, chromeEngine, homes[1], temps[0], "print-temp")
		if err != nil {
			t.Fatalf("forced-sharing child failed: %v", err)
		}
		if !sameLaunchTempPath(sharedObserved, temps[0]) {
			t.Fatalf("forced-sharing child observed %q, want launch 1 temp %q", sharedObserved, temps[0])
		}
		aliased := [2]string{observed[0], sharedObserved}
		if err := verifyDistinctLaunchTemps(aliased, temps); err == nil {
			t.Fatalf("forced-sharing control failed: pair %q was accepted against distinct wants %q", aliased, temps)
		}
		if err := verifyDistinctLaunchTemps(aliased, [2]string{temps[0], temps[0]}); err == nil || !strings.Contains(err.Error(), "both launches shared temp dir") {
			t.Fatalf("forced-sharing control failed: pair %q against identical wants returned %v, want shared-dir rejection", aliased, err)
		}
	})

	t.Run("ignores_inherited_legacy_env_var", func(t *testing.T) {
		sentinel := filepath.Join(t.TempDir(), "must-not-be-written.txt")
		for _, tc := range []struct {
			pattern string
			want    string
		}{
			{
				pattern: "^TestEachChromeLaunchReceivesItsOwnEffectiveTempDir$/^distinct_launches$",
				want:    "--- PASS: TestEachChromeLaunchReceivesItsOwnEffectiveTempDir/distinct_launches",
			},
			{
				pattern: "^TestBrowserRigStandInHelper$",
				want:    "--- PASS: TestBrowserRigStandInHelper",
			},
		} {
			ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.v", "-test.count=1", "-test.run="+tc.pattern)
			cmd.Env = append(os.Environ(), "AII_TEST_RECORD_TEMP_OUT="+sentinel)
			out, err := cmd.CombinedOutput()
			cancel()
			if err != nil {
				t.Fatalf("normal test invocation %q with AII_TEST_RECORD_TEMP_OUT set failed: %v\n%s", tc.pattern, err, out)
			}
			if !strings.Contains(string(out), tc.want) {
				t.Fatalf("normal test invocation %q did not run ordinary assertions (missing %q):\n%s", tc.pattern, tc.want, out)
			}
		}
		if _, statErr := os.Lstat(sentinel); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("legacy env var path %q was touched (stat err=%v)", sentinel, statErr)
		}
	})
}

const leftWithin = 5 * time.Second

func TestAWebKitWhoseStartStallsEndsWithItsRun(t *testing.T) {
	var webkit *resolvedEngine
	for _, found := range resolveEngines(t) {
		if found.engine.name == "webkit-playwright" {
			webkit = &found
		}
	}
	if webkit == nil {
		t.Skip("webkit-playwright is not installed here")
	}
	asked := make(chan struct{}, 1)
	hold := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case asked <- struct{}{}:
		default:
		}
		<-hold
	}))
	defer server.Close()
	defer close(hold)
	root := t.TempDir()
	profile, home := filepath.Join(root, "profile"), filepath.Join(root, "home")
	for _, dir := range []string{profile, filepath.Join(home, "tmp")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(webkit.path, webkit.engine.args(profile, server.URL+"/")...)
	cmd.Env = append(browserEnv(webkit.engine, home, os.Environ()), "DBUS_SESSION_BUS_ADDRESS=disabled:")
	output := filepath.Join(root, "output.log")
	out, err := os.Create(output)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdout, cmd.Stderr = out, out
	browser, err := startBrowserGroup(cmd)
	_ = out.Close()
	if err != nil {
		t.Fatal(err)
	}
	browser.term = webkit.engine.term
	select {
	case <-asked:
	case <-browser.exited:
		_ = browser.stop()
		t.Fatalf("the script ended before WebKit asked for the page; it said:\n%s", browserSaid(output))
	case <-time.After(browserBudget):
		_ = browser.stop()
		t.Fatalf("WebKit never asked for the page; the script said:\n%s", browserSaid(output))
	}
	if err := browser.stop(); err != nil {
		t.Fatal(err)
	}
	if browser.ended != endedByTerm {
		t.Fatalf("THE SCRIPT WAS ENDED BY %s, NOT BY SIGTERM, so WebKit may outlive it; it said:\n%s", browser.ended, browserSaid(output))
	}
	if err := os.RemoveAll(root); err != nil {
		t.Fatalf("the run's directory could not be removed: %v", err)
	}
	time.Sleep(leftWithin)
	if _, err := os.Lstat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("THE RUN'S DIRECTORY CAME BACK within %s of its removal (%v): a browser outlived the run", leftWithin, err)
	}
}

type logRecorder struct {
	testing.TB
	lines []string
}

func (r *logRecorder) Logf(format string, args ...any) {
	r.lines = append(r.lines, fmt.Sprintf(format, args...))
}

func TestARunDirectoryThatIsNotRemovedIsSaidForItsRun(t *testing.T) {
	root := filepath.Join(t.TempDir(), "aii-browser-1")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	failed := &logRecorder{TB: t}
	removeRunDir(failed, root, func(string) error { return errors.New("device or resource busy") }, os.Lstat)
	if len(failed.lines) != 1 || !strings.Contains(failed.lines[0], "NOT REMOVED: "+root+": device or resource busy") {
		t.Errorf("A FAILED REMOVAL IS NOT SAID FOR ITS RUN: %q", failed.lines)
	}
	present := &logRecorder{TB: t}
	removeRunDir(present, root, func(string) error { return nil }, os.Lstat)
	if len(present.lines) != 1 || !strings.Contains(present.lines[0], "PRESENT WHEN LOOKED FOR AFTER ITS REMOVAL: "+root) {
		t.Errorf("A DIRECTORY PRESENT AFTER ITS REMOVAL IS NOT SAID: %q", present.lines)
	}
	unlooked := &logRecorder{TB: t}
	removeRunDir(unlooked, root, func(string) error { return nil }, func(string) (os.FileInfo, error) { return nil, os.ErrPermission })
	if len(unlooked.lines) != 1 || !strings.Contains(unlooked.lines[0], "NOT LOOKED FOR AFTER ITS REMOVAL: "+root+": "+os.ErrPermission.Error()) {
		t.Errorf("A LOOK THAT FAILED IS NOT SAID: %q", unlooked.lines)
	}
	clean := &logRecorder{TB: t}
	removeRunDir(clean, root, os.RemoveAll, os.Lstat)
	if len(clean.lines) != 0 {
		t.Errorf("a removal that left nothing said something: %q", clean.lines)
	}
	if _, err := os.Lstat(root); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("rig: the directory is still there after the real removal: %v", err)
	}
}

func TestARunDirectoryIsLookedForAgainAtThePackagesEnd(t *testing.T) {
	runDirs.Lock()
	saved := runDirs.names
	runDirs.names = []string{"/gone", "/back", "/unlooked"}
	runDirs.Unlock()
	defer func() { runDirs.Lock(); runDirs.names = saved; runDirs.Unlock() }()
	got := runDirsLeft(func(p string) (os.FileInfo, error) {
		switch p {
		case "/back":
			return nil, nil
		case "/unlooked":
			return nil, os.ErrPermission
		}
		return nil, os.ErrNotExist
	})
	want := []string{
		"BROWSER RUN DIRECTORY PRESENT AT THE PACKAGE'S END: /back",
		"BROWSER RUN DIRECTORY NOT LOOKED FOR AT THE PACKAGE'S END: /unlooked: permission denied",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("THE PACKAGE'S END SAYS %q, NOT %q", got, want)
	}
}

type watchedEntry struct {
	isDir     bool
	isReparse bool
	size      int64
	modNano   int64
}

func snapshotWatchedDir(root string, maxDepth int) (map[string]watchedEntry, error) {
	seen := map[string]watchedEntry{}
	root = filepath.Clean(root)
	isReparse, err := browsertest.IsReparseOrSymlink(root)
	if os.IsNotExist(err) {
		return seen, nil
	}
	if err != nil {
		return nil, err
	}
	if isReparse {
		return nil, fmt.Errorf("watched root %q is a symlink/reparse point (redirection refused before enumeration)", root)
	}
	rootDepth := strings.Count(root, string(filepath.Separator))
	err = filepath.WalkDir(root, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path != root {
			reparse := d.Type()&os.ModeSymlink != 0
			if !reparse {
				var rerr error
				reparse, rerr = browsertest.IsReparseOrSymlink(path)
				if rerr != nil {
					if os.IsNotExist(rerr) {
						return nil
					}
					return rerr
				}
			}
			if reparse {
				seen[path] = watchedEntry{isReparse: true}
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			seen[path] = watchedEntry{
				isDir:   info.IsDir(),
				size:    info.Size(),
				modNano: info.ModTime().UnixNano(),
			}
		}
		if maxDepth > 0 && d.IsDir() {
			depth := strings.Count(filepath.Clean(path), string(filepath.Separator)) - rootDepth
			if depth >= maxDepth {
				return filepath.SkipDir
			}
		}
		return nil
	})
	return seen, err
}

func verifyPathNoReparseWithinRoot(root, target string) error {
	cleanRoot := filepath.Clean(root)
	cleanTarget := filepath.Clean(target)
	rootReparse, err := browsertest.IsReparseOrSymlink(cleanRoot)
	if err != nil {
		return fmt.Errorf("inspect verified root %q: %w", cleanRoot, err)
	}
	if rootReparse {
		return fmt.Errorf("verified root %q is a symlink/reparse point", cleanRoot)
	}
	realRoot, err := filepath.EvalSymlinks(cleanRoot)
	if err != nil {
		return fmt.Errorf("resolve verified root %q: %w", cleanRoot, err)
	}
	rel, err := filepath.Rel(cleanRoot, cleanTarget)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("watch target %q is not strictly inside verified root %q", cleanTarget, cleanRoot)
	}
	cur := cleanRoot
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		reparse, err := browsertest.IsReparseOrSymlink(cur)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("inspect watch ancestor %q: %w", cur, err)
		}
		if reparse {
			return fmt.Errorf("watch path component %q is a symlink/reparse point (redirection refused before enumeration)", cur)
		}
		realCur, err := filepath.EvalSymlinks(cur)
		if err != nil {
			return fmt.Errorf("resolve watch ancestor %q: %w", cur, err)
		}
		realRel, err := filepath.Rel(realRoot, realCur)
		if err != nil || realRel == "." || realRel == ".." || strings.HasPrefix(realRel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("watch path %q resolves to %q outside verified root %q (redirection refused before enumeration)", cur, realCur, realRoot)
		}
	}
	return nil
}

func verifyWatchedRootsContained(profileRoot string, targets map[string]int) error {
	if profileRoot == "" {
		return nil
	}
	for target := range targets {
		if err := verifyPathNoReparseWithinRoot(profileRoot, target); err != nil {
			return err
		}
	}
	return nil
}

func snapshotWatchedRoots(roots map[string]int) (map[string]watchedEntry, error) {
	all := map[string]watchedEntry{}
	for root, maxDepth := range roots {
		part, err := snapshotWatchedDir(root, maxDepth)
		if err != nil {
			return nil, fmt.Errorf("snapshot %s: %w", root, err)
		}
		for p, st := range part {
			all[p] = st
		}
	}
	return all, nil
}

func diffSnapshots(before, after map[string]watchedEntry) []string {
	var changed []string
	for p, aft := range after {
		bef, existed := before[p]
		if !existed {
			changed = append(changed, "added:"+p)
		} else if aft.isReparse != bef.isReparse || (!aft.isDir && !aft.isReparse && (aft.size != bef.size || aft.modNano != bef.modNano)) {
			changed = append(changed, "modified:"+p)
		}
	}
	return changed
}

func canonicalWinPath(p string) (string, bool) {
	p = strings.TrimSpace(p)
	if len(p) < 3 {
		return "", false
	}
	drive := p[0]
	if !((drive >= 'A' && drive <= 'Z') || (drive >= 'a' && drive <= 'z')) || p[1] != ':' || (p[2] != '\\' && p[2] != '/') {
		return "", false
	}
	slashed := strings.ReplaceAll(p[2:], `\`, "/")
	cleaned := path.Clean(slashed)
	if !strings.HasPrefix(cleaned, "/") {
		return "", false
	}
	return strings.ToUpper(p[:2]) + cleaned, true
}

func sameWinPath(a, b string) bool {
	ca, okA := canonicalWinPath(a)
	cb, okB := canonicalWinPath(b)
	return okA && okB && strings.EqualFold(ca, cb)
}

func strictlyWithinWinRoot(root, target string) bool {
	cr, okR := canonicalWinPath(root)
	ct, okT := canonicalWinPath(target)
	if !okR || !okT || len(cr) <= 3 {
		return false
	}
	return strings.HasPrefix(strings.ToLower(ct), strings.ToLower(cr)+"/")
}

func winJoin(base string, elems ...string) string {
	trimmed := strings.TrimRight(base, `\/`)
	parts := make([]string, 0, len(elems)+1)
	parts = append(parts, trimmed)
	parts = append(parts, elems...)
	return strings.Join(parts, `\`)
}

func resolveDisposableKnownFolderTargets(
	goos, watchOptIn, expectedAccount, expectedSID string,
	getToken func() (browsertest.WindowsTokenProfile, error),
	getKnown func() (map[string]string, error),
) (map[string]int, string, string, error) {
	if goos != "windows" {
		return nil, "", "sentinels-only", nil
	}
	if watchOptIn == "" {
		return nil, "", "sentinels-only", nil
	}
	if watchOptIn != "1" {
		return nil, "", "", fmt.Errorf("AII_BROWSER_WATCH_KNOWN_FOLDERS=%q: must be unset or \"1\"", watchOptIn)
	}
	expectedAccount = strings.TrimSpace(expectedAccount)
	expectedSID = strings.TrimSpace(expectedSID)
	if expectedAccount == "" || expectedSID == "" {
		return nil, "", "", fmt.Errorf("AII_BROWSER_WATCH_KNOWN_FOLDERS=1 requires both AII_BROWSER_DISPOSABLE_ACCOUNT and AII_BROWSER_DISPOSABLE_SID")
	}
	tok, err := getToken()
	if err != nil {
		return nil, "", "", fmt.Errorf("resolve current Windows process token: %w", err)
	}
	if !strings.EqualFold(tok.Account, expectedAccount) {
		return nil, "", "", fmt.Errorf("current Windows process token account %q (%s) does not match expected disposable account %q", tok.Account, tok.SID, expectedAccount)
	}
	if !strings.EqualFold(tok.SID, expectedSID) {
		return nil, "", "", fmt.Errorf("current Windows process token SID %q does not match expected disposable SID %q", tok.SID, expectedSID)
	}
	if _, ok := canonicalWinPath(tok.ProfileDir); !ok || len(tok.ProfileDir) <= 3 {
		return nil, "", "", fmt.Errorf("invalid token profile directory %q", tok.ProfileDir)
	}
	known, err := getKnown()
	if err != nil {
		return nil, "", "", fmt.Errorf("resolve Windows Known Folders: %w", err)
	}
	if !sameWinPath(known["Profile"], tok.ProfileDir) {
		return nil, "", "", fmt.Errorf("Known Folder Profile %q does not match verified token profile %q", known["Profile"], tok.ProfileDir)
	}
	local := known["LocalAppData"]
	roaming := known["RoamingAppData"]
	if !strictlyWithinWinRoot(tok.ProfileDir, local) {
		return nil, "", "", fmt.Errorf("Known Folder LocalAppData %q is outside verified disposable profile %q", local, tok.ProfileDir)
	}
	if !strictlyWithinWinRoot(tok.ProfileDir, roaming) {
		return nil, "", "", fmt.Errorf("Known Folder RoamingAppData %q is outside verified disposable profile %q", roaming, tok.ProfileDir)
	}
	targets := map[string]int{
		winJoin(local, "Microsoft", "Edge"): 3,
		winJoin(local, "Google", "Chrome"):  3,
		winJoin(local, "Temp"):              2,
		winJoin(roaming, "Mozilla"):         3,
	}
	names := make([]string, 0, len(targets))
	for p := range targets {
		if !strictlyWithinWinRoot(tok.ProfileDir, p) {
			return nil, "", "", fmt.Errorf("watch target %q escapes verified disposable profile %q", p, tok.ProfileDir)
		}
		names = append(names, p)
	}
	sort.Strings(names)
	acct := tok.Account
	if tok.Domain != "" {
		acct = tok.Domain + `\` + tok.Account
	}
	scope := fmt.Sprintf("sentinels+disposable-known-folders account=%s sid=%s profile=%s targets=%s", acct, tok.SID, tok.ProfileDir, strings.Join(names, ","))
	return targets, tok.ProfileDir, scope, nil
}

func disposableKnownFolderTargets(t *testing.T) (map[string]int, string, string) {
	t.Helper()
	targets, profileRoot, scope, err := resolveDisposableKnownFolderTargets(
		runtime.GOOS,
		os.Getenv("AII_BROWSER_WATCH_KNOWN_FOLDERS"),
		os.Getenv("AII_BROWSER_DISPOSABLE_ACCOUNT"),
		os.Getenv("AII_BROWSER_DISPOSABLE_SID"),
		browsertest.CurrentWindowsTokenProfile,
		browsertest.KnownProfileFolders,
	)
	if err != nil {
		t.Fatalf("disposable Known Folder qualification refused: %v", err)
	}
	if err := verifyWatchedRootsContained(profileRoot, targets); err != nil {
		t.Fatalf("disposable Known Folder physical containment refused: %v", err)
	}
	t.Logf("watch_scope=%s", scope)
	return targets, profileRoot, scope
}

func TestDisposableKnownFolderQualification(t *testing.T) {
	goodToken := func() (browsertest.WindowsTokenProfile, error) {
		return browsertest.WindowsTokenProfile{
			Domain:     "TESTGUEST",
			Account:    "tester",
			SID:        "S-1-5-21-1000-2000-3000-1005",
			ProfileDir: `C:\Users\tester`,
		}, nil
	}
	goodKnown := func() (map[string]string, error) {
		return map[string]string{
			"Profile":        `C:\Users\tester`,
			"LocalAppData":   `C:\Users\tester\AppData\Local`,
			"RoamingAppData": `C:\Users\tester\AppData\Roaming`,
		}, nil
	}

	t.Run("default_windows_stays_sentinels_only_without_token_lookup", func(t *testing.T) {
		called := false
		targets, profile, scope, err := resolveDisposableKnownFolderTargets(
			"windows", "", "", "",
			func() (browsertest.WindowsTokenProfile, error) { called = true; return goodToken() },
			func() (map[string]string, error) { called = true; return goodKnown() },
		)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if called {
			t.Fatal("default sentinels-only scope must not query Windows token or Known Folders")
		}
		if len(targets) != 0 || profile != "" || scope != "sentinels-only" {
			t.Fatalf("got targets=%v profile=%q scope=%q, want empty and sentinels-only", targets, profile, scope)
		}
	})

	t.Run("non_windows_stays_sentinels_only", func(t *testing.T) {
		targets, profile, scope, err := resolveDisposableKnownFolderTargets("linux", "1", "tester", "S-1-5-21-1", goodToken, goodKnown)
		if err != nil || len(targets) != 0 || profile != "" || scope != "sentinels-only" {
			t.Fatalf("got targets=%v profile=%q scope=%q err=%v", targets, profile, scope, err)
		}
	})

	t.Run("opt_in_rejects_missing_expected_identity", func(t *testing.T) {
		for _, tc := range []struct{ acct, sid string }{
			{"", "S-1-5-21-1000-2000-3000-1005"},
			{"tester", ""},
			{"", ""},
		} {
			if _, _, _, err := resolveDisposableKnownFolderTargets("windows", "1", tc.acct, tc.sid, goodToken, goodKnown); err == nil {
				t.Fatalf("expected refusal for acct=%q sid=%q", tc.acct, tc.sid)
			}
		}
	})

	t.Run("opt_in_rejects_spoofed_env_when_token_account_mismatches", func(t *testing.T) {
		t.Setenv("USERNAME", "tester")
		otherToken := func() (browsertest.WindowsTokenProfile, error) {
			return browsertest.WindowsTokenProfile{
				Domain:     "CORP",
				Account:    "realoperator",
				SID:        "S-1-5-21-1000-2000-3000-1005",
				ProfileDir: `C:\Users\realoperator`,
			}, nil
		}
		walkedKnown := false
		_, _, _, err := resolveDisposableKnownFolderTargets(
			"windows", "1", "tester", "S-1-5-21-1000-2000-3000-1005",
			otherToken,
			func() (map[string]string, error) { walkedKnown = true; return goodKnown() },
		)
		if err == nil {
			t.Fatal("expected refusal when token account disagrees with expected disposable account")
		}
		if walkedKnown {
			t.Fatal("Known Folders were resolved despite token account mismatch")
		}
	})

	t.Run("opt_in_rejects_token_sid_mismatch", func(t *testing.T) {
		walkedKnown := false
		_, _, _, err := resolveDisposableKnownFolderTargets(
			"windows", "1", "tester", "S-1-5-21-9999-9999-9999-1001",
			goodToken,
			func() (map[string]string, error) { walkedKnown = true; return goodKnown() },
		)
		if err == nil {
			t.Fatal("expected refusal when token SID disagrees with expected disposable SID")
		}
		if walkedKnown {
			t.Fatal("Known Folders were resolved despite token SID mismatch")
		}
	})

	t.Run("opt_in_rejects_known_folder_outside_verified_profile", func(t *testing.T) {
		badCases := []struct {
			name  string
			known map[string]string
		}{
			{
				name: "profile_mismatch",
				known: map[string]string{
					"Profile":        `C:\Users\other`,
					"LocalAppData":   `C:\Users\tester\AppData\Local`,
					"RoamingAppData": `C:\Users\tester\AppData\Roaming`,
				},
			},
			{
				name: "sibling_prefix_escape",
				known: map[string]string{
					"Profile":        `C:\Users\tester`,
					"LocalAppData":   `C:\Users\tester2\AppData\Local`,
					"RoamingAppData": `C:\Users\tester\AppData\Roaming`,
				},
			},
			{
				name: "dotdot_escape",
				known: map[string]string{
					"Profile":        `C:\Users\tester`,
					"LocalAppData":   `C:\Users\tester\..\other\AppData\Local`,
					"RoamingAppData": `C:\Users\tester\AppData\Roaming`,
				},
			},
			{
				name: "system_folder_escape",
				known: map[string]string{
					"Profile":        `C:\Users\tester`,
					"LocalAppData":   `C:\Users\tester\AppData\Local`,
					"RoamingAppData": `C:\Windows\System32`,
				},
			},
		}
		for _, tc := range badCases {
			t.Run(tc.name, func(t *testing.T) {
				_, _, _, err := resolveDisposableKnownFolderTargets(
					"windows", "1", "tester", "S-1-5-21-1000-2000-3000-1005",
					goodToken,
					func() (map[string]string, error) { return tc.known, nil },
				)
				if err == nil {
					t.Fatalf("expected refusal for %s (%v)", tc.name, tc.known)
				}
			})
		}
	})

	t.Run("opt_in_accepts_verified_token_and_scoped_known_folders", func(t *testing.T) {
		targets, profile, scope, err := resolveDisposableKnownFolderTargets(
			"windows", "1", "TESTER", "s-1-5-21-1000-2000-3000-1005",
			goodToken, goodKnown,
		)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if profile != `C:\Users\tester` {
			t.Fatalf("profile=%q, want C:\\Users\\tester", profile)
		}
		want := map[string]int{
			`C:\Users\tester\AppData\Local\Microsoft\Edge`: 3,
			`C:\Users\tester\AppData\Local\Google\Chrome`:  3,
			`C:\Users\tester\AppData\Local\Temp`:           2,
			`C:\Users\tester\AppData\Roaming\Mozilla`:      3,
		}
		if len(targets) != len(want) {
			t.Fatalf("got %d targets (%v), want %d (%v)", len(targets), targets, len(want), want)
		}
		for k, d := range want {
			if targets[k] != d {
				t.Fatalf("target %q depth=%d, want %d (all=%v)", k, targets[k], d, targets)
			}
		}
		if !strings.HasPrefix(scope, `sentinels+disposable-known-folders account=TESTGUEST\tester sid=S-1-5-21-1000-2000-3000-1005 profile=C:\Users\tester `) {
			t.Fatalf("unexpected scope string: %q", scope)
		}
	})

	if runtime.GOOS == "windows" {
		t.Run("native_windows_real_token_rejects_mismatched_expected_account", func(t *testing.T) {
			t.Setenv("USERNAME", "wrong-expected-account")
			walkedKnown := false
			_, _, _, err := resolveDisposableKnownFolderTargets(
				"windows", "1", "wrong-expected-account", "S-1-5-21-0-0-0-0",
				browsertest.CurrentWindowsTokenProfile,
				func() (map[string]string, error) { walkedKnown = true; return browsertest.KnownProfileFolders() },
			)
			if err == nil {
				t.Fatal("real Windows process token accepted a mismatched expected disposable account")
			}
			if walkedKnown {
				t.Fatal("Known Folders were resolved despite real Windows token mismatch")
			}
		})
	}
}

func TestWatchedRootRefusesRedirectionBeforeEnumeration(t *testing.T) {
	profileDir := t.TempDir()
	outsideDir := t.TempDir()
	outsideSub := filepath.Join(outsideDir, "Local", "Microsoft", "Edge")
	if err := os.MkdirAll(outsideSub, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outsideSub, "canary.dat"), []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	redirect := filepath.Join(profileDir, "AppData")
	if err := atomicfile.LinkDir(outsideDir, redirect); err != nil {
		t.Fatalf("create directory link/junction %s -> %s: %v", redirect, outsideDir, err)
	}
	t.Cleanup(func() { _ = os.Remove(redirect) })

	t.Run("intermediate_reparse_component_refused_before_enumeration", func(t *testing.T) {
		target := filepath.Join(profileDir, "AppData", "Local", "Microsoft", "Edge")
		err := verifyPathNoReparseWithinRoot(profileDir, target)
		if err == nil {
			t.Fatalf("verifyPathNoReparseWithinRoot accepted redirected path %q -> %q", target, outsideSub)
		}
		if !strings.Contains(err.Error(), "redirection refused before enumeration") {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("direct_reparse_root_refused_by_verify_and_snapshot", func(t *testing.T) {
		if err := verifyPathNoReparseWithinRoot(profileDir, redirect); err == nil {
			t.Fatalf("verifyPathNoReparseWithinRoot accepted reparse root %q", redirect)
		}
		if _, err := snapshotWatchedDir(redirect, 2); err == nil {
			t.Fatalf("snapshotWatchedDir enumerated reparse root %q", redirect)
		}
	})

	t.Run("real_contained_subdirectory_accepted_and_snapshotted", func(t *testing.T) {
		realTarget := filepath.Join(profileDir, "RealAppData", "Local", "Microsoft", "Edge")
		if err := os.MkdirAll(realTarget, 0o700); err != nil {
			t.Fatal(err)
		}
		item := filepath.Join(realTarget, "inside.dat")
		if err := os.WriteFile(item, []byte("inside"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := verifyPathNoReparseWithinRoot(profileDir, realTarget); err != nil {
			t.Fatalf("verifyPathNoReparseWithinRoot rejected real contained path %q: %v", realTarget, err)
		}
		got, err := snapshotWatchedDir(realTarget, 2)
		if err != nil {
			t.Fatalf("snapshotWatchedDir(%q): %v", realTarget, err)
		}
		if _, ok := got[item]; !ok {
			t.Fatalf("snapshot missed real contained file %q: got=%v", item, got)
		}
	})

	t.Run("write_detector_catches_new_reparse_entry_without_following", func(t *testing.T) {
		realTarget := filepath.Join(profileDir, "WatchRoot")
		if err := os.MkdirAll(realTarget, 0o700); err != nil {
			t.Fatal(err)
		}
		before, err := snapshotWatchedDir(realTarget, 3)
		if err != nil {
			t.Fatalf("before snapshot: %v", err)
		}
		nestedLink := filepath.Join(realTarget, "leaked-link")
		if err := atomicfile.LinkDir(outsideDir, nestedLink); err != nil {
			t.Fatalf("create nested link/junction %s -> %s: %v", nestedLink, outsideDir, err)
		}
		t.Cleanup(func() { _ = os.Remove(nestedLink) })

		after, err := snapshotWatchedDir(realTarget, 3)
		if err != nil {
			t.Fatalf("after snapshot: %v", err)
		}
		if entry, ok := after[nestedLink]; !ok || !entry.isReparse {
			t.Fatalf("after snapshot did not record nested reparse entry %q: after=%v", nestedLink, after)
		}
		for p := range after {
			if strings.HasSuffix(p, "canary.dat") {
				t.Fatalf("snapshot followed nested reparse entry into outside target: %q", p)
			}
		}
		changed := diffSnapshots(before, after)
		if len(changed) != 1 || changed[0] != "added:"+nestedLink {
			t.Fatalf("diffSnapshots missed new nested reparse entry %q: changed=%v", nestedLink, changed)
		}
	})
}

func TestABrowserRunWritesNothingOutsideItsOwnDirectory(t *testing.T) {
	t.Run("write_detector_catches_new_file", func(t *testing.T) {
		watched := t.TempDir()
		roots := map[string]int{watched: 0}
		before, err := snapshotWatchedRoots(roots)
		if err != nil {
			t.Fatal(err)
		}
		canary := filepath.Join(watched, "leaked-by-browser.tmp")
		cmd := exec.Command(os.Args[0], standInArgs("write-file", canary, "leaked")...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("stand-in write failed: %v\n%s", err, out)
		}
		after, err := snapshotWatchedRoots(roots)
		if err != nil {
			t.Fatal(err)
		}
		changed := diffSnapshots(before, after)
		if len(changed) != 1 || changed[0] != "added:"+canary {
			t.Fatalf("write detector missed new file %q: changed=%v", canary, changed)
		}
	})

	t.Run("write_detector_catches_modified_file", func(t *testing.T) {
		watched := t.TempDir()
		target := filepath.Join(watched, "existing.dat")
		if err := os.WriteFile(target, []byte("before"), 0o600); err != nil {
			t.Fatal(err)
		}
		roots := map[string]int{watched: 0}
		before, err := snapshotWatchedRoots(roots)
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(os.Args[0], standInArgs("write-file", target, "after-longer-payload")...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("stand-in overwrite failed: %v\n%s", err, out)
		}
		after, err := snapshotWatchedRoots(roots)
		if err != nil {
			t.Fatal(err)
		}
		changed := diffSnapshots(before, after)
		if len(changed) != 1 || changed[0] != "modified:"+target {
			t.Fatalf("write detector missed modified file %q: changed=%v", target, changed)
		}
	})

	engines := resolveEngines(t)
	if len(engines) == 0 {
		skipWithoutEngines(t)
	}
	knownTargets, profileRoot, _ := disposableKnownFolderTargets(t)
	page := `<script type="module">import { run } from './__harness.js'; run(() => {});</script>`
	ran := false
	for _, found := range engines {
		if found.engine.home == nil && runtime.GOOS != "windows" {
			continue
		}
		ran = true
		t.Run(found.engine.name, func(t *testing.T) {
			runDir := t.TempDir()
			prevRoot := browserRootDir
			browserRootDir = runDir
			t.Cleanup(func() { browserRootDir = prevRoot })

			sentinel := t.TempDir()
			watchedRoots := map[string]int{sentinel: 0}
			if runtime.GOOS == "windows" {
				t.Setenv("USERPROFILE", filepath.Join(sentinel, "profile"))
				t.Setenv("APPDATA", filepath.Join(sentinel, "roaming"))
				t.Setenv("LOCALAPPDATA", filepath.Join(sentinel, "local"))
				t.Setenv("TEMP", filepath.Join(sentinel, "temp"))
				t.Setenv("TMP", filepath.Join(sentinel, "tmp"))
				for p, d := range knownTargets {
					watchedRoots[p] = d
				}
			} else {
				t.Setenv("HOME", filepath.Join(sentinel, "home"))
				t.Setenv("CFFIXED_USER_HOME", filepath.Join(sentinel, "home"))
				t.Setenv("XDG_CONFIG_HOME", filepath.Join(sentinel, ".config"))
				t.Setenv("XDG_CACHE_HOME", filepath.Join(sentinel, ".cache"))
				t.Setenv("XDG_DATA_HOME", filepath.Join(sentinel, ".local", "share"))
				t.Setenv("XDG_STATE_HOME", filepath.Join(sentinel, ".local", "state"))
				t.Setenv("TMPDIR", filepath.Join(sentinel, "tmp"))
			}

			if err := verifyWatchedRootsContained(profileRoot, knownTargets); err != nil {
				t.Fatalf("before-walk physical containment refused: %v", err)
			}
			before, err := snapshotWatchedRoots(watchedRoots)
			if err != nil {
				t.Fatal(err)
			}
			runPageInOneEngine(t, found.engine, found.path, page, nil, nil, 0, 0, 0)
			if err := verifyWatchedRootsContained(profileRoot, knownTargets); err != nil {
				t.Fatalf("after-walk physical containment refused: %v", err)
			}
			after, err := snapshotWatchedRoots(watchedRoots)
			if err != nil {
				t.Fatal(err)
			}
			if changed := diffSnapshots(before, after); len(changed) != 0 {
				t.Fatalf("the browser wrote outside its own run directory: %v", changed)
			}
		})
	}
	if !ran {
		t.Skip("no engine with isolated home env is installed")
	}
}

type failureRecorder struct {
	testing.TB
	failed string
}

func (r *failureRecorder) Fatalf(format string, args ...any) {
	r.failed = fmt.Sprintf(format, args...)
	runtime.Goexit()
}

func TestABrowserGoneBeforeThePageReportsFailsInItsOwnWords(t *testing.T) {
	for _, c := range []struct {
		name     string
		args     []string
		inertFor time.Duration
	}{
		{"a page that must report", standInArgs("fail-stderr", "Could not find profile folder."), 0},
		{"a page that must stay inert", standInArgs("fail-stderr", "Could not find profile folder."), time.Hour},
		{"a handed-off descendant that exits during an inert wait", standInArgs("handoff-then-exit", "Could not find profile folder.", "200ms"), time.Hour},
	} {
		t.Run(c.name, func(t *testing.T) {
			gone := browserEngine{
				name: "gone-at-start",
				args: func(profileDir, url string) []string {
					return c.args
				},
			}
			rec := &failureRecorder{TB: t}
			done := make(chan struct{})
			go func() {
				defer close(done)
				runServerInOneEngine(rec, gone, os.Args[0], "http://127.0.0.1:1/", make(chan string), 0, 0, c.inertFor)
			}()
			select {
			case <-done:
			case <-time.After(15 * time.Second):
				t.Fatalf("browser group exit was not noticed within 15s (inertFor=%s)", c.inertFor)
			}
			if !strings.Contains(rec.failed, "exit status 1") || !strings.Contains(rec.failed, "Could not find profile folder.") {
				t.Fatalf("a browser that exited at its start was reported as %q", rec.failed)
			}
		})
	}
	t.Run("a legitimate handoff whose descendant reports after first process exits", func(t *testing.T) {
		sawExit := make(chan struct{})
		handoff := browserEngine{
			name: "handoff-reports",
			args: func(profileDir, url string) []string {
				return standInArgs("handoff-then-exit", "launcher exited after handoff", "5s")
			},
			onFirstExitWhileRunning: func(func() bool) { close(sawExit) },
		}
		results := make(chan string, 1)
		rec := &failureRecorder{TB: t}
		done := make(chan struct{})
		go func() {
			defer close(done)
			runServerInOneEngine(rec, handoff, os.Args[0], "http://127.0.0.1:1/", results, 0, 0, 0)
		}()
		select {
		case <-sawExit:
		case <-time.After(15 * time.Second):
			t.Fatal("runner did not observe first-process exit while descendant remained alive")
		}
		results <- "OK"
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			t.Fatal("legitimate handoff run did not finish after reporting OK")
		}
		if rec.failed != "" {
			t.Fatalf("legitimate handoff that reported OK failed as %q", rec.failed)
		}
	})
	t.Run("inert silence deadline rejects a browser group that died before settled", func(t *testing.T) {
		sawExit := make(chan func() bool, 1)
		settledCh := make(chan time.Time, 1)
		handoff := browserEngine{
			name: "dead-at-settled",
			args: func(profileDir, url string) []string {
				return standInArgs("handoff-then-exit", "Could not find profile folder.", "150ms")
			},
			onFirstExitWhileRunning: func(running func() bool) { sawExit <- running },
			groupPollInterval:       time.Hour,
			settledCh:               settledCh,
		}
		rec := &failureRecorder{TB: t}
		done := make(chan struct{})
		go func() {
			defer close(done)
			runServerInOneEngine(rec, handoff, os.Args[0], "http://127.0.0.1:1/", make(chan string), 0, 0, time.Hour)
		}()
		var running func() bool
		select {
		case running = <-sawExit:
		case <-time.After(15 * time.Second):
			t.Fatal("runner did not observe first-process exit while descendant remained alive")
		}
		deadline := time.Now().Add(15 * time.Second)
		for running() {
			if time.Now().After(deadline) {
				t.Fatal("handed-off descendant did not exit within 15s")
			}
			time.Sleep(15 * time.Millisecond)
		}
		settledCh <- time.Now()
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			t.Fatal("run did not finish after settled fired on dead group")
		}
		if !strings.Contains(rec.failed, "exit status 1") || !strings.Contains(rec.failed, "Could not find profile folder.") {
			t.Fatalf("dead group at inert deadline was reported as %q", rec.failed)
		}
	})
	t.Run("inert silence deadline rejects an already-queued report", func(t *testing.T) {
		sawExit := make(chan struct{})
		settledCh := make(chan time.Time, 1)
		results := make(chan string, 1)
		settledEntered := false
		handoff := browserEngine{
			name: "reported-at-settled",
			args: func(profileDir, url string) []string {
				return standInArgs("handoff-then-exit", "launcher exited", "5s")
			},
			onFirstExitWhileRunning: func(func() bool) { close(sawExit) },
			beforeSettledCheck: func() {
				settledEntered = true
				results <- "RAN"
			},
			groupPollInterval: time.Hour,
			settledCh:         settledCh,
		}
		rec := &failureRecorder{TB: t}
		done := make(chan struct{})
		go func() {
			defer close(done)
			runServerInOneEngine(rec, handoff, os.Args[0], "http://127.0.0.1:1/", results, 0, 0, time.Hour)
		}()
		select {
		case <-sawExit:
		case <-time.After(15 * time.Second):
			t.Fatal("runner did not observe handoff")
		}
		settledCh <- time.Now()
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			t.Fatal("run did not finish after settled fired with pending report")
		}
		if !settledEntered {
			t.Fatal("settled branch did not execute")
		}
		if !strings.Contains(rec.failed, `expected to be INERT reported "RAN"`) {
			t.Fatalf("pending report at inert deadline was reported as %q", rec.failed)
		}
	})
	t.Run("inert silence deadline rejects inconclusive group liveness", func(t *testing.T) {
		sawExit := make(chan struct{})
		settledCh := make(chan time.Time, 1)
		handoff := browserEngine{
			name: "inconclusive-at-settled",
			args: func(profileDir, url string) []string {
				return standInArgs("handoff-then-exit", "launcher exited", "5s")
			},
			onFirstExitWhileRunning: func(func() bool) { close(sawExit) },
			checkRunningOverride: func() (bool, error) {
				return false, fmt.Errorf("synthetic group inspection failure")
			},
			groupPollInterval: time.Hour,
			settledCh:         settledCh,
		}
		rec := &failureRecorder{TB: t}
		done := make(chan struct{})
		go func() {
			defer close(done)
			runServerInOneEngine(rec, handoff, os.Args[0], "http://127.0.0.1:1/", make(chan string), 0, 0, time.Hour)
		}()
		select {
		case <-sawExit:
		case <-time.After(15 * time.Second):
			t.Fatal("runner did not observe handoff")
		}
		settledCh <- time.Now()
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			t.Fatal("run did not finish after settled fired with group inspection error")
		}
		if !strings.Contains(rec.failed, "could not verify browser group was still running at inert deadline") ||
			!strings.Contains(rec.failed, "synthetic group inspection failure") {
			t.Fatalf("inconclusive group liveness at inert deadline was reported as %q", rec.failed)
		}
	})
}

func raiseBrowserFiles() string {
	if why := browsertest.RaiseOpenFiles(); why != "" {
		return why + "; "
	}
	return ""
}

func runPageInEnginesAtSize(t *testing.T, page string, modules map[string][]byte, w, h int) {
	t.Helper()

	engines := resolveEngines(t)
	if len(engines) == 0 {
		skipWithoutEngines(t)
	}

	for _, found := range engines {
		found := found
		t.Run(found.engine.name, func(t *testing.T) {
			runPageInOneEngine(t, found.engine, found.path, page, modules, nil, w, h, 0)
		})
	}
}

func stubModule(names ...string) []byte {
	var b strings.Builder
	for _, n := range names {
		fmt.Fprintf(&b, "export const %s = () => {};\n", n)
	}
	return []byte(b.String())
}

func utilStub(stub string) []byte {
	src, err := staticFS.ReadFile("static/util.js")
	if err != nil {
		panic(err)
	}
	const marker = "export function bytes("
	i := strings.Index(string(src), marker)
	if i < 0 {
		panic("util.js has no shared-helpers line for utilStub")
	}
	return []byte(stub + "\n" + string(src[i:]))
}

const wsRecordingStub = `export const __sent = [];
export const __queried = [];
let __n = 0;
export function send(m) { __sent.push(m); return 'req-' + (++__n); }
export function query(t, a) { __queried.push([t, a]); return ''; }
export function connect() {}
export function wsReady() { return true; }
export function wake() {}
export function __reset() { __sent.length = 0; __queried.length = 0; __n = 0; }
`

func TestBrowserEngineCoverage(t *testing.T) {
	engines := resolveEngines(t)
	if len(engines) == 0 {
		skipWithoutEngines(t)
	}
	for _, found := range engines {
		t.Logf("engine available: %-14s %s", found.engine.name, found.path)
	}
	seenWebKit := false
	for _, found := range engines {
		if strings.HasPrefix(found.engine.name, "webkit") {
			seenWebKit = true
		}
	}
	if !seenWebKit {
		t.Logf("engine MISSING: webkit (Safari, the iPhone shell) — set AII_PLAYWRIGHT_DIR to a folder " +
			"with playwright-core and its WebKit build; until then WebKit-specific defects are covered by static review only")
	}
}
