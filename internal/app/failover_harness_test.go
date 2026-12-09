package app

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// failover_harness_test.go — synthetic model providers for the controls of
// the operator's list of later providers (H10.S19). Each is an httptest
// server with a synthetic key: it answers the substrate check's two requests
// (probeSubstrate) and a model list, keeps every request it was sent, and
// answers each turn's request as its test says. Nothing here reaches a real
// provider.

// The substrate check's two requests, as a provider sees them.
const (
	checkWords    = "Reply with the single word OK."
	checkToolName = "report_ready"
)

// fakeProvider is one synthetic provider entry and its server.
type fakeProvider struct {
	name, model string
	srv         *httptest.Server

	mu     sync.Mutex
	turns  []string // the bodies of every chat completion that was not the substrate check, in order
	checks []string // the bodies of the substrate check's requests
	others []string // every other request: its method and path
	// down answers every chat completion, the check's too, with a 503.
	down bool
	// answer answers the n-th turn request (from 1); nil answers "noted".
	answer func(n int, w http.ResponseWriter, r *http.Request)
	// hold, while open, keeps the check's inference request waiting.
	hold chan struct{}
	// during runs as a turn request arrives, before it is answered.
	during func(n int)
	// window and output are the entry's context_length and
	// max_output_tokens; embeddings its embeddings_model.
	window, output int
	embeddings     string
	// noTools answers the check's tool request in words, as a model that
	// cannot call tools does.
	noTools bool
	// keyless is an entry with no key, no variable and no sign-in.
	keyless bool
	// checkStatus, when set, answers the check's requests with that status.
	checkStatus int
	// broken is an entry providers.json holds and its admission refuses.
	broken bool
}

// newFakeProvider starts a provider, set up first by each of setup: what a
// test sets before the server starts needs no lock, and nothing is changed
// after it starts.
func newFakeProvider(t *testing.T, name, model string, setup ...func(*fakeProvider)) *fakeProvider {
	t.Helper()
	p := &fakeProvider{name: name, model: model}
	for _, s := range setup {
		s(p)
	}
	p.srv = httptest.NewServer(http.HandlerFunc(p.serve))
	t.Cleanup(p.srv.Close)
	return p
}

// withAnswer is the setup of a provider that answers turns with answer.
func withAnswer(answer func(int, http.ResponseWriter, *http.Request)) func(*fakeProvider) {
	return func(p *fakeProvider) { p.answer = answer }
}

// entry is the provider as providers.json names it, with a synthetic key.
func (p *fakeProvider) entry() providerEntry {
	key := "sk-fixture-" + strings.ToLower(p.name)
	if p.keyless {
		key = ""
	}
	apiType := "openai"
	if p.broken {
		apiType = "carrier-pigeon" // no wire shape: the entry is broken
	}
	return providerEntry{Name: p.name, APIType: apiType, URL: p.srv.URL, APIKey: key,
		DefaultModel: p.model, Models: []string{p.model}, ContextLength: p.window, MaxOutputTokens: p.output, EmbeddingsModel: p.embeddings}
}

func (p *fakeProvider) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	text := string(body)
	if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/chat/completions") {
		p.mu.Lock()
		p.others = append(p.others, r.Method+" "+r.URL.Path)
		p.mu.Unlock()
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/models") {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"data":[{"id":%q}]}`, p.model)
			return
		}
		http.NotFound(w, r)
		return
	}
	check := strings.Contains(text, checkWords) || strings.Contains(text, `"`+checkToolName+`"`)
	p.mu.Lock()
	n := 0
	if check {
		p.checks = append(p.checks, text)
	} else {
		p.turns = append(p.turns, text)
		n = len(p.turns)
	}
	down, answer, hold, during := p.down, p.answer, p.hold, p.during
	p.mu.Unlock()
	if check && hold != nil && strings.Contains(text, checkWords) {
		select {
		case <-hold:
		case <-r.Context().Done():
			return
		}
	}
	if !check && during != nil {
		during(n)
	}
	if down {
		http.Error(w, "fixture provider failure", http.StatusServiceUnavailable)
		return
	}
	if check && p.checkStatus != 0 {
		http.Error(w, "fixture provider refusal", p.checkStatus)
		return
	}
	switch {
	case strings.Contains(text, checkWords):
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, textReply("OK"))
	case check && p.noTools:
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, textReply("I am ready."))
	case check:
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, callReply("", toolCall("check-call", checkToolName, `{"ready":true}`)))
	case answer != nil:
		answer(n, w, r)
	default:
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, textReply("noted"))
	}
}

