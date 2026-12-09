package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/conversation"
	"github.com/aiii-dot-id/aii-os/internal/interaction"
	"github.com/aiii-dot-id/aii-os/internal/llm"
)

func TestALegsRequestsAreItsOwnTurnNotTheOperators(t *testing.T) {

	sealed := [][2]int{{1, 0}, {2, 0}, {3, 0}, {2, 0}, {2, 0}, {2, 6}, {2, 5}, {3, 7}, {1, 3}, {3, 4}, {2, 3}, {2, 0}}
	var windows, turns []string
	var legStarts []string
	for i, w := range sealed {
		for r := 0; r < w[0]+w[1]; r++ {
			windows = append(windows, fmt.Sprintf("window %d", i+1))
			if r < w[0] {
				turns = append(turns, fmt.Sprintf("operator %d", i+1))
				continue
			}
			turns = append(turns, fmt.Sprintf("leg after %d", i+1))
			if r == w[0] {
				legStarts = append(legStarts, fmt.Sprintf("t%dr%d", i+1, r+1))
			}
		}
	}
	if len(turns) != 53 {
		t.Fatalf("the sealed session has %d requests here, want 53", len(turns))
	}
	byWindow, byTurn := m3PairKinds(windows), m3PairKinds(turns)
	var moved []string
	for i := range turns {
		if byWindow[i] == "same" && byTurn[i] == "cross" {
			moved = append(moved, fmt.Sprintf("%d", i+1))
		}
		if byWindow[i] == "cross" && byTurn[i] != "cross" {
			t.Errorf("request %d opens a window and not a turn", i+1)
		}
	}
	if want := "t6r3 t7r3 t8r4 t9r2 t10r4 t11r3"; strings.Join(legStarts, " ") != want || len(moved) != 6 {
		t.Errorf("leg openings %v (requests %v), want %s, six of them", legStarts, moved, want)
	}
}

type m3ControlRelay struct {
	srv      *httptest.Server
	mu       sync.Mutex
	arrivals []m3Arrival
	bodies   [][]byte
	gate     chan struct{}
}

func newM3ControlRelay(t *testing.T, upstream string) *m3ControlRelay {
	t.Helper()
	r := &m3ControlRelay{}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		n, _ := m3AttemptOf(req)
		body, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		r.arrivals = append(r.arrivals, m3Arrival{n: n, digest: sha256.Sum256(body)})
		r.bodies = append(r.bodies, body)
		gate := r.gate
		r.mu.Unlock()
		if gate != nil {
			<-gate
		}
		out, err := http.NewRequestWithContext(req.Context(), req.Method, upstream+req.URL.RequestURI(), strings.NewReader(string(body)))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		for k, v := range req.Header {
			if !strings.EqualFold(k, "Accept-Encoding") && !strings.EqualFold(k, "Content-Length") {
				out.Header[k] = v
			}
		}
		resp, err := http.DefaultClient.Do(out)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	t.Cleanup(r.srv.Close)
	return r
}

func (r *m3ControlRelay) got() []m3Arrival {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]m3Arrival(nil), r.arrivals...)
}

func m3Upstream(t *testing.T) (*httptest.Server, func() []http.Header) {
	t.Helper()
	var mu sync.Mutex
	var seen []http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		seen = append(seen, req.Header.Clone())
		mu.Unlock()
		_, _ = io.WriteString(w, "{}")
	}))
	t.Cleanup(srv.Close)
	return srv, func() []http.Header { mu.Lock(); defer mu.Unlock(); return append([]http.Header(nil), seen...) }
}

func m3Within(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("%s did not happen within 5 s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func m3Done(t *testing.T, what string, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatalf("%s did not return within 5 s", what)
		return nil
	}
}

