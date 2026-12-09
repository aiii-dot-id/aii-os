package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/browsertest"
	"github.com/coder/websocket"
)

type sizeHolder interface {
	open(url string, w, h int) error

	size() (int, int, error)
	close()
}

const channelBudget = 60 * time.Second

func heldSize(holder sizeHolder, engine string, w, h int) error {
	gw, gh, err := holder.size()
	if err != nil {
		return fmt.Errorf("%s: the page's size could not be read: %w", engine, err)
	}
	if gw != w || gh != h {
		return fmt.Errorf("%s: the rig asked for a page %dx%d and the page is %dx%d", engine, w, h, gw, gh)
	}
	return nil
}

func devtoolsPort(cmd *exec.Cmd, output string) (func(<-chan struct{}, func() bool) (sizeHolder, error), func(), error) {
	cmd.Args = append([]string{cmd.Args[0], "--remote-debugging-port=0"}, cmd.Args[1:]...)
	profileDir := filepath.Join(filepath.Dir(output), "profile")
	return func(exited <-chan struct{}, running func() bool) (sizeHolder, error) {
		port, wsPath, err := browsertest.ReadDevToolsActivePort(profileDir, exited, running, channelBudget)
		if err != nil {
			return nil, err
		}
		addr := "ws://127.0.0.1:" + port + wsPath
		dialCtx, dialCancel := context.WithTimeout(context.Background(), channelBudget)
		defer dialCancel()
		conn, _, err := websocket.Dial(dialCtx, addr, nil)
		if err != nil {
			return nil, fmt.Errorf("DevTools at %s: %w", addr, err)
		}
		conn.SetReadLimit(1 << 20)
		ctx, cancel := context.WithCancel(context.Background())
		c := &cdp{
			conn:    conn,
			ctx:     ctx,
			cancel:  cancel,
			waiting: map[int]chan cdpMessage{},
			pages:   map[string]string{},
			events:  make(chan cdpMessage, 64),
		}
		if runtime.GOOS == "windows" {
			c.tz = os.Getenv("TZ")
		}
		go c.read()
		go c.letGo()
		return c, nil
	}, func() {}, nil
}

