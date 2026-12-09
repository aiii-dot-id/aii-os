package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/aiii-dot-id/aii-os/internal/browsertest"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
)

func resolveChromeOrErr(rawEnv string, find func(string) (string, []string)) (bin, skipWhy string, err error) {
	named := browsertest.ParseEngines(rawEnv)
	if len(named) > 0 {
		knownList := strings.Join(browsertest.KnownEngines(), ", ")
		var unknown []string
		var wantBlink []string
		seenBlink := map[string]bool{}
		for _, name := range named {
			if !browsertest.Known(name) {
				unknown = append(unknown, fmt.Sprintf("%s: unknown browser engine (known: %s)", name, knownList))
				continue
			}
			if (name == browsertest.Chrome || name == browsertest.Edge) && !seenBlink[name] {
				seenBlink[name] = true
				wantBlink = append(wantBlink, name)
			}
		}
		if len(unknown) > 0 {
			return "", "", fmt.Errorf("AII_BROWSER_ENGINES=%q: named browser engine did not resolve: %s", rawEnv, strings.Join(unknown, "; "))
		}
		if len(wantBlink) == 0 {
			return "", browsertest.Chrome + " is not among AII_BROWSER_ENGINES=" + rawEnv, nil
		}
		var misses []string
		for _, engine := range wantBlink {
			bin, looked := find(engine)
			if bin != "" {
				return bin, "", nil
			}
			reason := strings.TrimSpace(strings.Join(looked, ", "))
			if reason == "" {
				reason = "resolver returned no search locations"
			}
			misses = append(misses, fmt.Sprintf("%s: did not resolve (%s)", engine, reason))
		}
		return "", "", fmt.Errorf("AII_BROWSER_ENGINES=%q: named browser engine did not resolve: %s", rawEnv, strings.Join(misses, "; "))
	}
	var allLooked []string
	for _, engine := range []string{browsertest.Chrome, browsertest.Edge} {
		bin, looked := find(engine)
		if bin != "" {
			return bin, "", nil
		}
		if len(looked) > 0 {
			allLooked = append(allLooked, engine+": "+strings.Join(looked, ", "))
		}
	}
	return "", "looked: " + strings.Join(allLooked, "; "), nil
}

func needChromeWith(t testing.TB, rawEnv string, find func(string) (string, []string)) string {
	t.Helper()
	bin, skipWhy, err := resolveChromeOrErr(rawEnv, find)
	if err != nil {
		t.Fatalf("%v", err)
	}
	if bin == "" {
		t.Skip("no Chrome or Chromium to drive — the journey needs Chrome's debug protocol; " + skipWhy)
	}
	return bin
}

func needChrome(t testing.TB) string {
	t.Helper()
	return needChromeWith(t, os.Getenv("AII_BROWSER_ENGINES"), browsertest.Find)
}

type cdp struct {
	conn     *websocket.Conn
	seq      int
	trace    func([]byte)
	attached map[string]bool
}

type cdpResponse struct {
	ID     int `json:"id"`
	Result struct {
		Result struct {
			Type  string          `json:"type"`
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text      string `json:"text"`
			Exception *struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
	} `json:"result"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func (c *cdp) command(method string, params map[string]any, budget time.Duration) (json.RawMessage, error) {
	c.seq++
	id := c.seq
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	req, err := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
	if err != nil {
		return nil, err
	}
	if err = c.conn.Write(ctx, websocket.MessageText, req); err != nil {
		return nil, err
	}
	for {
		_, data, err := c.conn.Read(ctx)
		if err != nil {
			return nil, err
		}
		if c.trace != nil {
			c.trace(data)
		}
		c.noteTargetEvent(data)
		var response struct {
			ID     int             `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(data, &response) != nil || response.ID != id {
			continue
		}
		if response.Error != nil {
			return nil, fmt.Errorf("%s: %s", method, response.Error.Message)
		}
		return response.Result, nil
	}
}

