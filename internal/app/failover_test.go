package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/llm"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/secretscreen"
)

var harnessEntry = providerEntry{Name: "test", APIType: "openai", URL: "https://x", APIKey: "sk-x", DefaultModel: "m", Default: true}

func listing(later ...*fakeProvider) func(*LLMConfig) {
	return func(l *LLMConfig) {
		for _, p := range later {
			l.Failover = append(l.Failover, FailoverChoice{Provider: p.name, Model: p.model})
		}
	}
}

func sentText(t *testing.T, body string) string {
	t.Helper()
	var req struct {
		Messages []struct {
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(body), &req); err != nil {
		t.Fatalf("request body: %v", err)
	}
	var b strings.Builder
	for _, m := range req.Messages {
		var text string
		if json.Unmarshal(m.Content, &text) == nil {
			b.WriteString(text)
		} else {
			var parts []struct {
				Text string `json:"text"`
			}
			if json.Unmarshal(m.Content, &parts) == nil {
				for _, p := range parts {
					b.WriteString(p.Text)
				}
			}
		}
		b.WriteString("\n")
	}
	return b.String()
}

func noted(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	io.WriteString(w, textReply("noted"))
}

func setBeat(app *App, beat time.Duration) {
	app.failover.mu.Lock()
	defer app.failover.mu.Unlock()
	app.failover.beat = beat
}

func firstChoiceFound(app *App) bool {
	app.failover.mu.Lock()
	defer app.failover.mu.Unlock()
	return app.failover.back != nil
}

func heldCheck(p *fakeProvider) bool {
	for _, body := range p.checkBodies() {
		if strings.Contains(body, checkWords) {
			return true
		}
	}
	return false
}

func stayedOnTheFirstChoice(t *testing.T, app *App, first, later *fakeProvider) {
	t.Helper()
	if n := later.heard(); n != 0 {
		t.Fatalf("the later choice heard %d request(s): turns %d, checks %d", n, len(later.turnBodies()), len(later.checkBodies()))
	}
	if first.turnSaying("second question") == "" {
		t.Fatal("the next turn did not ask the first choice")
	}
	if notices := operatorNotices(t, app, "failover_"); len(notices) != 0 {
		t.Fatalf("a move was told to the operator: %q", notices)
	}
}

func anyTurn(t *testing.T, app *App, msg string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := app.acquireTurn(ctx); err != nil {
		t.Fatalf("acquire turn: %v", err)
	}
	_, _ = app.observeChat(ctx, msg, func(kind, name, args string) {})
}

func TestAfterTheFirstChoiceFailsTheNextTurnUsesTheNextAndSaysSo(t *testing.T) {
	a := newFakeProvider(t, "A", "fake-a", withAnswer(failFirst(1, http.StatusServiceUnavailable)))
	b := newFakeProvider(t, "B", "fake-b")
	app := failoverHost(t, a, []*fakeProvider{b}, listing(b))

	failingTurn(t, app, "first question")
	operatorTurn(t, app, "second question")

	second := b.turnSaying("second question")
	if second == "" {
		t.Fatalf("the turn after the failure did not reach B (A was asked %d turn(s))", len(a.turnBodies()))
	}
	if a.turnSaying("second question") != "" {
		t.Fatal("the turn after the failure asked A as well")
	}
	want := "### Model changed\nYour last turn ended because fake-a (provider entry \"A\") failed: the provider reported a server error. " +
		"What that turn had already done stands; do not repeat it. From this turn you answer with fake-b (provider entry \"B\"), the next on your operator's list. " +
		"You will return to fake-a (provider entry \"A\") when it answers again, and you will be told."
	if !strings.Contains(sentText(t, second), want) {
		t.Fatalf("the identity was not told the move in the approved words:\n%s", sentText(t, second))
	}
	notices := operatorNotices(t, app, "failover_")
	told := regexp.MustCompile(`^A \(fake-a\) failed at \d\d:\d\d \(the provider reported a server error\)\. Your last message was not answered\. ` +
		regexp.QuoteMeta(app.identityNameForPress()) + ` is now answering with B \(fake-b\), the next on your list\. AII OS will switch back when A \(fake-a\) answers again\.$`)
	if len(notices) != 1 || !told.MatchString(notices[0]) {
		t.Fatalf("the operator was not told the move in the approved words: %q", notices)
	}
	var provider string
	if err := app.store.DB().QueryRow(`SELECT provider FROM turn_metrics WHERE turn_id IS NOT NULL ORDER BY ts_ms DESC LIMIT 1`).Scan(&provider); err != nil || provider != "B" {
		t.Fatalf("turn 2's metrics name %q (%v), want B", provider, err)
	}
}

func TestNoSwitchHappensInsideATurn(t *testing.T) {
	t.Run("a turn that called a tool and then failed", func(t *testing.T) {
		a := newFakeProvider(t, "A", "fake-a", withAnswer(func(n int, w http.ResponseWriter, r *http.Request) {
			switch n {
			case 1:
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, callReply("", toolCall("c1", "ls", `{"path":"."}`)))
			case 2:
				http.Error(w, "fixture provider failure", http.StatusServiceUnavailable)
			default:
				noted(w)
			}
		}))
		b := newFakeProvider(t, "B", "fake-b")
		app := failoverHost(t, a, []*fakeProvider{b}, listing(b))
		failingTurn(t, app, "first question")
		if n := len(b.turnBodies()); n != 0 {
			t.Fatalf("B was asked %d turn request(s) in the turn A failed", n)
		}
		if n := len(a.turnBodies()); n != 2 {
			t.Fatalf("rig: A was asked %d request(s) in the failing turn; want its two rounds", n)
		}
		operatorTurn(t, app, "second question")
		second := b.turnSaying("second question")
		if second == "" {
			t.Fatal("the next turn did not reach B")
		}
		if !strings.Contains(sentText(t, second), "This turn ended without a reply: the model provider failed: HTTP 503") {
			t.Fatalf("the failed turn's note is not today's:\n%s", sentText(t, second))
		}
	})
	t.Run("a reply the connection cut after some text", func(t *testing.T) {
		a := newFakeProvider(t, "A", "fake-a", withAnswer(func(n int, w http.ResponseWriter, r *http.Request) {
			if n == 1 {
				w.Header().Set("Content-Type", "text/event-stream")
				io.WriteString(w, "data: {\"id\":\"r\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"I was saying\"}}]}\n\n")
				w.(http.Flusher).Flush()
				panic(http.ErrAbortHandler)
			}
			noted(w)
		}))
		b := newFakeProvider(t, "B", "fake-b")
		app := failoverHost(t, a, []*fakeProvider{b}, listing(b))
		failingTurn(t, app, "first question")
		if n := len(b.turnBodies()); n != 0 {
			t.Fatalf("B was asked %d turn request(s) in the turn A failed", n)
		}
		operatorTurn(t, app, "second question")
		second := b.turnSaying("second question")
		if second == "" {
			t.Fatal("the next turn did not reach B")
		}
		if !strings.Contains(sentText(t, second), "failed: the provider could not be reached.") {
			t.Fatalf("the cut is not told by its neutral cause:\n%s", sentText(t, second))
		}
	})
}