type cdpMessage struct {
	ID        int             `json:"id,omitempty"`
	Method    string          `json:"method,omitempty"`
	Params    json.RawMessage `json:"params,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type cdp struct {
	conn   *websocket.Conn
	ctx    context.Context
	cancel context.CancelFunc
	wmu    sync.Mutex
	events chan cdpMessage

	mu      sync.Mutex
	next    int
	waiting map[int]chan cdpMessage
	w, h    int
	pages   map[string]string
	page    string
	gone    error
	tz      string
}

func (c *cdp) read() {
	for {
		_, raw, err := c.conn.Read(c.ctx)
		if err != nil {
			c.mu.Lock()
			c.gone = fmt.Errorf("the devtools socket closed: %w", err)
			for id, ch := range c.waiting {
				close(ch)
				delete(c.waiting, id)
			}
			c.mu.Unlock()
			close(c.events)
			return
		}
		var m cdpMessage
		if json.Unmarshal(raw, &m) != nil {
			continue
		}
		if m.ID != 0 {
			c.mu.Lock()
			ch := c.waiting[m.ID]
			delete(c.waiting, m.ID)
			c.mu.Unlock()
			if ch != nil {
				ch <- m
			}
			continue
		}
		if m.Method == "Target.attachedToTarget" {
			c.events <- m
		}
	}
}

func (c *cdp) call(method string, params any, session string) (json.RawMessage, error) {
	c.mu.Lock()
	if c.gone != nil {
		c.mu.Unlock()
		return nil, c.gone
	}
	c.next++
	id := c.next
	ch := make(chan cdpMessage, 1)
	c.waiting[id] = ch
	c.mu.Unlock()
	b, err := json.Marshal(struct {
		ID        int    `json:"id"`
		Method    string `json:"method"`
		Params    any    `json:"params"`
		SessionID string `json:"sessionId,omitempty"`
	}{id, method, params, session})
	if err != nil {
		return nil, err
	}
	writeCtx, writeCancel := context.WithTimeout(c.ctx, channelBudget)
	c.wmu.Lock()
	err = c.conn.Write(writeCtx, websocket.MessageText, b)
	c.wmu.Unlock()
	writeCancel()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", method, err)
	}
	select {
	case m, ok := <-ch:
		if !ok {
			return nil, fmt.Errorf("%s: the devtools socket closed", method)
		}
		if m.Error != nil {
			return nil, fmt.Errorf("%s: %s", method, m.Error.Message)
		}
		return m.Result, nil
	case <-time.After(channelBudget):
		return nil, fmt.Errorf("%s: no answer in %s", method, channelBudget)
	}
}

func (c *cdp) letGo() {
	for m := range c.events {
		var a struct {
			SessionID  string `json:"sessionId"`
			TargetInfo struct {
				TargetID string `json:"targetId"`
				Type     string `json:"type"`
			} `json:"targetInfo"`
			Waiting bool `json:"waitingForDebugger"`
		}
		if json.Unmarshal(m.Params, &a) != nil {
			continue
		}
		go func() {
			if a.TargetInfo.Type == "page" {
				c.mu.Lock()
				c.pages[a.TargetInfo.TargetID] = a.SessionID
				w, h := c.w, c.h
				c.mu.Unlock()
				if w > 0 {
					_, _ = c.call("Emulation.setDeviceMetricsOverride", map[string]any{"width": w, "height": h, "deviceScaleFactor": 1, "mobile": false}, a.SessionID)
				}
				if c.tz != "" {
					_, _ = c.call("Emulation.setTimezoneOverride", map[string]any{"timezoneId": c.tz}, a.SessionID)
				}
			}
			if a.Waiting {
				_, _ = c.call("Runtime.runIfWaitingForDebugger", map[string]any{}, a.SessionID)
			}
		}()
	}
}

func (c *cdp) open(url string, w, h int) error {
	c.mu.Lock()
	c.w, c.h = w, h
	c.mu.Unlock()

	filter := []map[string]any{{"type": "tab", "exclude": true}, {}}
	if _, err := c.call("Target.setAutoAttach", map[string]any{"autoAttach": true, "waitForDebuggerOnStart": true, "flatten": true, "filter": filter}, ""); err != nil {
		return err
	}
	res, err := c.call("Target.getTargets", map[string]any{}, "")
	if err != nil {
		return err
	}
	var targets struct {
		Infos []struct {
			TargetID string `json:"targetId"`
			Type     string `json:"type"`
		} `json:"targetInfos"`
	}
	if err := json.Unmarshal(res, &targets); err != nil {
		return err
	}
	res, err = c.call("Target.createTarget", map[string]any{"url": url}, "")
	if err != nil {
		return err
	}
	var created struct {
		TargetID string `json:"targetId"`
	}
	if err := json.Unmarshal(res, &created); err != nil {
		return err
	}
	c.mu.Lock()
	c.page = created.TargetID
	c.mu.Unlock()

	for _, t := range targets.Infos {
		if t.Type == "page" && t.TargetID != created.TargetID {
			_, _ = c.call("Target.closeTarget", map[string]any{"targetId": t.TargetID}, "")
		}
	}
	return nil
}

func (c *cdp) size() (int, int, error) {
	c.mu.Lock()
	session := c.pages[c.page]
	c.mu.Unlock()
	if session == "" {
		return 0, 0, errors.New("the page never attached to the devtools pipe")
	}
	res, err := c.call("Runtime.evaluate", map[string]any{"expression": "[innerWidth, innerHeight]", "returnByValue": true}, session)
	if err != nil {
		return 0, 0, err
	}
	var v struct {
		Result struct {
			Value []int `json:"value"`
		} `json:"result"`
	}
	if err := json.Unmarshal(res, &v); err != nil || len(v.Result.Value) != 2 {
		return 0, 0, fmt.Errorf("Runtime.evaluate answered %s", res)
	}
	return v.Result.Value[0], v.Result.Value[1], nil
}

func (c *cdp) close() {
	c.cancel()
	_ = c.conn.CloseNow()
}

var bidiListening = regexp.MustCompile(`WebDriver BiDi listening on (ws://\S+)`)

func webDriverBiDi(cmd *exec.Cmd, output string) (func(<-chan struct{}, func() bool) (sizeHolder, error), func(), error) {
	cmd.Args = append([]string{cmd.Args[0], "--remote-debugging-port=0"}, cmd.Args[1:]...)
	return func(exited <-chan struct{}, running func() bool) (sizeHolder, error) {

		deadline := time.Now().Add(channelBudget)
		var address string
		firstExited := false
		for address == "" {
			said, _ := os.ReadFile(output)
			if m := bidiListening.FindSubmatch(said); m != nil {
				address = string(m[1])
				break
			}
			if !firstExited {
				select {
				case <-exited:
					firstExited = true
					if running == nil || !running() {
						return nil, fmt.Errorf("Firefox exited before WebDriver BiDi listened")
					}
				default:
				}
			} else if running == nil || !running() {
				return nil, fmt.Errorf("Firefox exited before WebDriver BiDi listened")
			}
			if time.Now().After(deadline) {
				return nil, fmt.Errorf("Firefox never said where WebDriver BiDi listens")
			}
			time.Sleep(20 * time.Millisecond)
		}
		ctx, cancel := context.WithTimeout(context.Background(), channelBudget)
		defer cancel()
		conn, _, err := websocket.Dial(ctx, address+"/session", nil)
		if err != nil {
			return nil, fmt.Errorf("WebDriver BiDi at %s: %w", address, err)
		}
		conn.SetReadLimit(1 << 20)
		b := &bidi{conn: conn, waiting: map[int]chan bidiMessage{}}
		go b.read()
		if _, err := b.call("session.new", map[string]any{"capabilities": map[string]any{}}); err != nil {
			b.close()
			return nil, err
		}
		return b, nil
	}, func() {}, nil
}

type bidiMessage struct {
	ID      int             `json:"id"`
	Type    string          `json:"type"`
	Result  json.RawMessage `json:"result"`
	Error   string          `json:"error"`
	Message string          `json:"message"`
}

type bidi struct {
	conn *websocket.Conn

	mu      sync.Mutex
	next    int
	waiting map[int]chan bidiMessage
	tab     string
	gone    error
}

func (b *bidi) read() {
	for {
		_, raw, err := b.conn.Read(context.Background())
		if err != nil {
			b.mu.Lock()
			b.gone = fmt.Errorf("WebDriver BiDi closed: %w", err)
			for id, ch := range b.waiting {
				close(ch)
				delete(b.waiting, id)
			}
			b.mu.Unlock()
			return
		}
		var m bidiMessage
		if json.Unmarshal(raw, &m) != nil || m.ID == 0 {
			continue
		}
		b.mu.Lock()
		ch := b.waiting[m.ID]
		delete(b.waiting, m.ID)
		b.mu.Unlock()
		if ch != nil {
			ch <- m
		}
	}
}

func (b *bidi) call(method string, params any) (json.RawMessage, error) {
	b.mu.Lock()
	if b.gone != nil {
		b.mu.Unlock()
		return nil, b.gone
	}
	b.next++
	id := b.next
	ch := make(chan bidiMessage, 1)
	b.waiting[id] = ch
	b.mu.Unlock()
	msg, err := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), channelBudget)
	defer cancel()
	if err := b.conn.Write(ctx, websocket.MessageText, msg); err != nil {
		return nil, fmt.Errorf("%s: %w", method, err)
	}
	select {
	case m, ok := <-ch:
		if !ok {
			return nil, fmt.Errorf("%s: WebDriver BiDi closed", method)
		}
		if m.Type == "error" {
			return nil, fmt.Errorf("%s: %s: %s", method, m.Error, m.Message)
		}
		return m.Result, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("%s: no answer in %s", method, channelBudget)
	}
}

