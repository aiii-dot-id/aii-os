package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/conversation"
	"github.com/aiii-dot-id/aii-os/internal/genesis"
	"github.com/aiii-dot-id/aii-os/internal/genesis/genesistest"
	"github.com/aiii-dot-id/aii-os/internal/limits"
	"github.com/aiii-dot-id/aii-os/internal/llm"
)

func liveFloorApp(t *testing.T, disabled []string, edit ...func(*Config)) (*App, string) {
	t.Helper()
	dir := t.TempDir()
	result := genesistest.NewRoot(t).Birth(t, genesis.BirthConfig{
		Name:       "SeamTest",
		KeyPath:    filepath.Join(dir, "identity.sec"),
		LedgerPath: filepath.Join(dir, "ledger.jsonl"),
		DBPath:     filepath.Join(dir, "aii.db"),
	})
	result.Ledger.Close()
	cfg := defaultConfig()
	cfg.Identity = IdentityConfig{KeyPath: filepath.Join(dir, "identity.sec"),
		LedgerPath: filepath.Join(dir, "ledger.jsonl"), DBPath: filepath.Join(dir, "aii.db"),
	}
	cfg.LLM = withTestProvider(t, dir, "test", "https://x", "m", "sk-x")
	cfg.SourcePath = filepath.Join(dir, "config.json")
	cfg.Dashboard.Port = 0
	cfg.Tools.CWD = dir
	cfg.Tools.Disabled = disabled
	cfg.Machine.Dir = filepath.Join(t.TempDir(), "machine")
	for _, e := range edit {
		e(cfg)
	}
	if _, err := saveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(cfg.SourcePath); err != nil {
		t.Fatalf("the saved configuration does not load, so no reload could read it: %v", err)
	}
	a := New(cfg)
	if err := startLiveForTest(a); err != nil {
		t.Fatalf("startLive: %v", err)
	}
	t.Cleanup(func() { stopApp(t, a) })
	return a, dir
}

var liveFloorTurnSeq atomic.Int64

func nextLiveFloorWords() string {
	return fmt.Sprintf("LIVE_FLOOR turn %d the typed words", liveFloorTurnSeq.Add(1))
}

func operatorTurnIn(t *testing.T, a *App, ctx context.Context, reply func(n int, w http.ResponseWriter, obs *contScript)) ([]string, string) {
	t.Helper()

	var obs atomic.Pointer[contScript]
	obs.Store(fixtureModel(t, a, func(n int, w http.ResponseWriter) { reply(n, w, obs.Load()) }))
	if err := a.acquireTurn(ctx); err != nil {
		t.Fatal(err)
	}
	words := nextLiveFloorWords()
	if got, err := a.observeChat(ctx, words, func(kind, name, args string) {}); err != nil {
		t.Fatalf("operator turn = %q, %v", got, err)
	}
	waitUntil(t, func() bool { return !a.TurnActive() }, "the turn to end")
	return obs.Load().snapshot(), words
}

func wallNoted(_ int, w http.ResponseWriter, _ *contScript) {
	_, _ = w.Write([]byte(textReply("noted")))
}

func operatorRequestIn(t *testing.T, a *App, ctx context.Context) (string, string) {
	t.Helper()
	reqs, words := operatorTurnIn(t, a, ctx, wallNoted)
	if len(reqs) != 1 {
		t.Fatalf("the turn sent %d requests, want 1", len(reqs))
	}
	return reqs[0], words
}

func operatorRequest(t *testing.T, a *App) (string, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	return operatorRequestIn(t, a, ctx)
}

func requestTools(t *testing.T, body string) []string {
	t.Helper()
	var req struct {
		Tools []struct {
			Name     string `json:"name"`
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		} `json:"tools"`
	}
	if err := json.Unmarshal([]byte(body), &req); err != nil {
		t.Fatalf("request body: %v", err)
	}
	var names []string
	for _, tl := range req.Tools {
		if tl.Function.Name != "" {
			names = append(names, tl.Function.Name)
		} else {
			names = append(names, tl.Name)
		}
	}
	return names
}