func TestTheFirstChoiceIsUsedAgainWhenItAnswersAndThatIsSaid(t *testing.T) {
	const canary = "CANARY-7f3a-in-the-identitys-words-only"
	a := newFakeProvider(t, "A", "fake-a", withAnswer(failFirst(1, http.StatusServiceUnavailable)))
	b := newFakeProvider(t, "B", "fake-b")
	app := failoverHost(t, a, []*fakeProvider{b}, listing(b))
	setBeat(app, 20*time.Millisecond)

	failingTurn(t, app, "first question "+canary)
	operatorTurn(t, app, "second question")
	if b.turnSaying("second question") == "" {
		t.Fatal("rig: the turns did not move to B")
	}
	waitFor(t, "a probe of the first choice to pass", func() bool { return firstChoiceFound(app) })
	operatorTurn(t, app, "third question")

	third := a.turnSaying("third question")
	if third == "" {
		t.Fatalf("the turn after the first choice answered again did not reach it (B was asked %d turn(s))", len(b.turnBodies()))
	}
	want := "### Model changed\nfake-a (provider entry \"A\") answers again. From this turn you answer with it, your operator's first choice; until your last turn it was fake-b (provider entry \"B\")."
	if !strings.Contains(sentText(t, third), want) {
		t.Fatalf("the identity was not told the return in the approved words:\n%s", sentText(t, third))
	}
	notices := operatorNotices(t, app, "failover_")
	if back := "A (fake-a) answers again. " + app.identityNameForPress() + " is back on it."; len(notices) != 2 || notices[1] != back {
		t.Fatalf("the operator was not told the return in the approved words: %q", notices)
	}
	if !heldCheck(a) {
		t.Fatal("rig: the first choice was never probed")
	}
	for _, body := range append(a.checkBodies(), b.checkBodies()...) {
		if strings.Contains(body, canary) {
			t.Fatalf("a probe carried the identity's words: %s", body)
		}
	}
}