func m3Post(t *testing.T, ctx context.Context, client *http.Client, target, body string) error {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

func TestEachAttemptIsJoinedToItsOwnDispatch(t *testing.T) {
	up, seen := m3Upstream(t)
	relay := newM3ControlRelay(t, up.URL)
	ru, _ := url.Parse(relay.srv.URL)
	att := newM3Attempts()
	client := &http.Client{Transport: att.transport(ru)}
	a := interaction.WithTurn(t.Context(), "turn_A")
	b := interaction.WithTurn(t.Context(), "turn_B")
	for _, c := range []struct {
		ctx  context.Context
		body string
	}{{a, "same bytes"}, {a, "same bytes"}, {a, "other"}, {b, "same bytes"}} {
		if err := m3Post(t, c.ctx, client, relay.srv.URL+"/v1/x", c.body); err != nil {
			t.Fatal(err)
		}
	}
	sent, got := att.snapshot(), relay.got()
	canceled, problems := m3Join(sent, got)
	if len(problems) > 0 || len(canceled) > 0 {
		t.Fatalf("join: problems %v, canceled %v", problems, canceled)
	}
	var turns []string
	for i, g := range got {
		if g.n != i+1 {
			t.Errorf("arrival %d names attempt %d", i+1, g.n)
		}
		turns = append(turns, sent[g.n-1].turn)
	}
	if want := "turn_A turn_A turn_A turn_B"; strings.Join(turns, " ") != want {
		t.Errorf("turns %v, want %s", turns, want)
	}
	if kinds := strings.Join(m3PairKinds(turns), ","); kinds != ",same,same,cross" {
		t.Errorf("pairs %q", kinds)
	}
	for i, h := range seen() {
		if h.Get("Proxy-Authorization") != "" || strings.Contains(fmt.Sprint(h), "attempt-") {
			t.Errorf("the upstream's request %d carried the correlation: %v", i+1, h)
		}
	}

	if _, problems := m3Join(sent, append(got, m3Arrival{n: 0})); len(problems) != 1 || !strings.Contains(problems[0], "never dispatched") {
		t.Errorf("an arrival with no attempt: %v", problems)
	}
}

func TestACanceledAttemptIsNeverTakenForItsSuccessor(t *testing.T) {
	up, _ := m3Upstream(t)
	relay := newM3ControlRelay(t, up.URL)
	ru, _ := url.Parse(relay.srv.URL)
	att := newM3Attempts()
	att.hold[1] = make(chan struct{})
	client := &http.Client{Transport: att.transport(ru)}
	ctx, stop := context.WithCancelCause(interaction.WithTurn(t.Context(), "turn_A"))
	done := make(chan error, 1)
	go func() { done <- m3Post(t, ctx, client, relay.srv.URL+"/v1/x", "same bytes") }()
	m3Within(t, "the held attempt's dispatch", func() bool { return len(att.snapshot()) == 1 })
	stop(conversation.StoppedByOperator)
	if err := m3Done(t, "the held attempt", done); !errors.Is(err, context.Canceled) && !errors.Is(err, conversation.StoppedByOperator) {
		t.Fatalf("the held attempt ended with %v, want the stop", err)
	}
	if err := m3Post(t, interaction.WithTurn(t.Context(), "turn_B"), client, relay.srv.URL+"/v1/x", "same bytes"); err != nil {
		t.Fatal(err)
	}
	sent, got := att.snapshot(), relay.got()
	canceled, problems := m3Join(sent, got)
	if len(problems) > 0 || len(canceled) != 1 || canceled[0] != 1 {
		t.Fatalf("canceled %v, problems %v; want attempt 1 canceled and no problem", canceled, problems)
	}
	if len(got) != 1 || got[0].n != 2 || sent[1].turn != "turn_B" {
		t.Errorf("arrivals %+v: want only attempt 2, turn_B's", got)
	}

	closed := httptest.NewServer(http.NotFoundHandler())
	dead, _ := url.Parse(closed.URL)
	closed.Close()
	att.route[3] = dead
	if err := m3Post(t, interaction.WithTurn(t.Context(), "turn_C"), client, relay.srv.URL+"/v1/x", "third"); err == nil || !dialRefused(err) {
		t.Fatalf("the refused dial ended with %v, want connection refused", err)
	}
	canceled, problems = m3Join(att.snapshot(), relay.got())
	if len(canceled) != 1 || len(problems) != 1 || !strings.Contains(problems[0], "attempt 3 was dispatched and not arrived") {
		t.Errorf("a refused dial: canceled %v, problems %v", canceled, problems)
	}
}

func TestACancellationAfterArrivalStaysWithItsAttempt(t *testing.T) {
	up, _ := m3Upstream(t)
	relay := newM3ControlRelay(t, up.URL)
	gate := make(chan struct{})
	relay.gate = gate
	var once sync.Once
	release := func() { once.Do(func() { close(gate) }) }
	t.Cleanup(release)
	ru, _ := url.Parse(relay.srv.URL)
	att := newM3Attempts()
	client := &http.Client{Transport: att.transport(ru)}
	ctx, stop := context.WithCancelCause(interaction.WithTurn(t.Context(), "turn_A"))
	done := make(chan error, 1)
	go func() { done <- m3Post(t, ctx, client, relay.srv.URL+"/v1/x", "body") }()
	m3Within(t, "the relay's read of attempt 1", func() bool { return len(relay.got()) == 1 })
	stop(conversation.StoppedByOperator)
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) && !errors.Is(err, conversation.StoppedByOperator) {
			t.Errorf("attempt 1 ended with %v, want the stop", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the stopped client did not return within 5 s")
	}
	release()
	sent, got := att.snapshot(), relay.got()
	canceled, problems := m3Join(sent, got)
	if len(problems) > 0 || len(canceled) > 0 || len(got) != 1 || got[0].n != 1 || sent[0].turn != "turn_A" {
		t.Errorf("join %+v: canceled %v, problems %v; want attempt 1 joined on turn_A", got, canceled, problems)
	}
}

func TestTheTestTransportKeepsTheHeaderTimeout(t *testing.T) {
	release := make(chan struct{})
	stall := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(stall.Close)
	t.Cleanup(func() { close(release) })
	su, _ := url.Parse(stall.URL)
	call := func(transport http.RoundTripper) (time.Duration, error) {
		cc := llm.ClientConfig{Endpoint: stall.URL + "/v1", APIKey: "k", Model: "m", TimeoutSeconds: 2, Retries: -1, Transport: transport}
		ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
		defer cancel()
		start := time.Now()
		_, err := llm.New(&cc).Chat(ctx, []llm.Message{{Role: "user", Content: "x"}}, llm.ChatOptions{})
		return time.Since(start), err
	}
	headerCeiling := func(d time.Duration, err error) bool {
		return err != nil && strings.Contains(err.Error(), "timeout awaiting response headers") && d >= 2*time.Second && d < 6*time.Second
	}
	plainD, plainE := call(nil)
	testD, testE := call(newM3Attempts().transport(su))
	t.Logf("no transport: %v, %v; the test transport: %v, %v", plainD.Round(time.Millisecond), plainE, testD.Round(time.Millisecond), testE)
	if !headerCeiling(plainD, plainE) || !headerCeiling(testD, testE) {
		t.Errorf("a stalled server was not given up at the 2 s response-header ceiling with both transports")
	}

	wrapD, wrapE := call(roundTripFunc(http.DefaultTransport.RoundTrip))
	t.Logf("a wrapping transport: %v, %v", wrapD.Round(time.Millisecond), wrapE)
	if headerCeiling(wrapD, wrapE) {
		t.Errorf("the assertion passed a transport with no header ceiling")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestTheOpeningIsBoundAtTheMessagesStart(t *testing.T) {
	enc, _ := json.Marshal("\n\n" + conversation.TurnOpen)
	words := `{"role":"user","content":"check the lantern. check the lantern. check the lantern`
	part := []byte(words + string(bytes.Trim(enc, `"`)) + `\nfacts"}`)
	opening, ok := m3Opening(part)
	if !ok || opening != words {
		t.Fatalf("opening %q, %t; want the whole of the words", opening, ok)
	}
	if at := bytes.Index(part, []byte(opening)); at != 0 {
		t.Errorf("the opening is found at %d, want the part's start", at)
	}
	if _, ok := m3Opening([]byte(words)); ok {
		t.Error("a part with no block gave an opening")
	}
}

func TestTheAppsOwnTurnsAreTheAttemptsTurns(t *testing.T) {
	var d m3Dialect
	for _, x := range m3Dialects() {
		if x.name == "openai-chat" {
			d = x
		}
	}
	a, dir := dispatchApp(t)
	t.Cleanup(func() { stopApp(t, a) })
	off := false
	a.cfgMu.Lock()
	a.cfg.Agency.TurnContinuation = &off
	a.cfgMu.Unlock()
	if err := os.WriteFile(filepath.Join(dir, "plan.md"), []byte("M3 plan\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	model := m3Model(t, d)
	var mu sync.Mutex
	resident := 0
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		isTurn := bytes.Contains(body, []byte(conversation.TurnOpen))
		if isTurn {
			resident++
		}
		n := resident
		mu.Unlock()
		if isTurn && n == 1 {
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return
		}
		d.answer(w, n, model, m3Reply{text: "M3 ok"})
	}))
	t.Cleanup(up.Close)
	relay := newM3ControlRelay(t, up.URL)
	ru, _ := url.Parse(relay.srv.URL)
	att := newM3Attempts()

	entry := liveProvider(t, d.entry, model)
	d.setup(t, &entry)
	cdir := t.TempDir()
	writeTestProviders(t, cdir, entry)
	r := New(&Config{LLM: LLMConfig{Provider: entry.Name, Model: entry.DefaultModel, TimeoutSeconds: 10, Retries: 1, RetryBackoffMS: 10}, SourcePath: filepath.Join(cdir, "config.json")})
	t.Cleanup(func() { stopAppBackground(t, r) })
	cc, _, err := r.resolveLLM()
	if err != nil {
		t.Fatal(err)
	}
	cc.Endpoint = relay.srv.URL
	cc.Transport = att.transport(ru)
	a.llmSwap.Swap(llm.New(&cc))

	chat := func(words string) (string, error) {
		ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
		defer cancel()
		ctx = interaction.WithSaid(ctx, interaction.SaidTyped)
		if err := a.acquireTurn(ctx); err != nil {
			return "", err
		}
		return a.observeChat(ctx, words, func(kind, name, args string) {})
	}
	if reply, err := chat("M3 first"); err != nil || reply != "M3 ok" {
		t.Fatalf("the first turn: %q, %v", reply, err)
	}
	waitUntil(t, func() bool { return !a.TurnActive() }, "the first turn to end")
	func() {
		ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
		defer cancel()
		if err := a.acquireTurn(ctx); err != nil {
			t.Fatal(err)
		}
		defer a.releaseTurn()
		if _, _, err := a.wakeRecorded(ctx, string(interaction.System), "M3 a leg's path"); err != nil {
			t.Fatalf("the leg's path: %v", err)
		}
	}()
	waitUntil(t, func() bool { return !a.TurnActive() }, "the leg's turn to end")
	held := len(att.snapshot()) + 1
	att.mu.Lock()
	att.hold[held] = make(chan struct{})
	att.mu.Unlock()
	done := make(chan error, 1)
	go func() { _, err := chat("M3 third"); done <- err }()
	m3Within(t, "the held turn's dispatch", func() bool { return len(att.snapshot()) >= held })
	if !a.CancelTurn() {
		t.Fatal("App.CancelTurn found no turn to stop")
	}
	if err := m3Done(t, "the stopped turn", done); err == nil {
		t.Fatal("the stopped turn answered")
	}
	waitUntil(t, func() bool { return !a.TurnActive() }, "the stopped turn to end")
	if reply, err := chat("M3 fourth"); err != nil || reply != "M3 ok" {
		t.Fatalf("the fourth turn: %q, %v", reply, err)
	}

	sent, got := att.snapshot(), relay.got()
	canceled, problems := m3Join(sent, got)
	if len(problems) > 0 || len(canceled) != 1 || canceled[0] != held {
		t.Fatalf("join: canceled %v (want [%d]), problems %v", canceled, held, problems)
	}
	if !errors.Is(sent[held-1].cause, conversation.StoppedByOperator) {
		t.Errorf("the held attempt's cause is %v, want the operator's stop", sent[held-1].cause)
	}
	relay.mu.Lock()
	bodies := append([][]byte(nil), relay.bodies...)
	relay.mu.Unlock()
	var turns []string
	for i, g := range got {
		if bytes.Contains(bodies[i], []byte(conversation.TurnOpen)) {
			turns = append(turns, sent[g.n-1].turn)
		}
	}
	if len(turns) != 4 {
		t.Fatalf("%d turn requests arrived, want 4 (the refused one, its retry, the leg's, the fourth turn's): %v", len(turns), turns)
	}
	ids := []string{turns[0], turns[2], sent[held-1].turn, turns[3]}
	distinct := map[string]bool{}
	for _, id := range ids {
		if id == "" {
			t.Errorf("a turn carried no host id: %v", ids)
		}
		distinct[id] = true
	}
	if len(distinct) != 4 || turns[1] != turns[0] {
		t.Errorf("turns %v, stopped %q: want four distinct non-empty ids, and the retry on the first turn's", turns, sent[held-1].turn)
	}
	if kinds := strings.Join(m3PairKinds(turns), ","); kinds != ",same,cross,cross" {
		t.Errorf("pairs %q, want ,same,cross,cross", kinds)
	}
}