func requestCallable(t *testing.T, body string) []string {
	t.Helper()
	var req struct {
		ToolChoice any `json:"tool_choice"`
	}
	if err := json.Unmarshal([]byte(body), &req); err != nil {
		t.Fatalf("request body: %v", err)
	}
	if req.ToolChoice == "none" {
		return nil
	}
	return requestTools(t, body)
}

func wallFacts(t *testing.T) (withShell, nativeOnly string) {
	t.Helper()
	ref, _ := newSwitchApp(t)
	withShell = ref.toolReg.ShellWallTurnFact(true)
	if withShell == "" {
		t.Fatal("no wall fact for a request that offers the shell, with the sandbox on")
	}
	return withShell, ref.toolReg.ShellWallTurnFact(false)
}

func splitTurnBlock(step, content string) (inside, outside string, hasBlock bool, errs []string) {
	opens := strings.Count(content, conversation.TurnOpen)
	closes := strings.Count(content, conversation.TurnClose)
	if opens == 0 && closes == 0 {
		return "", content, false, nil
	}
	if opens != 1 || closes != 1 {
		return "", content, true, []string{fmt.Sprintf("%s: malformed turn block delimiters (open=%d, close=%d)", step, opens, closes)}
	}
	oi := strings.Index(content, conversation.TurnOpen)
	ci := strings.Index(content, conversation.TurnClose)
	if oi >= ci {
		return "", content, true, []string{fmt.Sprintf("%s: malformed turn block delimiter order (open=%d, close=%d)", step, oi, ci)}
	}
	return content[oi+len(conversation.TurnOpen) : ci], content[:oi] + "\n" + content[ci+len(conversation.TurnClose):], true, nil
}

func wallAgreementViolations(t *testing.T, step, body, operatorWords, withShell, nativeOnly string, wantShell bool) []string {
	t.Helper()
	msgs := wireMessages(t, body)
	type parsedUser struct {
		idx      int
		content  string
		in, out  string
		hasBlock bool
		perrs    []string
	}
	var system strings.Builder
	var users []parsedUser
	var matches []int
	for i, m := range msgs {
		switch m.Role {
		case "system":
			system.WriteString(m.Content + "\n")
		case "user":
			in, out, has, perrs := splitTurnBlock(step, m.Content)
			u := parsedUser{idx: i, content: m.Content, in: in, out: out, hasBlock: has, perrs: perrs}
			users = append(users, u)
			if operatorWords != "" && strings.HasPrefix(out, operatorWords) {
				matches = append(matches, len(users)-1)
			}
		}
	}
	var block, outsideBlock string
	var otherUsers, errs []string
	currentUser := -1
	if len(matches) == 1 {
		currentUser = matches[0]
	} else {
		errs = append(errs, fmt.Sprintf("%s: %d user messages match operator text %q outside delimiters, want 1", step, len(matches), operatorWords))
	}
	for ui, u := range users {
		if ui == currentUser {
			errs = append(errs, u.perrs...)
			block, outsideBlock = u.in, u.out
			continue
		}
		if u.hasBlock {
			errs = append(errs, fmt.Sprintf("%s: non-current user message %d carries a turn block marker", step, u.idx))
		}
		otherUsers = append(otherUsers, u.content)
	}
	for _, fact := range []string{withShell, nativeOnly} {
		for _, line := range strings.Split(fact, "\n") {
			if line == "" {
				continue
			}
			if strings.Contains(system.String(), line) {
				errs = append(errs, fmt.Sprintf("%s: a system message carries the wall fact's line %q", step, line))
			}
			for _, u := range otherUsers {
				if strings.Contains(u, line) {
					errs = append(errs, fmt.Sprintf("%s: a non-block user message carries the wall fact's line %q", step, line))
				}
			}
			if strings.Contains(outsideBlock, line) {
				errs = append(errs, fmt.Sprintf("%s: text outside the turn block delimiters carries the wall fact's line %q", step, line))
			}
		}
	}
	offered := slices.Contains(requestCallable(t, body), "shell")
	if offered != wantShell {
		errs = append(errs, fmt.Sprintf("%s: a call may name the shell=%v, want %v", step, offered, wantShell))
	}
	want, other := nativeOnly, withShell
	if offered {
		want, other = withShell, nativeOnly
	}
	if want != "" {
		if n := strings.Count(block, want); n != 1 {
			errs = append(errs, fmt.Sprintf("%s: the turn's block holds the fact for this offer %d times, want once (%q)", step, n, want))
		}
	}
	if other != "" {
		for _, line := range strings.Split(other, "\n") {
			if line != "" && !strings.Contains(want, line) && strings.Contains(block, line) {
				errs = append(errs, fmt.Sprintf("%s: the turn's block holds %q, a line of the fact for the other offer", step, line))
			}
		}
	}
	return errs
}