func (c *cdp) eval(expr string, awaitPromise bool, budget time.Duration) (string, error) {
	c.seq++
	id := c.seq
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	req, err := json.Marshal(map[string]any{
		"id":     id,
		"method": "Runtime.evaluate",
		"params": map[string]any{
			"expression":    expr,
			"returnByValue": true,
			"awaitPromise":  awaitPromise,
		},
	})
	if err != nil {
		return "", err
	}
	if err := c.conn.Write(ctx, websocket.MessageText, req); err != nil {
		return "", fmt.Errorf("cdp write: %w", err)
	}
	for {
		_, data, err := c.conn.Read(ctx)
		if err != nil {
			return "", fmt.Errorf("cdp read: %w", err)
		}
		if c.trace != nil {
			c.trace(data)
		}
		c.noteTargetEvent(data)
		var resp cdpResponse
		if json.Unmarshal(data, &resp) != nil || resp.ID != id {
			continue
		}
		if resp.Error != nil {
			return "", fmt.Errorf("cdp: %s", resp.Error.Message)
		}
		if ex := resp.Result.ExceptionDetails; ex != nil {
			detail := ex.Text
			if ex.Exception != nil && ex.Exception.Description != "" {
				detail = ex.Exception.Description
			}
			return "", fmt.Errorf("page threw: %s", detail)
		}
		var value string
		if len(resp.Result.Result.Value) > 0 {
			if json.Unmarshal(resp.Result.Result.Value, &value) != nil {
				value = string(resp.Result.Result.Value)
			}
		}
		return value, nil
	}
}

func awaitJS(predicateBody string, timeoutMs int) string {
	return `new Promise(resolve => {
  const t0 = Date.now();
  let last = '';
  (function poll() {
    let v = null;
    try { v = (function() { ` + predicateBody + ` })(); } catch (e) { last = 'threw: ' + e.message; }
    if (v !== null && v !== undefined) return resolve(String(v));
    if (Date.now() - t0 > ` + fmt.Sprint(timeoutMs) + `) return resolve('TIMEOUT ' + last + ' PAGE ' + JSON.stringify({url:document.URL,title:document.title,ready:document.readyState,body:document.body&&document.body.outerHTML.slice(0,16000),resources:performance.getEntriesByType('resource').map(x=>({name:x.name,responseStatus:x.responseStatus,duration:x.duration}))}));
    setTimeout(poll, 100);
  })();
})`
}

func (c *cdp) evalRetry(expr string, awaitPromise bool, budget time.Duration, attempts int) (string, error) {
	var lastErr error
	for i := 0; i < attempts; i++ {
		v, err := c.eval(expr, awaitPromise, budget)
		if err == nil {
			return v, nil
		}
		lastErr = err
		time.Sleep(time.Second)
	}
	return "", lastErr
}

func sendProjectAct(t *testing.T, conn *websocket.Conn, reqID string, p map[string]any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := wsjsonWrite(ctx, conn, map[string]any{
		"type": "project", "request_id": reqID, "project": p,
	}); err != nil {
		t.Fatalf("send project act: %v", err)
	}
}