// turnBodies is every turn request the provider was sent.
func (p *fakeProvider) turnBodies() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.turns...)
}

// checkBodies is every substrate check request the provider was sent.
func (p *fakeProvider) checkBodies() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.checks...)
}

// otherRequests is every request that was neither.
func (p *fakeProvider) otherRequests() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.others...)
}

// heard reports whether the provider was sent anything at all.
func (p *fakeProvider) heard() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.turns) + len(p.checks) + len(p.others)
}

// turnSaying is the last turn request whose body holds words; "" for none.
func (p *fakeProvider) turnSaying(words string) string {
	bodies := p.turnBodies()
	for i := len(bodies) - 1; i >= 0; i-- {
		if strings.Contains(bodies[i], words) {
			return bodies[i]
		}
	}
	return ""
}

// failFirst answers the first n turn requests with status, and every later
// one plainly.
func failFirst(n, status int) func(int, http.ResponseWriter, *http.Request) {
	return func(i int, w http.ResponseWriter, r *http.Request) {
		if i <= n {
			http.Error(w, "fixture provider failure", status)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, textReply("noted"))
	}
}

// failoverHost is a live identity on the first provider: the others and the
// harness's own entry beside it in providers.json, its client activated as a
// switch activates one, retries off and the substrate check bounded at five
// seconds, so a failure is the provider's first answer. edit, when given,
// changes the llm block before the first provider is resolved.
func failoverHost(t *testing.T, first *fakeProvider, others []*fakeProvider, edit func(*LLMConfig)) *App {
	t.Helper()
	app, dir := dispatchApp(t)
	t.Cleanup(func() { stopApp(t, app) })
	entries := []providerEntry{{Name: "test", APIType: "openai", URL: "https://x", APIKey: "sk-x", DefaultModel: "m", Default: true}, first.entry()}
	for _, p := range others {
		entries = append(entries, p.entry())
	}
	writeTestProviders(t, dir, entries...)
	app.cfgMu.Lock()
	app.cfg.LLM.Provider, app.cfg.LLM.Model, app.cfg.LLM.Retries, app.cfg.LLM.ProbeTimeoutSeconds = first.name, first.model, -1, 5
	if edit != nil {
		edit(&app.cfg.LLM)
	}
	cfg := *app.cfg
	app.cfgMu.Unlock()
	reg, err := app.loadProviders()
	if err != nil {
		t.Fatal(err)
	}
	cc, entry, err := app.resolveLLMConfig(cfg, reg)
	if err != nil {
		t.Fatalf("rig: the first provider does not resolve: %v", err)
	}
	budget, _ := promptBudgetFor(entry, promptCeilingFor(cfg, entry, cc.Model))
	client := app.newLLMClient(cc, budget)
	if err := app.acquireTurn(t.Context()); err != nil {
		t.Fatal(err)
	}
	app.activateLLMRuntime(client, entry, cfg)
	app.releaseTurn()
	return app
}

// failingTurn runs one operator turn that must end in an error.
func failingTurn(t *testing.T, app *App, msg string) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := app.acquireTurn(ctx); err != nil {
		t.Fatalf("acquire turn: %v", err)
	}
	_, err := app.observeChat(ctx, msg, func(kind, name, args string) {})
	if err == nil {
		t.Fatalf("the turn %q was to fail, and it answered", msg)
	}
	return err
}

// operatorNotices is every operator notice whose id begins with prefix, in
// the order written.
func operatorNotices(t *testing.T, app *App, prefix string) []string {
	t.Helper()
	ids, err := app.store.OutboxIDsUnder(prefix)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, id := range ids {
		text, err := app.store.OutboxContent(id)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, text)
	}
	return out
}