func (b *bidi) open(url string, w, h int) error {
	res, err := b.call("browsingContext.getTree", map[string]any{})
	if err != nil {
		return err
	}
	var tree struct {
		Contexts []struct {
			Context string `json:"context"`
		} `json:"contexts"`
	}
	if err := json.Unmarshal(res, &tree); err != nil {
		return err
	}

	res, err = b.call("browsingContext.create", map[string]any{"type": "tab"})
	if err != nil {
		return err
	}
	var created struct {
		Context string `json:"context"`
	}
	if err := json.Unmarshal(res, &created); err != nil {
		return err
	}
	b.mu.Lock()
	b.tab = created.Context
	b.mu.Unlock()
	for _, c := range tree.Contexts {
		_, _ = b.call("browsingContext.close", map[string]any{"context": c.Context})
	}
	if _, err := b.call("browsingContext.setViewport", map[string]any{"context": created.Context, "viewport": map[string]int{"width": w, "height": h}}); err != nil {
		return err
	}
	_, err = b.call("browsingContext.navigate", map[string]any{"context": created.Context, "url": url, "wait": "none"})
	return err
}

func (b *bidi) size() (int, int, error) {
	b.mu.Lock()
	tab := b.tab
	b.mu.Unlock()
	res, err := b.call("script.evaluate", map[string]any{"expression": "innerWidth + 'x' + innerHeight", "target": map[string]string{"context": tab}, "awaitPromise": false})
	if err != nil {
		return 0, 0, err
	}
	var v struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
	}
	var w, h int
	if json.Unmarshal(res, &v) != nil {
		return 0, 0, fmt.Errorf("script.evaluate answered %s", res)
	}
	if _, err := fmt.Sscanf(v.Result.Value, "%dx%d", &w, &h); err != nil {
		return 0, 0, fmt.Errorf("script.evaluate answered %s", strings.TrimSpace(string(res)))
	}
	return w, h, nil
}