func agrees(t *testing.T, step, body, operatorWords, withShell, nativeOnly string, wantShell bool) {
	t.Helper()
	for _, msg := range wallAgreementViolations(t, step, body, operatorWords, withShell, nativeOnly, wantShell) {
		t.Error(msg)
	}
}

func TestTheWallSentenceAgreesWithTheToolsInTheSameRequest(t *testing.T) {
	withShell, nativeOnly := wallFacts(t)
	t.Run("the dashboard turns the shell off and on", func(t *testing.T) {
		a, _ := liveFloorApp(t, nil)
		body, words := operatorRequest(t, a)
		agrees(t, "at boot", body, words, withShell, nativeOnly, true)
		if err := a.setToolEnabled("shell", false); err != nil {
			t.Fatal(err)
		}
		body, words = operatorRequest(t, a)
		agrees(t, "after the dashboard turned the shell off", body, words, withShell, nativeOnly, false)
		if err := a.setToolEnabled("shell", true); err != nil {
			t.Fatal(err)
		}
		body, words = operatorRequest(t, a)
		agrees(t, "after the dashboard turned the shell on", body, words, withShell, nativeOnly, true)
	})
	t.Run("the dashboard turns on a shell that was off at boot", func(t *testing.T) {
		a, _ := liveFloorApp(t, []string{"shell"})
		body, words := operatorRequest(t, a)
		agrees(t, "at boot", body, words, withShell, nativeOnly, false)
		if err := a.setToolEnabled("shell", true); err != nil {
			t.Fatal(err)
		}
		body, words = operatorRequest(t, a)
		agrees(t, "after the dashboard turned the shell on", body, words, withShell, nativeOnly, true)
	})

	reload := func(t *testing.T, a *App, disabled, grantRoots, wantRoots []string) {
		t.Helper()
		candidate := a.configSnapshot()
		candidate.Tools.Disabled = disabled
		candidate.Tools.ExtraRoots = grantRoots
		if _, err := saveConfig(&candidate); err != nil {
			t.Fatal(err)
		}
		a.reloadConfig()
		now := a.configSnapshot()
		if !slices.Equal(now.Tools.Disabled, disabled) || !slices.Equal(now.Tools.ExtraRoots, wantRoots) {
			t.Fatalf("the reload did not take the change: disabled=%v roots=%v, want %v %v", now.Tools.Disabled, now.Tools.ExtraRoots, disabled, wantRoots)
		}
	}
	t.Run("a file reload turns the shell off and on", func(t *testing.T) {
		a, _ := liveFloorApp(t, nil)
		reload(t, a, []string{"shell"}, nil, nil)
		body, words := operatorRequest(t, a)
		agrees(t, "after a reload turned the shell off", body, words, withShell, nativeOnly, false)
		reload(t, a, nil, nil, nil)
		body, words = operatorRequest(t, a)
		agrees(t, "after a reload turned the shell on", body, words, withShell, nativeOnly, true)
	})
	t.Run("a file reload turns the shell off and grants a root", func(t *testing.T) {
		a, _ := liveFloorApp(t, nil)
		rawRoot := t.TempDir()
		wantRoot, err := filepath.EvalSymlinks(rawRoot)
		if err != nil {
			t.Fatal(err)
		}
		reload(t, a, []string{"shell"}, []string{rawRoot}, []string{wantRoot})
		body, words := operatorRequest(t, a)
		agrees(t, "after a reload turned the shell off and granted a root", body, words, withShell, nativeOnly, false)
		var system strings.Builder
		for _, m := range wireMessages(t, body) {
			if m.Role == "system" {
				system.WriteString(m.Content)
			}
		}
		if !strings.Contains(system.String(), wantRoot) {
			t.Errorf("the system messages after the reload do not name the granted root %s", wantRoot)
		}
	})
	t.Run("SAFE", func(t *testing.T) {
		a, _ := liveFloorApp(t, nil)
		a.enterSafe("the wall sentence's control")
		if _, safe := a.SafeMode(); !safe {
			t.Fatal("SAFE was not entered")
		}
		body, words := operatorRequest(t, a)
		agrees(t, "in SAFE", body, words, withShell, nativeOnly, false)
	})
	t.Run("a request that narrows its tools", func(t *testing.T) {
		a, _ := liveFloorApp(t, nil)
		none := []string{}
		ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
		defer cancel()
		narrowed, err := conversation.WithRequestOptions(ctx, conversation.RequestOptions{AllowedTools: &none})
		if err != nil {
			t.Fatal(err)
		}
		body, words := operatorRequestIn(t, a, narrowed)
		if tools := requestTools(t, body); len(tools) != 0 {
			t.Errorf("a request that allows no tools offers %v", tools)
		}
		agrees(t, "a request that offers no tools", body, words, withShell, nativeOnly, false)
	})

	t.Run("a provider refuses the shell's definition", func(t *testing.T) {
		a, _ := liveFloorApp(t, nil)
		ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
		defer cancel()
		reqs, words := operatorTurnIn(t, a, ctx, func(n int, w http.ResponseWriter, obs *contScript) {
			if n > 1 {
				wallNoted(n, w, obs)
				return
			}
			i := slices.Index(requestTools(t, obs.snapshot()[0]), "shell")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprintf(w, `{"error":{"message":"Invalid schema for function: not a 'regex'.","type":"invalid_request_error","param":"tools[%d].parameters","code":"invalid_function_parameters"}}`, i)
		})
		if len(reqs) != 2 {
			t.Fatalf("the turn sent %d requests, want the refused one and one more", len(reqs))
		}
		agrees(t, "the request the provider refused", reqs[0], words, withShell, nativeOnly, true)
		agrees(t, "the request sent again without the shell", reqs[1], words, withShell, nativeOnly, false)
	})

	t.Run("an ordinary request and its closing request", func(t *testing.T) {
		a, _ := liveFloorApp(t, nil, func(cfg *Config) { cfg.Agency.MaxToolRounds = limits.Of(1) })
		ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
		defer cancel()
		reqs, words := operatorTurnIn(t, a, ctx, func(n int, w http.ResponseWriter, obs *contScript) {
			if n == 1 {
				_, _ = w.Write([]byte(callReply("", toolCall("c1", "ls", `{"path":"."}`))))
				return
			}
			wallNoted(n, w, obs)
		})
		if len(reqs) != 2 {
			t.Fatalf("the turn sent %d requests, want the round's and its closing one", len(reqs))
		}
		if callable := requestCallable(t, reqs[1]); len(callable) != 0 || len(requestTools(t, reqs[1])) == 0 {
			t.Fatalf("the second request is not a closing call that carries definitions and forbids calls: callable %v", callable)
		}
		agrees(t, "the round's request", reqs[0], words, withShell, nativeOnly, true)
		agrees(t, "the closing request", reqs[1], words, withShell, nativeOnly, false)
	})

	t.Run("a closing request after a round whose reasoning was kept", func(t *testing.T) {
		a, _ := liveFloorApp(t, nil, func(cfg *Config) { cfg.Agency.MaxToolRounds = limits.Of(1) })
		obs := &contScript{}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			n := obs.add(string(body))
			w.Header().Set("Content-Type", "application/json")
			if n == 1 {
				_, _ = io.WriteString(w, `{"id":"r","model":"fake","choices":[{"index":0,"message":{"role":"assistant","content":"","reasoning_content":"WALL_ROUND_REASONING","tool_calls":[`+toolCall("c1", "ls", `{"path":"."}`)+`]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`)
				return
			}
			_, _ = io.WriteString(w, textReply("noted"))
		}))
		t.Cleanup(srv.Close)
		a.llmSwap.Swap(llm.New(&llm.ClientConfig{Endpoint: srv.URL, Model: "fake", MaxOutputTokens: 4096, Retries: -1, NoStream: true, ReplayReasoning: true}))
		ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
		defer cancel()
		if err := a.acquireTurn(ctx); err != nil {
			t.Fatal(err)
		}
		words := nextLiveFloorWords()
		if _, err := a.observeChat(ctx, words, func(kind, name, args string) {}); err != nil {
			t.Fatal(err)
		}
		waitUntil(t, func() bool { return !a.TurnActive() }, "the turn to end")
		reqs := obs.snapshot()
		if len(reqs) != 2 {
			t.Fatalf("the turn sent %d requests, want the round's and its closing one", len(reqs))
		}
		agrees(t, "the round's request", reqs[0], words, withShell, nativeOnly, true)
		agrees(t, "the closing request", reqs[1], words, withShell, nativeOnly, false)
		if strings.Contains(reqs[1], "WALL_ROUND_REASONING") {
			t.Errorf("the closing request still replays the round's reasoning after its block changed")
		}
		if !strings.Contains(requestText(t, reqs[1]), "[Earlier provider reasoning was reset because its context changed.") {
			t.Errorf("the closing request does not say the round's reasoning was reset")
		}
	})

	t.Run("a refused definition resent after the sandbox came back on", func(t *testing.T) {
		a, _ := liveFloorApp(t, nil, tokenRequired, func(cfg *Config) { cfg.Tools.SandboxOff = true })
		if !a.toolReg.SandboxOff() {
			t.Fatal("the app did not boot with the sandbox off")
		}
		switched := make(chan error, 1)
		obs := &contScript{}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			n := obs.add(string(body))
			w.Header().Set("Content-Type", "application/json")
			switch n {
			case 1:
				_, _ = io.WriteString(w, `{"id":"r","model":"fake","choices":[{"index":0,"message":{"role":"assistant","content":"","reasoning_content":"WALL_ROUND_REASONING","tool_calls":[`+toolCall("c1", "ls", `{"path":"."}`)+`]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`)
			case 2:
				switched <- a.setSandboxOff(false, true)
				i := slices.Index(requestTools(t, string(body)), "ls")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = fmt.Fprintf(w, `{"error":{"message":"Invalid schema for function: not a 'regex'.","type":"invalid_request_error","param":"tools[%d].parameters","code":"invalid_function_parameters"}}`, i)
			default:
				_, _ = io.WriteString(w, textReply("noted"))
			}
		}))
		t.Cleanup(srv.Close)
		a.llmSwap.Swap(llm.New(&llm.ClientConfig{Endpoint: srv.URL, Model: "fake", MaxOutputTokens: 4096, Retries: -1, NoStream: true, ReplayReasoning: true}))
		ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
		defer cancel()
		if err := a.acquireTurn(ctx); err != nil {
			t.Fatal(err)
		}
		words := nextLiveFloorWords()
		if _, err := a.observeChat(ctx, words, func(kind, name, args string) {}); err != nil {
			t.Fatal(err)
		}
		waitUntil(t, func() bool { return !a.TurnActive() }, "the turn to end")
		if err := sandboxSwitched(switched); err != nil {
			t.Fatalf("the sandbox was not turned on while the second round's request was out: %v", err)
		}
		if a.toolReg.SandboxOff() {
			t.Fatal("the sandbox is not on again")
		}
		reqs := obs.snapshot()
		if len(reqs) != 3 {
			t.Fatalf("the turn sent %d requests, want the first round's, the refused one and the one sent again", len(reqs))
		}
		noWallFact(t, "the first round's request, with the sandbox off", reqs[0], withShell, nativeOnly)
		noWallFact(t, "the refused request, with the sandbox off", reqs[1], withShell, nativeOnly)
		if !strings.Contains(reqs[1], "WALL_ROUND_REASONING") {
			t.Fatalf("the refused request does not replay the first round's reasoning, so no reset could be seen")
		}
		agrees(t, "the request sent again, with the sandbox on", reqs[2], words, withShell, nativeOnly, true)
		if strings.Contains(reqs[2], "WALL_ROUND_REASONING") {
			t.Errorf("the request sent again still replays the first round's reasoning after its block changed")
		}
		if !strings.Contains(requestText(t, reqs[2]), "[Earlier provider reasoning was reset because its context changed.") {
			t.Errorf("the request sent again does not say the first round's reasoning was reset")
		}
	})

	t.Run("a closing request sent again after another tool is refused", func(t *testing.T) {
		a, _ := liveFloorApp(t, nil, func(cfg *Config) { cfg.Agency.MaxToolRounds = limits.Of(1) })
		ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
		defer cancel()
		reqs, words := operatorTurnIn(t, a, ctx, func(n int, w http.ResponseWriter, obs *contScript) {
			switch n {
			case 1:
				_, _ = w.Write([]byte(callReply("", toolCall("c1", "ls", `{"path":"."}`))))
			case 2:
				i := slices.Index(requestTools(t, obs.snapshot()[1]), "ls")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = fmt.Fprintf(w, `{"error":{"message":"Invalid schema for function: not a 'regex'.","type":"invalid_request_error","param":"tools[%d].parameters","code":"invalid_function_parameters"}}`, i)
			default:
				wallNoted(n, w, obs)
			}
		})
		if len(reqs) != 3 {
			t.Fatalf("the turn sent %d requests, want the round's, its closing one and that one sent again", len(reqs))
		}
		for i, step := range []string{"the closing request", "the closing request sent again"} {
			body := reqs[i+1]
			if callable := requestCallable(t, body); len(callable) != 0 || !slices.Contains(requestTools(t, body), "shell") {
				t.Fatalf("%s is not a closing call that still carries the shell's definition and forbids calls: callable %v", step, callable)
			}
			agrees(t, step, body, words, withShell, nativeOnly, false)
		}
		if slices.Contains(requestTools(t, reqs[2]), "ls") {
			t.Errorf("the refused definition was sent again")
		}
	})

	t.Run("a sandbox switch between two requests that offer the same tools", func(t *testing.T) {
		a, _ := liveFloorApp(t, nil, tokenRequired)
		ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
		defer cancel()
		switched := make(chan error, 1)
		reqs, words := operatorTurnIn(t, a, ctx, func(n int, w http.ResponseWriter, obs *contScript) {
			if n == 1 {
				switched <- a.setSandboxOff(true, true)
				_, _ = w.Write([]byte(callReply("", toolCall("c1", "ls", `{"path":"."}`))))
				return
			}
			wallNoted(n, w, obs)
		})
		if err := sandboxSwitched(switched); err != nil || !a.toolReg.SandboxOff() {
			t.Fatalf("the sandbox was not turned off between the two requests: %v", err)
		}
		if len(reqs) != 2 {
			t.Fatalf("the turn sent %d requests, want two rounds'", len(reqs))
		}
		if !slices.Equal(requestTools(t, reqs[0]), requestTools(t, reqs[1])) {
			t.Fatalf("the two requests do not offer the same tools: %v and %v", requestTools(t, reqs[0]), requestTools(t, reqs[1]))
		}
		agrees(t, "the request before the switch", reqs[0], words, withShell, nativeOnly, true)
		noWallFact(t, "the request after the switch", reqs[1], withShell, nativeOnly)
	})

	t.Run("a picture refused while the sandbox is switched", func(t *testing.T) {
		a, dir := liveFloorApp(t, nil, tokenRequired)
		switched := make(chan error, 1)
		obs := &contScript{}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			n := obs.add(string(body))
			if strings.Contains(string(body), "image_url") {
				if n == 1 {
					switched <- a.setSandboxOff(true, true)
				}
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":{"message":"the request's message ordering is invalid"}}`)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, textReply("noted"))
		}))
		t.Cleanup(srv.Close)
		a.llmSwap.Swap(llm.New(&llm.ClientConfig{Endpoint: srv.URL, Model: "fake", MaxOutputTokens: 4096, Retries: -1, NoStream: true}))
		a.adoptRuntime(a.currentProvider(), a.llmSwap.Current())
		if err := os.MkdirAll(filepath.Join(dir, "uploads"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "uploads", "proof.png"), shownPNG, 0o600); err != nil {
			t.Fatal(err)
		}
		setModelRow(t, a, "fake", modelCapability{Effort: []string{}, Images: boolp(true)})
		attachedTurn(t, a, "what is this?", []string{"uploads/proof.png"})
		waitUntil(t, func() bool { return !a.TurnActive() }, "the turn to end")
		if err := sandboxSwitched(switched); err != nil || !a.toolReg.SandboxOff() {
			t.Fatalf("the sandbox was not turned off while the refused request was out: %v", err)
		}
		reqs := obs.snapshot()
		if len(reqs) != 2 || !strings.Contains(reqs[0], "image_url") || strings.Contains(reqs[1], "image_url") {
			t.Fatalf("%d requests; want the picture sent once and the turn asked again without it", len(reqs))
		}
		agrees(t, "the request that carried the picture", reqs[0], "what is this?", withShell, nativeOnly, true)
		noWallFact(t, "the request sent again without the picture", reqs[1], withShell, nativeOnly)
	})
}