func TestAStopOrATurnDeadlineDoesNotMoveTheProvider(t *testing.T) {
	t.Run("the operator's stop", func(t *testing.T) {
		var host atomic.Pointer[App]
		a := newFakeProvider(t, "A", "fake-a", withAnswer(func(n int, w http.ResponseWriter, r *http.Request) {
			if n > 1 {
				noted(w)
				return
			}
			if app := host.Load(); app == nil || !app.CancelTurn() {
				t.Error("there was no running turn to stop")
			}
			select {
			case <-r.Context().Done():
			case <-time.After(10 * time.Second):
				t.Error("the stopped turn never abandoned its request")
			}
		}))
		b := newFakeProvider(t, "B", "fake-b")
		app := failoverHost(t, a, []*fakeProvider{b}, listing(b))
		host.Store(app)
		failingTurn(t, app, "first question")
		operatorTurn(t, app, "second question")
		stayedOnTheFirstChoice(t, app, a, b)
	})
	t.Run("the turn's own deadline", func(t *testing.T) {
		a := newFakeProvider(t, "A", "fake-a", withAnswer(func(n int, w http.ResponseWriter, r *http.Request) {
			if n > 1 {
				noted(w)
				return
			}
			select {
			case <-r.Context().Done():
			case <-time.After(20 * time.Second):
			}
		}))
		b := newFakeProvider(t, "B", "fake-b")
		app := failoverHost(t, a, []*fakeProvider{b}, listing(b))
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := app.acquireTurn(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := app.observeChat(ctx, "first question", func(kind, name, args string) {}); err == nil {
			t.Fatal("rig: the turn outlived its deadline")
		}
		operatorTurn(t, app, "second question")
		stayedOnTheFirstChoice(t, app, a, b)
	})
}

func TestARefusalOrEmptyReplyOrHostRefusalDoesNotMoveTheProvider(t *testing.T) {
	once := func(body string) func(int, http.ResponseWriter, *http.Request) {
		return func(n int, w http.ResponseWriter, r *http.Request) {
			if n > 1 {
				noted(w)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, body)
		}
	}
	for _, c := range []struct {
		name   string
		answer func(int, http.ResponseWriter, *http.Request)
		admits int
	}{
		{"the model's refusal", once(chatReply("", "refusal", nil, defaultReplyUsage)), 0},
		{"an empty reply", once(`{"id":"r","model":"fake","choices":[],"usage":{"prompt_tokens":1,"completion_tokens":0,"total_tokens":1}}`), 0},

		{"a request refused for itself (400)", failFirst(3, http.StatusBadRequest), 0},
		{"a 408", failFirst(1, http.StatusRequestTimeout), 0},
		{"a refused key (401)", failFirst(1, http.StatusUnauthorized), 0},
		{"the host's admission refusal", nil, 50},
	} {
		t.Run(c.name, func(t *testing.T) {
			var setup []func(*fakeProvider)
			if c.answer != nil {
				setup = append(setup, withAnswer(c.answer))
			}
			a := newFakeProvider(t, "A", "fake-a", setup...)
			b := newFakeProvider(t, "B", "fake-b")
			app := failoverHost(t, a, []*fakeProvider{b}, listing(b))
			if c.admits > 0 {
				activateFirstChoice(t, app, c.admits)
			}
			anyTurn(t, app, "first question")
			if c.admits > 0 {
				activateFirstChoice(t, app, 0)
			}
			operatorTurn(t, app, "second question")
			stayedOnTheFirstChoice(t, app, a, b)
		})
	}
}

func activateFirstChoice(t *testing.T, app *App, admits int) {
	t.Helper()
	cfg := app.configSnapshot()
	reg, err := app.loadProviders()
	if err != nil {
		t.Fatal(err)
	}
	cc, entry, err := app.resolveLLMConfig(cfg, reg)
	if err != nil {
		t.Fatal(err)
	}
	if admits == 0 {
		admits, _ = promptBudgetFor(entry, promptCeilingFor(cfg, entry, cc.Model))
	}
	client := app.newLLMClient(cc, admits)
	if err := app.acquireTurn(t.Context()); err != nil {
		t.Fatal(err)
	}
	app.activateLLMRuntime(client, entry, cfg)
	app.releaseTurn()
}

func TestTheHostNeverReordersTheList(t *testing.T) {
	prime := newFakeProvider(t, "Prime", "fake-prime", withAnswer(failFirst(1, http.StatusServiceUnavailable)))
	yonder := newFakeProvider(t, "Yonder", "fake-yonder", func(p *fakeProvider) { p.down = true })
	able := newFakeProvider(t, "Able", "fake-able")
	app := failoverHost(t, prime, []*fakeProvider{yonder, able}, listing(yonder, able))
	path := app.configSnapshot().SourcePath
	before, beforeErr := os.ReadFile(path)

	failingTurn(t, app, "first question")
	operatorTurn(t, app, "second question")

	if !heldCheck(yonder) {
		t.Fatal("the first later choice was never tried")
	}
	second := able.turnSaying("second question")
	if second == "" {
		t.Fatal("the second later choice did not answer the next turn")
	}
	if !strings.Contains(sentText(t, second), "fake-yonder (provider entry \"Yonder\") was skipped: the provider reported a server error.") {
		t.Fatalf("the skip was not told to the identity:\n%s", sentText(t, second))
	}
	notices := operatorNotices(t, app, "failover_")
	if len(notices) != 1 || !strings.HasSuffix(notices[0], " Skipped Yonder (fake-yonder): the provider reported a server error.") {
		t.Fatalf("the skip was not told to the operator: %q", notices)
	}
	after, afterErr := os.ReadFile(path)
	if (beforeErr == nil) != (afterErr == nil) || !bytes.Equal(before, after) {
		t.Fatal("config.json was written by the host")
	}
	want := []FailoverChoice{{Provider: "Yonder", Model: "fake-yonder"}, {Provider: "Able", Model: "fake-able"}}
	if got := app.configSnapshot().LLM.Failover; !reflect.DeepEqual(got, want) {
		t.Fatalf("the list in force is %v; the file's is %v", got, want)
	}
	card := app.configState().LLM.Failover
	if len(card) != 2 || card[0].Provider != "Yonder" || card[1].Provider != "Able" {
		t.Fatalf("the Model card lists %+v; the file's order is Yonder, Able", card)
	}
}

func TestAListEntryWithNoUsableCredentialIsReportedAtLoadAndRefusedAtTheDoor(t *testing.T) {
	dir := t.TempDir()
	providers := `{"providers":[
		{"name":"test","api_type":"openai","url":"https://x","api_key":"sk-x","default_model":"m","default":true},
		{"name":"Keyless","api_type":"openai","url":"https://keyless.invalid/v1","default_model":"k","models":["k"]},
		{"name":"Voice","api_type":"openai","url":"https://voice.invalid/v1","chat":false,"speech":{},"default_model":"v"},
		{"name":"Broken","api_type":"carrier-pigeon","url":"https://broken.invalid/v1","default_model":"b"},
		{"name":"Good","api_type":"openai","url":"https://good.invalid/v1","api_key":"sk-good","default_model":"g","models":["g"]}
	]}`
	if err := os.WriteFile(filepath.Join(dir, "providers.json"), []byte(providers), 0o600); err != nil {
		t.Fatal(err)
	}

	for name, list := range map[string]string{
		"no-provider":  `[{"model":"g"}]`,
		"named-twice":  `[{"provider":"Good","model":"g"},{"provider":"Good","model":"g"}]`,
		"first-choice": `[{"provider":"test","model":"m"}]`,
	} {
		path := filepath.Join(dir, name+".json")
		if err := os.WriteFile(path, []byte(`{"llm":{"provider":"test","model":"m","failover":`+list+`}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadConfig(path); err == nil || !strings.Contains(err.Error(), "llm.failover[") {
			t.Errorf("%s: the load took a list no reading can follow: %v", name, err)
		}
	}

	logs := logsink.CaptureForTest(t)
	cfg := defaultConfig()
	cfg.SourcePath = filepath.Join(dir, "config.json")
	cfg.LLM = LLMConfig{Provider: "test", Model: "m", Failover: []FailoverChoice{{Provider: "Keyless"}, {Provider: "Voice"}, {Provider: "Broken"}, {Provider: "Nowhere"}, {Provider: "Good", Model: "g"}}}
	loaded := New(cfg)
	t.Cleanup(func() { stopAppBackground(t, loaded) })
	loaded.failoverMoved(loaded.configSnapshot(), true)
	for i, name := range []string{"Keyless", "Voice", "Broken", "Nowhere"} {
		if !logs.Contains(fmt.Sprintf("llm.failover[%d]", i)) {
			t.Errorf("%s, which no turn could be sent to, was not reported at load", name)
		}
	}
	if logs.Contains("llm.failover[4]") {
		t.Error("a choice that resolves with a key was reported")
	}
	if got := len(loaded.configSnapshot().LLM.Failover); got != 5 {
		t.Errorf("the load kept %d of the five choices; a reported one is kept", got)
	}

	door := New(&Config{LLM: LLMConfig{Provider: "test", Model: "m"}, SourcePath: filepath.Join(dir, "config.json")})
	t.Cleanup(func() { stopAppBackground(t, door) })
	choice := func(provider, model string) map[string]any {
		return map[string]any{"provider": provider, "model": model}
	}
	for _, c := range []struct {
		name string
		list []any
	}{
		{"no credential", []any{choice("Keyless", "")}},
		{"speech only", []any{choice("Voice", "")}},
		{"broken", []any{choice("Broken", "")}},
		{"unknown", []any{choice("Nowhere", "")}},
		{"named twice", []any{choice("Good", "g"), choice("Good", "g")}},
		{"the first choice again", []any{choice("test", "m")}},
		{"no provider", []any{choice("", "g")}},
	} {
		if _, err := door.applyConfigChange(map[string]any{"llm.failover": c.list}); err == nil {
			t.Errorf("%s: the door took it", c.name)
		}
	}
	if _, err := door.applyConfigChange(map[string]any{"llm.failover": []any{choice("Good", "g")}}); err != nil {
		t.Fatalf("a list that resolves was refused: %v", err)
	}
	if got := door.configSnapshot().LLM.Failover; !reflect.DeepEqual(got, []FailoverChoice{{Provider: "Good", Model: "g"}}) {
		t.Fatalf("the door saved %v", got)
	}
}

func TestALaterChoiceThatCannotHoldTheIdentityIsSkippedAndSaid(t *testing.T) {
	a := newFakeProvider(t, "A", "fake-a", withAnswer(failFirst(1, http.StatusServiceUnavailable)))
	small := newFakeProvider(t, "Small", "fake-small", func(p *fakeProvider) { p.window, p.output = 12_000, 1_024 })
	c := newFakeProvider(t, "C", "fake-c")
	app := failoverHost(t, a, []*fakeProvider{small, c}, listing(small, c))
	logs := logsink.CaptureForTest(t)

	failingTurn(t, app, "first question")
	operatorTurn(t, app, "second question")

	if c.turnSaying("second question") == "" {
		t.Fatal("the next choice did not answer the next turn")
	}
	if n := len(small.checkBodies()) + len(small.turnBodies()); n != 0 {
		t.Fatalf("a model that cannot hold the identity was asked %d request(s)", n)
	}
	if !logs.Contains(`llm.failover[0] (provider "Small"`) || !logs.Contains("cannot hold this identity") {
		t.Fatalf("the skip was not said:\n%s", logs.String())
	}
	skipToldToBoth(t, app, c.turnSaying("second question"), `fake-small (provider entry "Small")`, "Small (fake-small)", skipWindow)
}

func skipToldToBoth(t *testing.T, app *App, body, toIdentity, toOperator, reason string) {
	t.Helper()
	if body == "" {
		t.Fatal("rig: the turn the move reached was not found")
	}
	if said := toIdentity + " was skipped: " + reason + "."; !strings.Contains(sentText(t, body), said) {
		t.Fatalf("the identity was not told %q:\n%s", said, sentText(t, body))
	}
	notices := operatorNotices(t, app, "failover_")
	if told := " Skipped " + toOperator + ": " + reason + "."; len(notices) != 1 || !strings.HasSuffix(notices[0], told) {
		t.Fatalf("the operator was not told %q: %q", told, notices)
	}
}

func TestAReloadWhileFailedOverDoesNotSwitchBackSilently(t *testing.T) {
	a := newFakeProvider(t, "A", "fake-a", func(p *fakeProvider) { p.down = true })
	b := newFakeProvider(t, "B", "fake-b")
	app := failoverHost(t, a, []*fakeProvider{b}, listing(b))
	failingTurn(t, app, "first question")
	operatorTurn(t, app, "second question")
	if b.turnSaying("second question") == "" {
		t.Fatal("rig: the turns did not move to B")
	}
	cfg := app.configSnapshot()
	if _, err := saveConfig(&cfg); err != nil {
		t.Fatal(err)
	}
	app.reloadConfig()
	operatorTurn(t, app, "third question")
	third := b.turnSaying("third question")
	if third == "" {
		t.Fatalf("the reload put the turns back on A (asked %d turn(s))", len(a.turnBodies()))
	}
	if strings.Contains(sentText(t, third), "Model changed") {
		t.Fatal("the identity was told of a change nobody made")
	}
}

func TestEveryListedKeyIsHeldBySecretScreen(t *testing.T) {
	dir := t.TempDir()
	own := "ListedKeyWithNoShape" + strings.Repeat("r", 12)
	fromEnv := "ListedEnvKeyWithNoShape" + strings.Repeat("t", 12)
	t.Setenv("AII_TEST_FAILOVER_KEY", fromEnv)
	writeTestProviders(t, dir, harnessEntry,
		providerEntry{Name: "Own", APIType: "openai", URL: "https://own.invalid/v1", APIKey: own, DefaultModel: "o", Models: []string{"o"}},
		providerEntry{Name: "Env", APIType: "openai", URL: "https://env.invalid/v1", APIKeyEnv: "AII_TEST_FAILOVER_KEY", DefaultModel: "e", Models: []string{"e"}})
	a := resolverApp(dir, LLMConfig{Provider: "test", Model: "m", Failover: []FailoverChoice{{Provider: "Own"}, {Provider: "Env"}}})
	t.Cleanup(func() { stopAppBackground(t, a) })
	reg, err := a.loadProviders()
	if err != nil {
		t.Fatal(err)
	}
	_, entry, err := a.resolveLLMConfig(a.configSnapshot(), reg)
	if err != nil {
		t.Fatal(err)
	}
	a.adoptRuntime(entry, nil)
	a.failoverMoved(a.configSnapshot(), true)
	held := a.heldSecrets()
	for _, key := range []string{own, fromEnv} {
		removed, _, err := secretscreen.Find(ledger.EventExperienceCreate, []byte(`{"id":"e1","content":"it is `+key+`."}`), held)
		if err != nil || len(removed) != 1 || removed[0].Kind != secretscreen.KindHeld {
			t.Errorf("a listed key is not held: %v %+v", err, removed)
		}
	}
}

func TestEveryChoiceFailingReturnsToTheFirstAndSaysSo(t *testing.T) {
	notBack := func(t *testing.T, said string, notices []string) {
		t.Helper()
		if strings.Contains(said, "answers again. From this turn") {
			t.Fatalf("the identity was told the first choice answers again:\n%s", said)
		}
		for _, n := range notices {
			if strings.Contains(n, "is back on it") {
				t.Fatalf("the operator was told the first choice answers again: %q", n)
			}
		}
	}
	t.Run("from a later choice", func(t *testing.T) {
		a := newFakeProvider(t, "A", "fake-a", withAnswer(failFirst(1, http.StatusServiceUnavailable)))
		b := newFakeProvider(t, "B", "fake-b", withAnswer(func(n int, w http.ResponseWriter, r *http.Request) {
			if n == 2 {
				http.Error(w, "fixture provider failure", http.StatusServiceUnavailable)
				return
			}
			noted(w)
		}))
		c := newFakeProvider(t, "C", "fake-c", func(p *fakeProvider) { p.down = true })
		app := failoverHost(t, a, []*fakeProvider{b, c}, listing(b, c))

		failingTurn(t, app, "first question")
		operatorTurn(t, app, "second question")
		if b.turnSaying("second question") == "" {
			t.Fatal("rig: the turns did not move to B")
		}
		failingTurn(t, app, "third question")
		operatorTurn(t, app, "fourth question")

		fourth := a.turnSaying("fourth question")
		if fourth == "" {
			t.Fatal("the turn after the list ran out did not use the first choice")
		}
		said := sentText(t, fourth)
		if want := "### Model changed\nEvery provider on your operator's list failed; this turn uses the first choice, fake-a (provider entry \"A\"), again.\nfake-c (provider entry \"C\") was skipped: the provider reported a server error."; !strings.Contains(said, want) {
			t.Fatalf("the identity was not told in the approved words:\n%s", said)
		}
		notices := operatorNotices(t, app, "failover_")
		told := regexp.MustCompile(`^B \(fake-b\) failed at \d\d:\d\d \(the provider reported a server error\)\. Your last message was not answered\. Every provider on your list failed; ` +
			regexp.QuoteMeta(app.identityNameForPress()) + ` is answering with your first choice, A \(fake-a\), again\. Skipped C \(fake-c\): the provider reported a server error\.$`)
		if len(notices) != 2 || !told.MatchString(notices[1]) {
			t.Fatalf("the operator was not told the list ran out: %q", notices)
		}
		notBack(t, said, notices)
	})
	t.Run("from the first choice", func(t *testing.T) {
		a := newFakeProvider(t, "A", "fake-a", withAnswer(failFirst(1, http.StatusServiceUnavailable)))
		b := newFakeProvider(t, "B", "fake-b", func(p *fakeProvider) { p.down = true })
		app := failoverHost(t, a, []*fakeProvider{b}, listing(b))

		failingTurn(t, app, "first question")
		operatorTurn(t, app, "second question")

		second := a.turnSaying("second question")
		if second == "" {
			t.Fatal("the turn after the list ran out did not use the first choice")
		}
		said := sentText(t, second)
		if want := "### Model\nEvery provider on your operator's list failed; this turn uses the first choice, fake-a (provider entry \"A\"), again.\nfake-b (provider entry \"B\") was skipped: the provider reported a server error."; !strings.Contains(said, want) {
			t.Fatalf("the identity was not told in the approved words:\n%s", said)
		}
		notices := operatorNotices(t, app, "failover_")
		if len(notices) != 1 || !strings.Contains(notices[0], "Every provider on your list failed;") {
			t.Fatalf("the operator was not told the list ran out: %q", notices)
		}
		notBack(t, said, notices)
	})
}

func TestAnIdleTimeoutMovesTheProviderAndTheTurnDeadlineDoesNot(t *testing.T) {
	silent := func(n int, w http.ResponseWriter, r *http.Request) {
		if n > 1 {
			noted(w)
			return
		}
		select {
		case <-r.Context().Done():
		case <-time.After(20 * time.Second):
		}
	}
	t.Run("the client's ceiling", func(t *testing.T) {
		a := newFakeProvider(t, "A", "fake-a", withAnswer(silent))
		b := newFakeProvider(t, "B", "fake-b")
		app := failoverHost(t, a, []*fakeProvider{b}, func(l *LLMConfig) { listing(b)(l); l.TimeoutSeconds = 1 })
		failingTurn(t, app, "first question")
		operatorTurn(t, app, "second question")
		second := b.turnSaying("second question")
		if second == "" {
			t.Fatal("a provider silent past the client's ceiling did not move the next turn")
		}
		if !strings.Contains(sentText(t, second), "failed: the provider could not be reached.") {
			t.Fatalf("the silence is not told by its neutral cause:\n%s", sentText(t, second))
		}

		if !strings.Contains(sentText(t, second), "This turn ended without a reply: the provider could not be reached.") {
			t.Fatalf("the failed turn's line does not say the provider could not be reached:\n%s", sentText(t, second))
		}
	})
	t.Run("the turn's deadline", func(t *testing.T) {
		a := newFakeProvider(t, "A", "fake-a", withAnswer(silent))
		b := newFakeProvider(t, "B", "fake-b")
		app := failoverHost(t, a, []*fakeProvider{b}, func(l *LLMConfig) { listing(b)(l); l.TimeoutSeconds = 30 })
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := app.acquireTurn(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := app.observeChat(ctx, "first question", func(kind, name, args string) {}); err == nil {
			t.Fatal("rig: the turn outlived its deadline")
		}
		operatorTurn(t, app, "second question")
		stayedOnTheFirstChoice(t, app, a, b)

		if !strings.Contains(sentText(t, a.turnSaying("second question")), "This turn ended without a reply: the turn ran out of time.") {
			t.Fatalf("the turn out of its own time is not told so:\n%s", sentText(t, a.turnSaying("second question")))
		}
	})
}

func TestNoBackgroundPassFollowsAFailover(t *testing.T) {
	const marker = "BACKGROUND-PASS-4c1e"
	var host atomic.Pointer[App]
	var asked atomic.Bool
	a := newFakeProvider(t, "A", "fake-a", withAnswer(failFirst(1, http.StatusServiceUnavailable)), func(p *fakeProvider) { p.embeddings = "embed-a" })
	b := newFakeProvider(t, "B", "fake-b", func(p *fakeProvider) {
		p.embeddings = "embed-b"
		p.during = func(n int) {
			app := host.Load()
			if app == nil || !asked.CompareAndSwap(false, true) {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			passes := facilityLLM{app.llmSwap, app}
			_, _, _ = passes.ChatSimple(ctx, "a facility's system", "a facility's pass "+marker)
			_, _ = passes.Chat(ctx, []llm.Message{{Role: "user", Content: "a facility's chat " + marker}}, llm.ChatOptions{})
			_, _ = app.activeRunTarget("").client.Chat(ctx, []llm.Message{{Role: "user", Content: "a spawned run " + marker}}, llm.ChatOptions{})
			_, _, _ = providerEmbedder{app}.Embed(ctx, []string{"a memory " + marker})
		}
	})
	app := failoverHost(t, a, []*fakeProvider{b}, listing(b))
	host.Store(app)

	failingTurn(t, app, "first question")
	operatorTurn(t, app, "second question")

	if b.turnSaying("second question") == "" || !asked.Load() {
		t.Fatal("rig: no background pass was asked while a turn on B was in flight")
	}
	for _, body := range b.turnBodies() {
		if strings.Contains(body, marker) {
			t.Fatalf("a background pass reached B: %.300s", body)
		}
	}
	for _, other := range b.otherRequests() {
		if strings.Contains(other, "embeddings") {
			t.Fatalf("memory's text reached B: %s", other)
		}
	}
	reached := 0
	for _, body := range a.turnBodies() {
		if strings.Contains(body, marker) {
			reached++
		}
	}
	if reached != 3 {
		t.Fatalf("%d of the three model calls of the background passes reached A", reached)
	}
	embedded := false
	for _, other := range a.otherRequests() {
		embedded = embedded || strings.Contains(other, "embeddings")
	}
	if !embedded {
		t.Fatal("memory's embeddings did not go to A")
	}
}

func TestTheModelCardListsTheListAndStatusNamesTheProviderInUse(t *testing.T) {
	a := newFakeProvider(t, "A", "fake-a", withAnswer(failFirst(1, http.StatusServiceUnavailable)))
	b := newFakeProvider(t, "B", "fake-b")
	app := failoverHost(t, a, []*fakeProvider{b}, func(l *LLMConfig) {
		listing(b)(l)
		l.Failover = append(l.Failover, FailoverChoice{Provider: "Nowhere"})
	})
	st := app.configState().LLM
	if st.AnsweringProvider != "" || st.AnsweringModel != "" {
		t.Fatalf("on the first choice the state names %q %q as answering", st.AnsweringProvider, st.AnsweringModel)
	}
	if len(st.Failover) != 2 || st.Failover[0] != (dashboard.FailoverChoiceState{Provider: "B", Model: "fake-b"}) ||
		st.Failover[1].Provider != "Nowhere" || st.Failover[1].Problem == "" {
		t.Fatalf("the Model card's list: %+v", st.Failover)
	}

	failingTurn(t, app, "first question")
	operatorTurn(t, app, "second question")

	st = app.configState().LLM
	if st.AnsweringProvider != "B" || st.AnsweringModel != "fake-b" {
		t.Fatalf("Status is told %q %q answer; B does", st.AnsweringProvider, st.AnsweringModel)
	}
	if st.ResolvedProvider != "A" {
		t.Fatalf("the first choice in the state became %q", st.ResolvedProvider)
	}
}

func TestAProbeThatOutlivesItsConfigurationIsNotAdopted(t *testing.T) {
	t.Run("the list was edited while a later choice was proved", func(t *testing.T) {
		hold := make(chan struct{})
		a := newFakeProvider(t, "A", "fake-a", withAnswer(failFirst(1, http.StatusServiceUnavailable)))
		b := newFakeProvider(t, "B", "fake-b", func(p *fakeProvider) { p.hold = hold })
		app := failoverHost(t, a, []*fakeProvider{b}, listing(b))
		failingTurn(t, app, "first question")
		waitFor(t, "B's check to be held", func() bool { return heldCheck(b) })
		if _, err := app.applyConfigChange(map[string]any{"llm.failover": nil}); err != nil {
			t.Fatal(err)
		}
		close(hold)
		operatorTurn(t, app, "second question")
		if b.turnSaying("second question") != "" {
			t.Fatal("a probe made for the old list moved the turn to B")
		}
		second := a.turnSaying("second question")
		if second == "" || strings.Contains(sentText(t, second), "Model changed") {
			t.Fatal("the turn after the edit did not stay, unsaid, on the first choice")
		}
		if notices := operatorNotices(t, app, "failover_"); len(notices) != 0 {
			t.Fatalf("a dropped finding was told: %q", notices)
		}
	})
	t.Run("the later choice moved under the same name", func(t *testing.T) {
		hold := make(chan struct{})
		a := newFakeProvider(t, "A", "fake-a", withAnswer(failFirst(1, http.StatusServiceUnavailable)))
		b := newFakeProvider(t, "B", "fake-b", func(p *fakeProvider) { p.hold = hold })
		moved := newFakeProvider(t, "B", "fake-b")
		app := failoverHost(t, a, []*fakeProvider{b}, listing(b))
		failingTurn(t, app, "first question")
		waitFor(t, "B's check to be held", func() bool { return heldCheck(b) })
		writeTestProviders(t, filepath.Dir(app.configSnapshot().SourcePath), harnessEntry, a.entry(), moved.entry())
		close(hold)
		operatorTurn(t, app, "second question")
		if b.turnSaying("second question") != "" || moved.turnSaying("second question") != "" {
			t.Fatal("a probe of B's old address moved the turn")
		}
		if a.turnSaying("second question") == "" {
			t.Fatal("the turn did not stay on the first choice")
		}
		if notices := operatorNotices(t, app, "failover_"); len(notices) != 0 {
			t.Fatalf("a dropped finding was told: %q", notices)
		}
	})
	t.Run("the first choice moved under the same name", func(t *testing.T) {
		hold := make(chan struct{})
		a := newFakeProvider(t, "A", "fake-a", withAnswer(failFirst(1, http.StatusServiceUnavailable)), func(p *fakeProvider) { p.hold = hold })
		moved := newFakeProvider(t, "A", "fake-a", func(p *fakeProvider) { p.down = true })
		b := newFakeProvider(t, "B", "fake-b")
		app := failoverHost(t, a, []*fakeProvider{b}, listing(b))
		setBeat(app, 20*time.Millisecond)
		failingTurn(t, app, "first question")
		operatorTurn(t, app, "second question")
		if b.turnSaying("second question") == "" {
			t.Fatal("rig: the turns did not move to B")
		}
		waitFor(t, "the check of the first choice to be held", func() bool { return heldCheck(a) })
		writeTestProviders(t, filepath.Dir(app.configSnapshot().SourcePath), harnessEntry, moved.entry(), b.entry())
		close(hold)
		waitFor(t, "the held check to pass", func() bool { return firstChoiceFound(app) })
		operatorTurn(t, app, "third question")
		third := b.turnSaying("third question")
		if third == "" {
			t.Fatal("a late finding that the first choice answers moved the turn")
		}
		if strings.Contains(sentText(t, third), "answers again. From this turn") {
			t.Fatal("the identity was told the first choice answers again")
		}
		for _, n := range operatorNotices(t, app, "failover_") {
			if strings.Contains(n, "is back on it") {
				t.Fatalf("the operator was told the first choice answers again: %q", n)
			}
		}
	})
}

func TestAToolThatCompletedBeforeTheFailureIsNotRepeatedAfterTheSwitch(t *testing.T) {
	a := newFakeProvider(t, "A", "fake-a", withAnswer(func(n int, w http.ResponseWriter, r *http.Request) {
		switch n {
		case 1:
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, callReply("", toolCall("w1", "write", `{"file_path":"effect.txt","content":"done once"}`)))
		case 2:
			http.Error(w, "fixture provider failure", http.StatusServiceUnavailable)
		default:
			noted(w)
		}
	}))
	b := newFakeProvider(t, "B", "fake-b")
	app := failoverHost(t, a, []*fakeProvider{b}, listing(b))

	failingTurn(t, app, "first question")
	operatorTurn(t, app, "second question")

	second := b.turnSaying("second question")
	if second == "" {
		t.Fatal("the next turn did not reach B")
	}
	raw, err := os.ReadFile(filepath.Join(app.configSnapshot().Tools.CWD, "effect.txt"))
	if err != nil || string(raw) != "done once" {
		t.Fatalf("rig: the write did not run in the failed turn: %q %v", raw, err)
	}
	var writes int
	if err := app.store.DB().QueryRow(`SELECT COUNT(*) FROM conversations WHERE source_kind = 'tool' AND kind = 'tool_call' AND json_extract(details, '$.tool') = 'write'`).Scan(&writes); err != nil || writes != 1 {
		t.Fatalf("the write is recorded %d time(s) (%v); it ran once", writes, err)
	}
	if !strings.Contains(sentText(t, second), "What that turn had already done stands; do not repeat it.") {
		t.Fatalf("B was not told what the failed turn did stands:\n%s", sentText(t, second))
	}
	var req struct {
		Messages []struct {
			ToolCalls []json.RawMessage `json:"tool_calls"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(second), &req); err != nil {
		t.Fatal(err)
	}
	for _, m := range req.Messages {
		if len(m.ToolCalls) > 0 {
			t.Fatal("B was sent the failed turn's tool call to answer")
		}
	}
	if n := len(b.turnBodies()); n != 1 {
		t.Fatalf("B was asked %d turn request(s); the failed turn's message is not answered again by the host", n)
	}
}

func TestTheOperatorIsToldWhatBecameOfTheFailedTurnByWhoStartedIt(t *testing.T) {
	for _, c := range []struct {
		source string
		said   string
	}{
		{turnSourceOperator, `Your last message was not answered\.`},
		{turnSourceTimer, `The timer turn at \d\d:\d\d was not completed\.`},
		{turnSourceArrival, `The arrival turn at \d\d:\d\d was not completed\.`},
		{turnSourceHarvest, `A turn at \d\d:\d\d was not completed\.`},
		{"", `A turn at \d\d:\d\d was not completed\.`},
	} {
		t.Run("origin "+c.source, func(t *testing.T) {
			a := newFakeProvider(t, "A", "fake-a")
			b := newFakeProvider(t, "B", "fake-b")
			app := failoverHost(t, a, []*fakeProvider{b}, listing(b))

			if _, moving := app.failoverAfter(withTurnSource(t.Context(), c.source), &llm.HTTPError{StatusCode: http.StatusServiceUnavailable}, nil); !moving {
				t.Fatal("rig: an unavailable first choice did not start the proof of the list")
			}
			operatorTurn(t, app, "second question")
			if b.turnSaying("second question") == "" {
				t.Fatal("rig: the next turn did not move to B")
			}
			told := regexp.MustCompile(`^A \(fake-a\) failed at \d\d:\d\d \(the provider reported a server error\)\. ` + c.said + ` ` +
				regexp.QuoteMeta(app.identityNameForPress()) + ` is now answering with B \(fake-b\), the next on your list\. AII OS will switch back when A \(fake-a\) answers again\.$`)
			if notices := operatorNotices(t, app, "failover_"); len(notices) != 1 || !told.MatchString(notices[0]) {
				t.Fatalf("the operator was not told what became of the %q turn: %q", c.source, notices)
			}
		})
	}

	for _, source := range []string{turnSourceSteer, turnSourceVoice, turnSourceContinuation} {
		if got, want := turnNotCompleted(source, "14:02"), "A turn at 14:02 was not completed."; got != want {
			t.Errorf("%s: %q, want %q", source, got, want)
		}
	}
}

func TestALaterModelThatCannotCallToolsIsSkipped(t *testing.T) {
	a := newFakeProvider(t, "A", "fake-a", withAnswer(failFirst(1, http.StatusServiceUnavailable)))
	b := newFakeProvider(t, "B", "fake-b", func(p *fakeProvider) { p.noTools = true })
	c := newFakeProvider(t, "C", "fake-c")
	app := failoverHost(t, a, []*fakeProvider{b, c}, listing(b, c))
	logs := logsink.CaptureForTest(t)

	failingTurn(t, app, "first question")
	operatorTurn(t, app, "second question")

	if !heldCheck(b) {
		t.Fatal("rig: the model that cannot call tools was never checked")
	}
	if n := len(b.turnBodies()); n != 0 {
		t.Fatalf("a model that cannot call tools was given %d turn(s)", n)
	}
	if c.turnSaying("second question") == "" {
		t.Fatal("the next choice did not answer the next turn")
	}
	if !logs.Contains(`llm.failover[0] (provider "B", model fake-b) skipped`) {
		t.Fatalf("the skip was not said in the log:\n%s", logs.String())
	}
	skipToldToBoth(t, app, c.turnSaying("second question"), `fake-b (provider entry "B")`, "B (fake-b)", skipNoTools)
}

func TestEachSkipReasonIsToldToBothReaders(t *testing.T) {
	for _, c := range []struct {
		name                   string
		setup                  func(*fakeProvider)
		listed                 bool
		toIdentity, toOperator string
		reason                 string
	}{
		{"not on the provider list", nil, false, `provider entry "X"`, "X", skipNotListed},
		{"no usable key or sign-in", func(p *fakeProvider) { p.keyless = true }, true, `fake-x (provider entry "X")`, "X (fake-x)", skipNoKey},
		{"the key refused", func(p *fakeProvider) { p.checkStatus = http.StatusUnauthorized }, true, `fake-x (provider entry "X")`, "X (fake-x)", skipRefused},
		{"the same as an earlier choice", nil, false, `provider entry "A"`, "A", skipSame},
		{"cannot be used for chat", func(p *fakeProvider) { p.broken = true }, true, `provider entry "X"`, "X", skipNotChat},
	} {
		t.Run(c.name, func(t *testing.T) {
			var setup []func(*fakeProvider)
			if c.setup != nil {
				setup = append(setup, c.setup)
			}
			a := newFakeProvider(t, "A", "fake-a", withAnswer(failFirst(1, http.StatusServiceUnavailable)))
			x := newFakeProvider(t, "X", "fake-x", setup...)
			next := newFakeProvider(t, "C", "fake-c")
			providers := []*fakeProvider{next}
			if c.listed {
				providers = append(providers, x)
			}
			skipped := FailoverChoice{Provider: "X"}
			if c.reason == skipSame {

				skipped = FailoverChoice{Provider: "A"}
			}
			app := failoverHost(t, a, providers, func(l *LLMConfig) {
				l.Failover = append(l.Failover, skipped)
				listing(next)(l)
			})
			failingTurn(t, app, "first question")
			operatorTurn(t, app, "second question")
			if len(x.turnBodies()) != 0 {
				t.Fatal("a skipped choice was given a turn")
			}
			skipToldToBoth(t, app, next.turnSaying("second question"), c.toIdentity, c.toOperator, c.reason)
		})
	}
}

func pendingProof(app *App) *failoverProbe {
	app.failover.mu.Lock()
	defer app.failover.mu.Unlock()
	return app.failover.next
}

func watchingFirstChoice(app *App) bool {
	app.failover.mu.Lock()
	defer app.failover.mu.Unlock()
	return app.failover.watching
}

func TestAnIncompleteCheckSaysNothingAndOnlyAWholeSweepSaysEveryProviderFailed(t *testing.T) {
	const exhausted = "Every provider on your operator's list failed"
	t.Run("the registry could not be read", func(t *testing.T) {
		a := newFakeProvider(t, "A", "fake-a", withAnswer(failFirst(1, http.StatusServiceUnavailable)))
		b := newFakeProvider(t, "B", "fake-b")
		app := failoverHost(t, a, []*fakeProvider{b}, listing(b))
		if err := os.WriteFile(filepath.Join(filepath.Dir(app.configSnapshot().SourcePath), "providers.json"), []byte("{ not json"), 0o600); err != nil {
			t.Fatal(err)
		}
		failingTurn(t, app, "first question")
		operatorTurn(t, app, "second question")
		if n := b.heard(); n != 0 {
			t.Fatalf("a check that could not read the registry contacted B %d time(s)", n)
		}
		second := a.turnSaying("second question")
		if second == "" {
			t.Fatal("the turn after an incomplete check did not stay on the first choice")
		}
		if strings.Contains(sentText(t, second), exhausted) {
			t.Fatal("the identity was told every provider failed after a check that probed none")
		}
		if notices := operatorNotices(t, app, "failover_"); len(notices) != 0 {
			t.Fatalf("the operator was told of a check that probed nothing: %q", notices)
		}
	})
	t.Run("every later choice was probed and failed", func(t *testing.T) {
		a := newFakeProvider(t, "A", "fake-a", withAnswer(failFirst(1, http.StatusServiceUnavailable)))
		b := newFakeProvider(t, "B", "fake-b", func(p *fakeProvider) { p.down = true })
		app := failoverHost(t, a, []*fakeProvider{b}, listing(b))
		failingTurn(t, app, "first question")
		operatorTurn(t, app, "second question")
		if !heldCheck(b) {
			t.Fatal("rig: the sweep did not probe B")
		}
		if second := a.turnSaying("second question"); second == "" || !strings.Contains(sentText(t, second), exhausted) {
			t.Fatal("a whole sweep that failed was not told to the identity")
		}
		if notices := operatorNotices(t, app, "failover_"); len(notices) != 1 || !strings.Contains(notices[0], "Every provider on your list failed;") {
			t.Fatalf("a whole sweep that failed was not told to the operator: %q", notices)
		}
	})
}

func TestNothingIsProbedForAConfigurationThatIsGone(t *testing.T) {
	t.Run("the list was removed while a later choice's probe was held", func(t *testing.T) {
		hold := make(chan struct{})
		a := newFakeProvider(t, "A", "fake-a", withAnswer(failFirst(1, http.StatusServiceUnavailable)))
		b := newFakeProvider(t, "B", "fake-b", func(p *fakeProvider) { p.hold, p.down = hold, true })
		c := newFakeProvider(t, "C", "fake-c")
		app := failoverHost(t, a, []*fakeProvider{b, c}, listing(b, c))
		failingTurn(t, app, "first question")
		waitFor(t, "B's check to be held", func() bool { return heldCheck(b) })
		proof := pendingProof(app)
		if proof == nil {
			t.Fatal("rig: no proof is pending")
		}
		if _, err := app.applyConfigChange(map[string]any{"llm.failover": nil}); err != nil {
			t.Fatal(err)
		}
		close(hold)
		select {
		case <-proof.done:
		case <-time.After(20 * time.Second):
			t.Fatal("the proof never ended")
		}
		if n := c.heard(); n != 0 {
			t.Fatalf("C, removed from the list, was contacted %d time(s) after the edit", n)
		}
		operatorTurn(t, app, "second question")
		if a.turnSaying("second question") == "" || b.turnSaying("second question") != "" || c.turnSaying("second question") != "" {
			t.Fatal("a proof made for the removed list was adopted")
		}
		if notices := operatorNotices(t, app, "failover_"); len(notices) != 0 {
			t.Fatalf("a proof made for the removed list was told: %q", notices)
		}
	})
	t.Run("the list was removed while the first choice's watch waited", func(t *testing.T) {
		a := newFakeProvider(t, "A", "fake-a", withAnswer(failFirst(1, http.StatusServiceUnavailable)))
		b := newFakeProvider(t, "B", "fake-b")
		app := failoverHost(t, a, []*fakeProvider{b}, listing(b))
		setBeat(app, 2*time.Second)
		failingTurn(t, app, "first question")
		operatorTurn(t, app, "second question")
		if b.turnSaying("second question") == "" || !watchingFirstChoice(app) {
			t.Fatal("rig: the turns did not move to B, or the first choice is not watched")
		}
		before := len(a.checkBodies())
		if _, err := app.applyConfigChange(map[string]any{"llm.failover": nil}); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "the watch to end", func() bool { return !watchingFirstChoice(app) })
		if n := len(a.checkBodies()) - before; n != 0 {
			t.Fatalf("the first choice was probed %d time(s) for a list that is gone", n)
		}
		if firstChoiceFound(app) {
			t.Fatal("a probe for a list that is gone was kept to adopt")
		}
		operatorTurn(t, app, "third question")
		if third := a.turnSaying("third question"); third == "" || strings.Contains(sentText(t, third), "answers again. From this turn") {
			t.Fatal("the turn after the edit was not on the first choice, unsaid as a return")
		}
	})
}

func TestAChoiceIsNamedTwiceByWhatItResolvesTo(t *testing.T) {
	dir := t.TempDir()
	writeTestProviders(t, dir, harnessEntry,
		providerEntry{Name: "Good", APIType: "openai", URL: "https://good.invalid/v1", APIKey: "sk-good", DefaultModel: "g", Models: []string{"g", "h"}})
	choice := func(provider, model string) map[string]any {
		return map[string]any{"provider": provider, "model": model}
	}
	for _, c := range []struct {
		name  string
		first string
		list  []any
		ok    bool
	}{
		{"an omitted model and its default", "", []any{choice("Good", ""), choice("Good", "g")}, false},
		{"the first choice again, spelled with its default", "g", []any{choice("Good", "")}, false},
		{"the first choice again, spelled without its default", "-", []any{choice("Good", "g")}, false},
		{"two models of one entry", "", []any{choice("Good", "g"), choice("Good", "h")}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			first := LLMConfig{Provider: "test", Model: "m"}
			switch c.first {
			case "g":
				first = LLMConfig{Provider: "Good", Model: "g"}
			case "-":
				first = LLMConfig{Provider: "Good"}
			}
			door := New(&Config{LLM: first, SourcePath: filepath.Join(dir, "config.json")})
			t.Cleanup(func() { stopAppBackground(t, door) })
			_, err := door.applyConfigChange(map[string]any{"llm.failover": c.list})
			if c.ok && err != nil {
				t.Fatalf("two different choices were refused: %v", err)
			}
			if !c.ok && err == nil {
				t.Fatal("a choice named twice by what it resolves to was taken")
			}
		})
	}
}

type pausingTransport struct {
	next       http.RoundTripper
	host       atomic.Value
	held       chan struct{}
	heldOne    sync.Once
	release    chan struct{}
	releaseOne sync.Once
}

func (p *pausingTransport) Release() { p.releaseOne.Do(func() { close(p.release) }) }

func (p *pausingTransport) waitHeld(t *testing.T) {
	t.Helper()
	select {
	case <-p.held:
	case <-time.After(20 * time.Second):
		t.Fatal("no request reached the held host within 20s")
	}
}

func (p *pausingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if host, _ := p.host.Load().(string); host != "" && r.URL.Host == host {
		p.heldOne.Do(func() { close(p.held) })
		<-p.release
	}
	return p.next.RoundTrip(r)
}

func pauseDispatch(t *testing.T) *pausingTransport {
	t.Helper()
	p := &pausingTransport{next: http.DefaultTransport, held: make(chan struct{}), release: make(chan struct{})}
	p.host.Store("")
	http.DefaultTransport = p
	t.Cleanup(func() { p.Release(); http.DefaultTransport = p.next })
	return p
}

func hostOf(t *testing.T, p *fakeProvider) string {
	t.Helper()
	u, err := url.Parse(p.srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return u.Host
}

func TestAProbeHeldAtDispatchAcrossAnEditIsNeverSent(t *testing.T) {
	t.Run("the list was removed while a later choice's probe was held", func(t *testing.T) {
		pause := pauseDispatch(t)
		a := newFakeProvider(t, "A", "fake-a", withAnswer(failFirst(1, http.StatusServiceUnavailable)))
		b := newFakeProvider(t, "B", "fake-b")
		app := failoverHost(t, a, []*fakeProvider{b}, listing(b))
		defer pause.Release()
		pause.host.Store(hostOf(t, b))
		failingTurn(t, app, "first question")
		pause.waitHeld(t)
		proof := pendingProof(app)
		if proof == nil {
			t.Fatal("rig: no proof is pending")
		}
		if _, err := app.applyConfigChange(map[string]any{"llm.failover": nil}); err != nil {
			t.Fatal(err)
		}
		pause.Release()
		select {
		case <-proof.done:
		case <-time.After(20 * time.Second):
			t.Fatal("the proof never ended")
		}
		time.Sleep(200 * time.Millisecond)
		if n := b.heard(); n != 0 {
			t.Fatalf("B, removed from the list, received %d request(s) dispatched after the edit", n)
		}
		operatorTurn(t, app, "second question")
		if a.turnSaying("second question") == "" || b.turnSaying("second question") != "" {
			t.Fatal("a proof made for the removed list was adopted")
		}
		if notices := operatorNotices(t, app, "failover_"); len(notices) != 0 {
			t.Fatalf("a proof made for the removed list was told: %q", notices)
		}
	})
	t.Run("the first choice was edited while its return probe was held", func(t *testing.T) {
		pause := pauseDispatch(t)
		a := newFakeProvider(t, "A", "fake-a", withAnswer(failFirst(1, http.StatusServiceUnavailable)))
		b := newFakeProvider(t, "B", "fake-b")
		moved := newFakeProvider(t, "A2", "fake-a2")
		app := failoverHost(t, a, []*fakeProvider{b, moved}, listing(b))
		defer pause.Release()
		setBeat(app, 20*time.Millisecond)
		failingTurn(t, app, "first question")
		pause.host.Store(hostOf(t, a))
		operatorTurn(t, app, "second question")
		if b.turnSaying("second question") == "" {
			t.Fatal("rig: the turns did not move to B")
		}
		pause.waitHeld(t)
		before := len(a.checkBodies())

		if _, err := app.applyConfigChange(map[string]any{"llm.provider": "A2", "llm.model": "fake-a2"}); err != nil {
			t.Fatal(err)
		}
		pause.Release()
		waitFor(t, "the watch to end", func() bool { return !watchingFirstChoice(app) })
		time.Sleep(200 * time.Millisecond)
		if n := len(a.checkBodies()) - before; n != 0 {
			t.Fatalf("the old first choice received %d probe(s) dispatched after the edit", n)
		}
		if firstChoiceFound(app) {
			t.Fatal("a probe of the old first choice was kept to adopt")
		}
		operatorTurn(t, app, "third question")
		third := moved.turnSaying("third question")
		if third == "" {
			t.Fatal("the turn after the edit did not reach the first choice where it is now")
		}
		if strings.Contains(sentText(t, third), "answers again. From this turn") {
			t.Fatal("the identity was told the first choice answers again")
		}
		for _, n := range operatorNotices(t, app, "failover_") {
			if strings.Contains(n, "is back on it") {
				t.Fatalf("the operator was told the first choice answers again: %q", n)
			}
		}
	})
}