func openInChrome(t *testing.T, chrome, origin, path string) *cdp {
	t.Helper()
	profile, err := os.MkdirTemp("", "aii-journey-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(profile) })

	chromeTemp, err := browsertest.ChromeTemp(browsertest.ChromeTempParent())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(chromeTemp); err != nil {
			t.Errorf("Chrome's temporary directory was not removed: %v", err)
		}
	})
	cmd := exec.Command(chrome,
		"--headless=new", "--no-sandbox", "--disable-gpu",
		"--no-first-run", "--no-default-browser-check",
		"--disable-extensions", "--disable-background-networking",
		"--remote-debugging-port=0", "--remote-allow-origins=*",

		"--window-size=1280,900",

		"--ignore-certificate-errors",
		"--user-data-dir="+profile,
		"about:blank",
	)

	logDir := os.Getenv("AII_NATIVE_BROWSER_EVIDENCE")
	if logDir == "" {
		logDir = t.TempDir()
	}
	stem := strings.ReplaceAll(t.Name(), "/", "_") + fmt.Sprint(time.Now().UnixNano())
	browserLogPath := filepath.Join(logDir, stem+"-chrome.log")
	browserLog, err := os.OpenFile(browserLogPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	eventLogPath := filepath.Join(logDir, stem+"-cdp.jsonl")
	eventLog, err := os.OpenFile(eventLogPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		browserLog.Close()
		t.Fatal(err)
	}
	cmd.Stdout = browserLog
	cmd.Stderr = browserLog
	t.Logf("owned browser diagnostics: %s %s", browserLogPath, eventLogPath)
	t.Cleanup(func() {
		browserLog.Close()
		eventLog.Close()
		if t.Failed() {
			for _, p := range []string{browserLogPath, eventLogPath} {
				f, err := os.Open(p)
				if err != nil {
					t.Logf("read browser diagnostics %s: %v", p, err)
					continue
				}
				info, err := f.Stat()
				if err != nil {
					f.Close()
					t.Logf("stat browser diagnostics %s: %v", p, err)
					continue
				}
				b := make([]byte, min(info.Size(), 16000))
				n, _ := f.ReadAt(b, max(0, info.Size()-int64(len(b))))
				f.Close()
				t.Logf("%s: %s", p, b[:n])
			}
		}
	})

	cmd.Env = append(journeyBrowserEnv(t, profile), "TMPDIR="+chromeTemp)
	exited, running, stopBrowser, err := startJourneyBrowser(t, cmd)
	if err != nil {
		t.Fatalf("chrome start: %v", err)
	}
	t.Cleanup(func() {
		if err := stopBrowser(); err != nil {
			t.Errorf("chrome cleanup: %v", err)
		}
	})

	debugPort, _, err := browsertest.ReadDevToolsActivePort(profile, exited, running, 20*time.Second)
	if err != nil {
		t.Fatalf("chrome DevToolsActivePort: %v", err)
	}

	var wsURL string
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) && wsURL == "" {
		resp, err := http.Get("http://127.0.0.1:" + debugPort + "/json/list")
		if err == nil {
			var targets []struct {
				Type                 string `json:"type"`
				URL                  string `json:"url"`
				WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
			}
			if json.NewDecoder(resp.Body).Decode(&targets) == nil {
				pages := 0
				for _, tg := range targets {
					if tg.Type == "page" {
						pages++
						wsURL = tg.WebSocketDebuggerURL
					}
				}
				if pages > 1 {
					t.Fatalf("fresh owned browser has %d page targets; refusing ambiguous navigation: %+v", pages, targets)
				}
			}
			resp.Body.Close()
		}
		if wsURL == "" {
			time.Sleep(200 * time.Millisecond)
		}
	}
	if wsURL == "" {
		t.Fatal("debug target for the dashboard page never appeared")
	}
	dialCtx, dialCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer dialCancel()
	conn, _, err := websocket.Dial(dialCtx, wsURL, nil)
	if err != nil {
		t.Fatalf("cdp dial: %v", err)
	}
	t.Cleanup(func() { conn.Close(websocket.StatusNormalClosure, "") })
	conn.SetReadLimit(1 << 20)

	page := &cdp{conn: conn}
	page.trace = func(data []byte) {
		var e struct {
			Method string `json:"method"`
			Params struct {
				Type    string `json:"type"`
				Request struct {
					URL string `json:"url"`
				} `json:"request"`
			} `json:"params"`
		}
		if json.Unmarshal(data, &e) != nil {
			return
		}
		switch e.Method {
		case "Page.frameNavigated", "Page.frameStoppedLoading", "Page.lifecycleEvent", "Network.loadingFailed":
			eventLog.Write(append(data, '\n'))
		case "Network.requestWillBeSent":
			b, _ := json.Marshal(map[string]string{"method": e.Method, "type": e.Params.Type, "url": e.Params.Request.URL})
			eventLog.Write(append(b, '\n'))
		}
	}
	for _, method := range []string{"Page.enable", "Network.enable"} {
		if _, err := page.command(method, map[string]any{}, 5*time.Second); err != nil {
			t.Fatalf("%s: %v", method, err)
		}
	}
	destination := origin + path
	target, err := url.Parse(destination)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := page.command("Page.navigate", map[string]any{"url": destination}, 10*time.Second)
	if err != nil {
		t.Fatalf("explicit dashboard navigation: %v", err)
	}
	var nav struct {
		FrameID    string `json:"frameId"`
		ErrorText  string `json:"errorText"`
		IsDownload bool   `json:"isDownload"`
	}
	if json.Unmarshal(raw, &nav) != nil || nav.FrameID == "" || nav.ErrorText != "" || nav.IsDownload {
		t.Fatalf("dashboard navigation refused: %s", raw)
	}
	t.Logf("one explicit Page.navigate to %s acknowledged: %s", destination, raw)

	deadline = time.Now().Add(20 * time.Second)
	var document string
	for time.Now().Before(deadline) {
		document, err = page.eval(`JSON.stringify({url:document.URL,origin:location.origin,title:document.title,ready:document.readyState})`, false, 5*time.Second)
		var state struct {
			URL    string `json:"url"`
			Origin string `json:"origin"`
			Ready  string `json:"ready"`
		}
		if err == nil && json.Unmarshal([]byte(document), &state) == nil && state.Origin == origin && (state.Ready == "interactive" || state.Ready == "complete") {
			committed, parseErr := url.Parse(state.URL)
			if parseErr == nil && committed.Path == target.Path && committed.RawQuery == target.RawQuery && (target.Fragment == "" || committed.Fragment == target.Fragment) {
				return page
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("dashboard document never committed: %s (%v)", document, err)
	return nil
}

func TestProjectsJourneyInARealBrowser(t *testing.T) {
	chrome := needChrome(t)
	t.Log("coverage limit, named: this journey drives Blink only; Gecko render " +
		"parity is covered by the fixture browser tests, the JOIN is Chrome-only")

	dir := t.TempDir()
	keyPath, ledgerPath, dbPath := birthFixture(t, dir, "Journey")
	cfg := safebootConfig(t, dir, "Journey", keyPath, ledgerPath, dbPath)
	cfg.Dashboard.Port = 0
	a := New(cfg)
	if err := startLiveForTest(a); err != nil {
		t.Fatalf("startLive: %v", err)
	}
	t.Cleanup(func() { stopApp(t, a) })
	origin := a.dashboard.Origin()
	t.Logf("dashboard at %s", origin)

	opWin := dialWSS(t, origin)
	sendProjectAct(t, opWin, "journey-create", map[string]any{
		"action": "create", "name": "project-menu",
	})
	created := readUntil(t, opWin, func(m *dashboard.ServerMessage) bool {
		return m.Type == "projects" && m.RequestID == "journey-create"
	})
	if len(created.Projects) != 1 {
		t.Fatalf("after create: %d projects, want 1", len(created.Projects))
	}
	projID := created.Projects[0].ID
	if created.Projects[0].Name != "project-menu" {
		t.Fatalf("created name = %q", created.Projects[0].Name)
	}

	page := openInChrome(t, chrome, origin, "/#/projects")

	dockState, err := page.evalRetry(awaitJS(`
    const items = document.querySelectorAll('#dock .dock-item[data-id]');
    const names = Array.from(items).map(el => (el.querySelector('.b-name')||{textContent:''}).textContent);
    last = 'dock names: [' + names.join(',') + ']';
    if (names.length === 1 && names[0] === 'project-menu') return last;
    return null;
  `, 20000), true, 30*time.Second, 5)
	if err != nil {
		t.Fatalf("dock await: %v", err)
	}
	if strings.HasPrefix(dockState, "TIMEOUT") {
		t.Fatalf("dock never rendered the created project from the live payload: %s", dockState)
	}
	t.Logf("dock rendered: %s", dockState)

	if _, err := page.eval(
		`document.querySelector('#dock .dock-item[data-id="`+projID+`"]').click(); 'clicked'`,
		false, 10*time.Second); err != nil {
		t.Fatalf("bubble click: %v", err)
	}

	activeState, err := page.evalRetry(awaitJS(`
    const el = document.querySelector('#dock .dock-item.active[data-id="`+projID+`"]');
    last = 'active-marked item: ' + (el ? 'present' : 'absent') + ', hash: ' + location.hash;
    if (el && location.hash === '#/projects/`+projID+`') return last;
    return null;
  `, 15000), true, 25*time.Second, 3)
	if err != nil {
		t.Fatalf("active-mark await: %v", err)
	}
	if strings.HasPrefix(activeState, "TIMEOUT") {
		t.Fatalf("click did not round-trip to an active mark + address: %s", activeState)
	}
	t.Logf("select round-tripped: %s", activeState)

	if got := a.store.ActiveProjectID(); got != projID {
		t.Fatalf("store.ActiveProjectID() = %q, want %q — the DOM said selected but the store disagrees", got, projID)
	}

	if _, err := page.eval(`location.hash = '#/settings'; 'nav'`, false, 10*time.Second); err != nil {
		t.Fatalf("nav to Status: %v", err)
	}

	statusState, err := page.evalInFrame("/built-in-sections/status/", awaitJS(`
    const line = id => ((document.querySelector('[data-block="' + id + '"] .status__line') || {}).textContent || '');
    const haveWorking = line('continuity').indexOf('Working on project-menu.') !== -1;
    const haveNoSession = line('flow').indexOf('is waiting for you') !== -1;
    last = 'working-on: ' + haveWorking + ', no-session: ' + haveNoSession + ' (' + line('continuity') + ' / ' + line('flow') + ')';
    if (haveWorking && haveNoSession) return last;
    return null;
  `, 15000), 25*time.Second)
	if err != nil {
		t.Fatalf("Status await: %v", err)
	}
	if strings.HasPrefix(statusState, "TIMEOUT") {
		t.Fatalf("Status never spoke both facts: %s", statusState)
	}
	t.Logf("Status: %s", statusState)

	if _, err := page.eval(`location.reload(); 'reloading'`, false, 10*time.Second); err != nil {
		t.Fatalf("reload: %v", err)
	}
	reloadState, err := page.evalRetry(awaitJS(`
    const line = ((document.querySelector('[data-block="continuity"] .status__line') || {}).textContent || '');
    last = 'post-reload Status says: ' + line;
    if (line.indexOf('Working on project-menu.') !== -1) return last;
    return null;
  `, 20000), true, 30*time.Second, 5)
	if err != nil {
		t.Fatalf("post-reload await: %v", err)
	}
	if strings.HasPrefix(reloadState, "TIMEOUT") {
		t.Fatalf("focus did not survive the cold load end to end: %s", reloadState)
	}
	t.Logf("cold load kept the focus: %s", reloadState)

	if _, err := page.eval(`location.hash = '#/projects/`+projID+`'; 'nav'`, false, 10*time.Second); err != nil {
		t.Fatalf("nav to the project: %v", err)
	}
	leaveState, err := page.evalRetry(awaitJS(`
    const leave = document.getElementById('proj-leave');
    last = 'leave: ' + (leave ? 'present' : 'absent') + ', hash: ' + location.hash;
    if (leave && location.hash === '#/projects/`+projID+`') { leave.click(); return last; }
    return null;
  `, 15000), true, 25*time.Second, 3)
	if err != nil {
		t.Fatalf("leave await: %v", err)
	}
	if strings.HasPrefix(leaveState, "TIMEOUT") {
		t.Fatalf("the project's page never offered Work outside projects: %s", leaveState)
	}
	outsideState, err := page.evalRetry(awaitJS(`
    const work = document.getElementById('proj-work'), leave = document.getElementById('proj-leave');
    last = 'continue: ' + (work ? work.textContent : 'absent') + ', leave: ' + (leave ? 'present' : 'absent') + ', hash: ' + location.hash;
    if (work && !leave && location.hash === '#/projects/`+projID+`') return last;
    return null;
  `, 15000), true, 25*time.Second, 3)
	if err != nil {
		t.Fatalf("outside await: %v", err)
	}
	if strings.HasPrefix(outsideState, "TIMEOUT") {
		t.Fatalf("the host's answer to Work outside projects never reached the page: %s", outsideState)
	}
	if got := a.store.ActiveProjectID(); got != "" {
		t.Fatalf("after Work outside projects, store.ActiveProjectID() = %q, want none", got)
	}
	t.Logf("worked in by no one: %s", outsideState)

	if _, err := page.eval(`document.getElementById('proj-work').click(); 'clicked'`, false, 10*time.Second); err != nil {
		t.Fatalf("continue click: %v", err)
	}
	homeState, err := page.evalRetry(awaitJS(`
    const chat = document.getElementById('view-chat'), line = document.getElementById('reply-project');
    const shown = !!chat && chat.classList.contains('on');
    const named = !!line && !line.hidden && line.textContent.indexOf('project-menu') !== -1;
    last = 'chat: ' + shown + ', hash: ' + location.hash + ', line: ' + (line ? JSON.stringify(line.textContent) + ' hidden=' + line.hidden : 'absent');
    if (shown && location.hash === '#/chat' && named) return last;
    return null;
  `, 15000), true, 25*time.Second, 3)
	if err != nil {
		t.Fatalf("chat await: %v", err)
	}
	if strings.HasPrefix(homeState, "TIMEOUT") {
		t.Fatalf("Continue did not reach the conversation with the project worked in: %s", homeState)
	}
	if got := a.store.ActiveProjectID(); got != projID {
		t.Fatalf("after Continue, store.ActiveProjectID() = %q, want %q", got, projID)
	}
	t.Logf("Continue went Home: %s", homeState)
}