func sandboxSwitched(c chan error) error {
	select {
	case err := <-c:
		return err
	default:
		return errors.New("the fixture model never turned the sandbox off")
	}
}

func tokenRequired(cfg *Config) { cfg.Dashboard.RequireToken = true }

func noWallFact(t *testing.T, step, body, withShell, nativeOnly string) {
	t.Helper()
	for _, m := range wireMessages(t, body) {
		if m.Role != "user" && m.Role != "system" {
			continue
		}
		for _, fact := range []string{withShell, nativeOnly} {
			for _, line := range strings.Split(fact, "\n") {
				if line != "" && strings.Contains(m.Content, line) {
					t.Errorf("%s: with the sandbox off a %s message still says %q", step, m.Role, line)
				}
			}
		}
	}
}

func TestWallAgreesChecksStrictTurnBlockDelimiters(t *testing.T) {
	const (
		withShell   = "### Your shell and native plugins (this request)\nShell wall fact."
		nativeOnly  = "### Your native plugins (this request)\nNative plugins reach the network only through the host's broker under a grant."
		otherFact   = "### Right now\nAnother substrate fact."
		earlierTurn = "LIVE_FLOOR earlier turn"
		currentTurn = "LIVE_FLOOR current turn"
		closingAsk  = "The tool rounds for this turn are used up. Answer now with what you have."
	)
	makeClosing := func(earlierUser, currentUser, boundaryUser string) string {
		raw, err := json.Marshal(map[string]any{
			"tool_choice": "none",
			"tools":       []map[string]any{{"function": map[string]any{"name": "shell"}}},
			"messages": []map[string]any{
				{"role": "system", "content": "System prompt without wall lines."},
				{"role": "user", "content": earlierUser},
				{"role": "assistant", "content": ""},
				{"role": "tool", "content": "earlier tool result"},
				{"role": "assistant", "content": "earlier reply"},
				{"role": "user", "content": currentUser},
				{"role": "assistant", "content": ""},
				{"role": "tool", "content": "current tool result"},
				{"role": "user", "content": boundaryUser},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	block := func(inner string) string {
		return "\n\n" + conversation.TurnOpen + "\n" + inner + "\n" + conversation.TurnClose
	}
	valid := makeClosing(earlierTurn, currentTurn+block(nativeOnly+"\n\n"+otherFact), closingAsk)
	if errs := wallAgreementViolations(t, "valid closing request with prior tool history", valid, currentTurn, withShell, nativeOnly, false); len(errs) != 0 {
		t.Fatalf("valid closing request reported unexpected violations: %v", errs)
	}
	cases := []struct {
		name string
		body string
		want []string
	}{
		{
			name: "moved before TurnOpen",
			body: makeClosing(earlierTurn, currentTurn+"\n"+nativeOnly+block(otherFact), closingAsk),
			want: []string{"text outside the turn block delimiters carries", "0 times, want once"},
		},
		{
			name: "moved after TurnClose",
			body: makeClosing(earlierTurn, currentTurn+block(otherFact)+"\n"+nativeOnly, closingAsk),
			want: []string{"text outside the turn block delimiters carries", "0 times, want once"},
		},
		{
			name: "duplicated before TurnOpen",
			body: makeClosing(earlierTurn, currentTurn+"\n"+nativeOnly+block(nativeOnly+"\n\n"+otherFact), closingAsk),
			want: []string{"text outside the turn block delimiters carries"},
		},
		{
			name: "duplicated after TurnClose",
			body: makeClosing(earlierTurn, currentTurn+block(nativeOnly+"\n\n"+otherFact)+"\n"+nativeOnly, closingAsk),
			want: []string{"text outside the turn block delimiters carries"},
		},
		{
			name: "stale shell fact on closing boundary user message",
			body: makeClosing(earlierTurn, currentTurn+block(nativeOnly+"\n\n"+otherFact), closingAsk+"\n"+withShell),
			want: []string{"a non-block user message carries"},
		},
		{
			name: "missing fact inside block",
			body: makeClosing(earlierTurn, currentTurn+block(otherFact), closingAsk),
			want: []string{"0 times, want once"},
		},
		{
			name: "intact block moved onto closing boundary user message",
			body: makeClosing(earlierTurn, currentTurn, closingAsk+block(nativeOnly+"\n\n"+otherFact)),
			want: []string{
				"non-current user message 8 carries a turn block marker",
				"a non-block user message carries",
				"0 times, want once",
			},
		},
		{
			name: "intact block moved onto earlier history user message before prior tool result",
			body: makeClosing(earlierTurn+block(nativeOnly+"\n\n"+otherFact), currentTurn, closingAsk),
			want: []string{
				"non-current user message 1 carries a turn block marker",
				"a non-block user message carries",
				"0 times, want once",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			errs := wallAgreementViolations(t, tc.name, tc.body, currentTurn, withShell, nativeOnly, false)
			if len(errs) == 0 {
				t.Fatalf("expected violation for %s, got none", tc.name)
			}
			joined := strings.Join(errs, "\n")
			for _, w := range tc.want {
				if !strings.Contains(joined, w) {
					t.Fatalf("violations %v do not mention %q", errs, w)
				}
			}
		})
	}
}