func (b *bidi) close() { _ = b.conn.CloseNow() }

var playwrightPage = regexp.MustCompile(`(?m)^(?:the page is (\d+)x(\d+)|the page's size could not be read: (.*))$`)

func playwrightSays(cmd *exec.Cmd, output string) (func(<-chan struct{}, func() bool) (sizeHolder, error), func(), error) {
	connect, release, _, _, err := playwrightSaysPipes(cmd, output)
	return connect, release, err
}

func playwrightSaysPipes(cmd *exec.Cmd, output string) (func(<-chan struct{}, func() bool) (sizeHolder, error), func(), *os.File, *os.File, error) {
	theirs, ask, err := os.Pipe()
	if err != nil {
		return nil, nil, nil, nil, err
	}
	cmd.Stdin = theirs
	connect := func(<-chan struct{}, func() bool) (sizeHolder, error) {
		_ = theirs.Close()
		return &playwrightOutput{ask: ask, output: output}, nil
	}
	release := func() {
		_ = theirs.Close()
		_ = ask.Close()
	}
	return connect, release, theirs, ask, nil
}

type playwrightOutput struct {
	ask    *os.File
	output string
}

func (*playwrightOutput) open(string, int, int) error { return nil }

func (o *playwrightOutput) size() (int, int, error) {
	said, _ := os.ReadFile(o.output)
	before := len(playwrightPage.FindAllIndex(said, -1))
	if _, err := o.ask.WriteString("size\n"); err != nil {
		return 0, 0, fmt.Errorf("webkit-playwright.mjs could not be asked: %w", err)
	}

	deadline := time.Now().Add(channelBudget)
	for {
		said, _ = os.ReadFile(o.output)
		if all := playwrightPage.FindAllSubmatch(said, -1); len(all) > before {
			last := all[len(all)-1]
			if len(last[3]) > 0 {
				return 0, 0, errors.New(string(last[3]))
			}
			var w, h int
			if _, err := fmt.Sscanf(string(last[1])+" "+string(last[2]), "%d %d", &w, &h); err != nil {
				return 0, 0, err
			}
			return w, h, nil
		}
		if time.Now().After(deadline) {
			return 0, 0, errors.New("webkit-playwright.mjs never said the page's size")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (o *playwrightOutput) close() { _ = o.ask.Close() }

func TestTheRigHoldsTheSizeItAsks(t *testing.T) {
	const page = `<!doctype html><meta charset="utf-8"><script type="module">
import { report } from '/__harness.js';
report('OK\n' + innerWidth + 'x' + innerHeight + ', phone rules ' + matchMedia('(max-width: 767px)').matches);
</script>`
	for _, size := range []struct{ w, h int }{{390, 844}, {375, 812}, {1280, 800}} {
		t.Run(fmt.Sprintf("%dx%d", size.w, size.h), func(t *testing.T) {
			runPageInEnginesAtSize(t, page, nil, size.w, size.h)
		})
	}
}

func TestARunThatNamesNoSizeOpensNoChannel(t *testing.T) {
	opened := 0
	engine := browserEngine{
		name:     "unsized",
		args:     func(string, string) []string { return standInArgs("sleep") },
		sizeArgs: func(int, int) []string { return nil },
		channel: func(*exec.Cmd, string) (func(<-chan struct{}, func() bool) (sizeHolder, error), func(), error) {
			opened++
			return func(<-chan struct{}, func() bool) (sizeHolder, error) { return slowHolder{}, nil }, func() {}, nil
		},
		opens: true,
	}
	rec := &failureRecorder{TB: t}
	done := make(chan struct{})
	go func() {
		defer close(done)
		runServerInOneEngine(rec, engine, os.Args[0], "http://127.0.0.1:1/", make(chan string), 0, 0, 200*time.Millisecond)
	}()
	<-done
	if opened != 0 {
		t.Fatalf("a run that names no size opened its channel %d time(s)", opened)
	}
	if rec.failed != "" {
		t.Fatalf("a run that names no size ended as %q", rec.failed)
	}
}

func TestAnInertRunsWindowStartsOnceItsChannelHasOpened(t *testing.T) {
	was := browserBudget
	browserBudget = time.Second
	t.Cleanup(func() { browserBudget = was })
	slow := browserEngine{
		name:     "slow-channel",
		args:     func(string, string) []string { return standInArgs("sleep") },
		sizeArgs: func(int, int) []string { return nil },
		channel: func(*exec.Cmd, string) (func(<-chan struct{}, func() bool) (sizeHolder, error), func(), error) {
			return func(<-chan struct{}, func() bool) (sizeHolder, error) { return slowHolder{}, nil }, func() {}, nil
		},
		opens: true,
	}
	rec := &failureRecorder{TB: t}
	done := make(chan struct{})
	go func() {
		defer close(done)
		runServerInOneEngine(rec, slow, os.Args[0], "http://127.0.0.1:1/", make(chan string), 390, 844, 300*time.Millisecond)
	}()
	<-done
	if !strings.Contains(rec.failed, "the rig asked for a page 390x844 and the page is 1x1") {
		t.Fatalf("an inert run whose channel outlasted the run's budget ended as %q, not on its page's size", rec.failed)
	}
}

type slowHolder struct{}

func (slowHolder) open(string, int, int) error {
	time.Sleep(2 * time.Second)
	return nil
}
func (slowHolder) size() (int, int, error) { return 1, 1, nil }
func (slowHolder) close()                  {}

func TestABrowserThatCannotStartLeavesItsChannelClosed(t *testing.T) {
	const runs = 16
	assertClosed := func(tb testing.TB, label string, f *os.File) {
		tb.Helper()
		if f == nil {
			tb.Fatalf("%s was not captured before failed start", label)
		}

		if err := f.Close(); !errors.Is(err, os.ErrClosed) {
			tb.Fatalf("%s remained open after failed start: close err=%v", label, err)
		}
	}
	t.Run("closed file helper rejects an open file and pipe", func(t *testing.T) {
		checkFails := func(t *testing.T, label string, f *os.File, want string) {
			t.Helper()
			rec := &failureRecorder{TB: t}
			done := make(chan struct{})
			go func() {
				defer close(done)
				assertClosed(rec, label, f)
			}()
			<-done
			if !strings.Contains(rec.failed, want) {
				t.Fatalf("assertClosed(%q) failed=%q, want %q", label, rec.failed, want)
			}
		}
		checkFails(t, "missing handle", nil, "missing handle was not captured before failed start")

		openFile, err := os.CreateTemp(t.TempDir(), "still-open-*")
		if err != nil {
			t.Fatal(err)
		}
		defer openFile.Close()
		checkFails(t, "open regular file", openFile, "open regular file remained open after failed start")
		assertClosed(t, "closed regular file", openFile)

		rPipe, wPipe, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer rPipe.Close()
		defer wPipe.Close()
		checkFails(t, "open pipe write end", wPipe, "open pipe write end remained open after failed start")
		assertClosed(t, "closed pipe write end", wPipe)
		checkFails(t, "open pipe read end", rPipe, "open pipe read end remained open after failed start")
		assertClosed(t, "closed pipe read end", rPipe)
	})
	runOneFailedStart := func(t *testing.T, name string, missing string) {
		t.Helper()
		var released bool
		var outputFile, theirsPipe, askPipe *os.File
		var rootDir string
		wrapped := func(cmd *exec.Cmd, output string) (func(<-chan struct{}, func() bool) (sizeHolder, error), func(), error) {
			rootDir = filepath.Dir(output)
			if f, ok := cmd.Stdout.(*os.File); ok {
				outputFile = f
			}
			var connect func(<-chan struct{}, func() bool) (sizeHolder, error)
			var release func()
			var err error
			if name == "WebKit's input" {
				connect, release, theirsPipe, askPipe, err = playwrightSaysPipes(cmd, output)
			} else {
				connect, release, err = devtoolsPort(cmd, output)
			}
			if err != nil {
				return nil, nil, err
			}
			return connect, func() {
				released = true
				release()
			}, nil
		}
		engine := browserEngine{name: "cannot-start", args: func(string, string) []string { return nil },
			sizeArgs: func(int, int) []string { return nil }, channel: wrapped, opens: true}
		rec := &failureRecorder{TB: t}
		done := make(chan struct{})
		go func() {
			defer close(done)
			runServerInOneEngine(rec, engine, missing, "http://127.0.0.1:1/", make(chan string), 390, 844, 0)
		}()
		<-done
		if !strings.Contains(rec.failed, "failed to start") {
			t.Fatalf("a browser that cannot start was reported as %q", rec.failed)
		}
		if !released {
			t.Fatalf("channel release did not run when browser failed to start")
		}
		assertClosed(t, "output.log", outputFile)
		if name == "WebKit's input" {
			assertClosed(t, "WebKit stdin pipe (theirs)", theirsPipe)
			assertClosed(t, "WebKit ask pipe (ask)", askPipe)
		}
		if rootDir == "" {
			t.Fatalf("browser root dir was not captured before failed start")
		}
		if _, err := os.Stat(rootDir); !os.IsNotExist(err) {
			t.Fatalf("browser root dir %s remained after failed start: stat err=%v", rootDir, err)
		}
	}

	for _, name := range []string{"Chromium's DevTools port", "WebKit's input"} {
		t.Run(name, func(t *testing.T) {
			missing := filepath.Join(t.TempDir(), "no-such-browser")

			runOneFailedStart(t, name, missing)
			before := openDescriptors(t)
			for i := 0; i < runs; i++ {
				runOneFailedStart(t, name, missing)
			}
			after := openDescriptors(t)
			delta := after - before
			t.Logf("open descriptors before=%d after=%d delta=%d across %d failed starts", before, after, delta, runs)
			if runtime.GOOS == "windows" {

				if delta >= runs/2 {
					t.Fatalf("a browser that could not start leaked %d handles across %d failed starts (before=%d after=%d)", delta, runs, before, after)
				}
			} else if delta > 0 {
				t.Fatalf("a browser that could not start left %d of its channel's descriptors open", delta)
			}
		})
	}

	t.Run("channel setup failure closes output log and cleans up root", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "no-such-browser")
		runOneChannelErr := func() {
			var outputFile *os.File
			var rootDir string
			failingChannel := func(cmd *exec.Cmd, output string) (func(<-chan struct{}, func() bool) (sizeHolder, error), func(), error) {
				rootDir = filepath.Dir(output)
				if f, ok := cmd.Stdout.(*os.File); ok {
					outputFile = f
				}
				return nil, nil, errors.New("synthetic channel setup failure")
			}
			engine := browserEngine{name: "bad-channel", args: func(string, string) []string { return nil },
				sizeArgs: func(int, int) []string { return nil }, channel: failingChannel, opens: true}
			rec := &failureRecorder{TB: t}
			done := make(chan struct{})
			go func() {
				defer close(done)
				runServerInOneEngine(rec, engine, missing, "http://127.0.0.1:1/", make(chan string), 390, 844, 0)
			}()
			<-done
			if !strings.Contains(rec.failed, "synthetic channel setup failure") {
				t.Fatalf("channel setup failure reported as %q", rec.failed)
			}
			assertClosed(t, "output.log", outputFile)
			if rootDir == "" {
				t.Fatalf("browser root dir was not captured before channel setup failure")
			}
			if _, err := os.Stat(rootDir); !os.IsNotExist(err) {
				t.Fatalf("browser root dir %s remained after channel setup failure: stat err=%v", rootDir, err)
			}
		}
		runOneChannelErr()
		before := openDescriptors(t)
		for i := 0; i < runs; i++ {
			runOneChannelErr()
		}
		after := openDescriptors(t)
		delta := after - before
		t.Logf("channel-setup-failure descriptors before=%d after=%d delta=%d across %d runs", before, after, delta, runs)
		if runtime.GOOS == "windows" {
			if delta >= runs/2 {
				t.Fatalf("channel setup failure leaked %d handles across %d runs", delta, runs)
			}
		} else if delta > 0 {
			t.Fatalf("channel setup failure left %d descriptors open", delta)
		}
	})

	t.Run("leak detector catches unreleased channel pipe", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "no-such-browser")
		var leaked []func()
		t.Cleanup(func() {
			for _, fn := range leaked {
				fn()
			}
		})
		leakingChannel := func(cmd *exec.Cmd, output string) (func(<-chan struct{}, func() bool) (sizeHolder, error), func(), error) {
			connect, release, err := playwrightSays(cmd, output)
			if err != nil {
				return nil, nil, err
			}
			leaked = append(leaked, release)
			return connect, func() {}, nil
		}
		before := openDescriptors(t)
		for i := 0; i < runs; i++ {
			engine := browserEngine{name: "cannot-start", args: func(string, string) []string { return nil },
				sizeArgs: func(int, int) []string { return nil }, channel: leakingChannel, opens: true}
			rec := &failureRecorder{TB: t}
			done := make(chan struct{})
			go func() {
				defer close(done)
				runServerInOneEngine(rec, engine, missing, "http://127.0.0.1:1/", make(chan string), 390, 844, 0)
			}()
			<-done
		}
		after := openDescriptors(t)
		if delta := after - before; delta < runs*2 {
			t.Fatalf("leak detector missed %d leaked pipe ends: before=%d after=%d delta=%d", runs*2, before, after, delta)
		}
	})
}
