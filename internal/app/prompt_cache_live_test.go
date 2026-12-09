//go:build live

package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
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

func TestALiveSessionKeepsEachVendorsCacheAndReasoning(t *testing.T) {
	for _, d := range m3Dialects() {
		t.Run(d.name, func(t *testing.T) {
			s, usage := m3RunLive(t, d)
			m3HoldPrefix(t, d, s)
			d.marks(t, d, s)
			m3LiveReasoning(t, d, s, usage)
			m3LiveShare(t, d, s, usage)
		})
	}
}

var m3LiveWords = []string{
	"M3 live turn 01: Good morning. In one sentence, what can you help me with today?",
	"M3 live turn 02: Read the file plan.md in your working folder and tell me its first step.",
	"M3 live turn 03: Please note in your record that the lighthouse inspection is due on Friday.",
	"M3 live turn 04: Compare plan.md with what is in your working folder: list the folder, and search it for the word lantern.",
	"M3 live turn 05: Thank you, that is clear.",
	"M3 live turn 06: Start a work session for the lighthouse inspection, and record in it that the lantern is checked and the gallery is next.",
	"M3 live turn 07: What do you remember about the lighthouse? Look it up with recall.",
	"M3 live turn 08: Write a short inspection note to draft.md in your working folder saying the lantern is sound, then read it back to me.",
	"M3 live turn 09: Good. Keep your answers short from now on.",
	"M3 live turn 10: How does the inspection work stand? Check your work status.",
	"M3 live turn 11: Read plan.md once more and tell me its last step.",
	"M3 live turn 12: That is all for today.",
}

type m3LiveUsage struct {
	input, cached, written int
	diagnosis              string
	reasoned               bool

	completed bool
}

func m3RunLive(t *testing.T, d m3Dialect) (*m3Session, []m3LiveUsage) {
	t.Helper()
	a, dir := dispatchApp(t)
	t.Cleanup(func() { stopApp(t, a) })
	if err := os.WriteFile(filepath.Join(dir, "plan.md"), []byte("M3 plan\n1. check the lantern\n2. check the gallery\n3. write the inspection note\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cc := m3LiveClient(t, d)
	upstream := strings.TrimSuffix(cc.Endpoint, "/")

	type exchange struct {
		n        int
		request  []byte
		response bytes.Buffer
		done     chan struct{}
	}
	var mu sync.Mutex
	var resident []*exchange
	var arrivals []m3Arrival
	others := 0
	relay := &http.Client{Timeout: 10 * time.Minute}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, _ := m3AttemptOf(r)
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		x := &exchange{n: n, request: body, done: make(chan struct{})}
		defer close(x.done)
		mu.Lock()
		arrivals = append(arrivals, m3Arrival{n: n, digest: sha256.Sum256(body)})
		if bytes.Contains(body, []byte(conversation.TurnOpen)) {
			resident = append(resident, x)
		} else {
			others++
		}
		mu.Unlock()
		out, err := http.NewRequestWithContext(r.Context(), r.Method, upstream+r.URL.RequestURI(), bytes.NewReader(body))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		for k, v := range r.Header {
			if !strings.EqualFold(k, "Accept-Encoding") && !strings.EqualFold(k, "Content-Length") {
				out.Header[k] = v
			}
		}
		resp, err := relay.Do(out)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		for k, v := range resp.Header {
			if !strings.EqualFold(k, "Content-Length") && !strings.EqualFold(k, "Content-Encoding") {
				w.Header()[k] = v
			}
		}
		w.WriteHeader(resp.StatusCode)

		flusher, _ := w.(http.Flusher)
		buf := make([]byte, 32<<10)
		for {
			n, rerr := resp.Body.Read(buf)
			if n > 0 {
				x.response.Write(buf[:n])
				_, _ = w.Write(buf[:n])
				if flusher != nil {
					flusher.Flush()
				}
			}
			if rerr != nil {
				break
			}
		}
	}))
	t.Cleanup(srv.Close)
	cc.Endpoint = srv.URL
	relayURL, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	attempts := newM3Attempts()
	cc.Transport = attempts.transport(relayURL)
	a.llmSwap.Swap(llm.New(&cc))

	s := &m3Session{app: a}
	var usage []m3LiveUsage
	for i, words := range m3LiveWords {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
		ctx = interaction.WithSaid(ctx, interaction.SaidTyped)
		if err := a.acquireTurn(ctx); err != nil {
			cancel()
			t.Fatalf("live %s: turn %d: %v", d.name, i+1, err)
		}
		reply, err := a.observeChat(ctx, words, func(kind, name, args string) {})
		cancel()
		if err != nil {
			t.Fatalf("live %s: operator turn %d failed: %v", d.name, i+1, err)
		}
		waitUntil(t, func() bool { return !a.TurnActive() }, "the turn to end")
		t.Logf("live %s operator turn %02d answered: %.200q", d.name, i+1, reply)
	}

	quiet, rest := time.Now(), time.Now()
	for last := -1; ; time.Sleep(time.Second) {
		mu.Lock()
		n := len(arrivals)
		mu.Unlock()
		if n != last || a.TurnActive() {
			last, quiet = n, time.Now()
		}
		if time.Since(quiet) >= 10*time.Second {
			break
		}
		if time.Since(rest) > 5*time.Minute {
			t.Fatalf("live %s: the session did not come to rest", d.name)
		}
	}
	mu.Lock()
	all := append([]*exchange(nil), resident...)
	got := append([]m3Arrival(nil), arrivals...)
	mu.Unlock()
	for _, x := range all {
		select {
		case <-x.done:
		case <-time.After(time.Minute):
			t.Fatalf("live %s: a request's response was not passed on whole", d.name)
		}
	}

	sent := attempts.snapshot()
	canceled, problems := m3Join(sent, got)
	for _, p := range problems {
		t.Errorf("live %s: %s", d.name, p)
	}
	if len(canceled) > 0 {
		t.Errorf("live %s: attempts %v were canceled before they arrived, in a session that cancels nothing", d.name, canceled)
	}
	if t.Failed() {
		t.FailNow()
	}
	turnNo := map[string]int{}
	round := map[string]int{}
	for k, x := range all {
		id := sent[x.n-1].turn
		if id == "" {
			t.Fatalf("live %s: attempt %d carried no host turn", d.name, x.n)
		}
		no, ok := turnNo[id]
		if !ok {
			no = len(turnNo) + 1
			turnNo[id] = no
		}
		round[id]++
		parts, marks := d.read(t, x.request)
		s.requests = append(s.requests, m3Request{turn: no, round: round[id], reply: k + 1, body: x.request,
			parts: parts, marks: marks, members: m3Members(t, x.request)})
		if round[id] == 1 {
			opening, ok := m3Opening(parts[len(parts)-1].bytes)
			if !ok {
				t.Fatalf("live %s: turn %d's first request carries no turn block in %s", d.name, no, parts[len(parts)-1].label)
			}
			s.words = append(s.words, opening)
			s.current = append(s.current, len(parts)-1)
		} else if c := s.current[no-1]; c >= len(parts) || !bytes.HasPrefix(parts[c].bytes, []byte(s.words[no-1])) {
			t.Errorf("live %s: turn %d request %d does not open with the turn's own opening message", d.name, no, round[id])
		}
		u := m3ReadUsage(t, d, x.response.Bytes())
		usage = append(usage, u)
		line := fmt.Sprintf("live %s turn %02d round %d: %d bytes; input %d tokens, cached %d (%.1f%%), written %d; reasoning carried in %d block(s)",
			d.name, no, round[id], len(x.request), u.input, u.cached, m3Share(u.cached, u.input), u.written, m3CarriedReasoning(t, d, x.request))
		if u.diagnosis != "" {
			line += "; cache diagnosis " + u.diagnosis
		}
		t.Log(line)
	}
	t.Logf("live %s: %d requests in %d host turns, attributed at dispatch", d.name, len(all), len(turnNo))
	mu.Lock()
	s.others = others
	mu.Unlock()
	if s.others != 0 {
		t.Logf("live %s: %d requests during the session were no resident turn's (a facility's pass); they are not counted", d.name, s.others)
	}
	return s, usage
}

func m3ReadUsage(t *testing.T, d m3Dialect, raw []byte) m3LiveUsage {
	t.Helper()
	objects := m3Objects(raw)
	num := func(m map[string]any, keys ...string) int {
		var v any = m
		for _, k := range keys {
			mm, ok := v.(map[string]any)
			if !ok {
				return 0
			}
			v = mm[k]
		}
		f, _ := v.(float64)
		return int(f)
	}

	var u m3LiveUsage
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:

			switch typ, _ := x["type"].(string); {
			case typ == "thinking" || typ == "redacted_thinking" || typ == "reasoning":
				u.reasoned = true
				u.completed = u.completed || m3Completed(x)
			case typ == "signature_delta" && x["signature"] != nil && x["signature"] != "":
				u.completed = true
			case x["thoughtSignature"] != nil && x["thoughtSignature"] != "":
				u.reasoned, u.completed = true, true
			case x["reasoning_content"] != nil && x["reasoning_content"] != "":
				u.reasoned, u.completed = true, true
			}
			if diag, ok := x["diagnostics"]; ok && diag != nil && u.diagnosis == "" {
				b, _ := json.Marshal(diag)
				u.diagnosis = string(b)
			}
			for key, inner := range x {
				m, ok := inner.(map[string]any)
				if !ok {
					walk(inner)
					continue
				}
				switch {
				case key == "usage" && m3DialectOf(d) == llm.DialectAnthropic:
					read, wrote := num(m, "cache_read_input_tokens"), num(m, "cache_creation_input_tokens")
					u.input = max(u.input, num(m, "input_tokens")+read+wrote)
					u.cached, u.written = max(u.cached, read), max(u.written, wrote)
				case key == "usage" && m3DialectOf(d) == llm.DialectResponses:
					u.input = max(u.input, num(m, "input_tokens"))
					u.cached = max(u.cached, num(m, "input_tokens_details", "cached_tokens"))
					u.written = max(u.written, num(m, "input_tokens_details", "cache_write_tokens"))
				case key == "usage":
					u.input = max(u.input, num(m, "prompt_tokens"))
					u.cached = max(u.cached, num(m, "prompt_tokens_details", "cached_tokens"))
					u.written = max(u.written, num(m, "prompt_tokens_details", "cache_write_tokens"))
				case key == "usageMetadata":
					u.input = max(u.input, num(m, "promptTokenCount"))
					u.cached = max(u.cached, num(m, "cachedContentTokenCount"))
				default:
					walk(m)
				}
			}
		case []any:
			for _, e := range x {
				walk(e)
			}
		}
	}
	for _, o := range objects {
		walk(o)
	}
	if m3DialectOf(d) == llm.DialectResponses {
		u.completed = m3ResponsesCarries(objects)
	}
	return u
}

func m3Completed(x map[string]any) bool {
	for _, k := range []string{"signature", "data", "encrypted_content"} {
		if v, ok := x[k].(string); ok && v != "" {
			return true
		}
	}
	return false
}

func m3Share(part, whole int) float64 {
	if whole == 0 {
		return 0
	}
	return 100 * float64(part) / float64(whole)
}

func m3CarriedReasoning(t *testing.T, d m3Dialect, body []byte) int {
	t.Helper()
	m := m3Members(t, body)
	n := 0
	switch m3DialectOf(d) {
	case llm.DialectAnthropic:
		var msgs []struct{ Content []struct{ Type string } }
		_ = json.Unmarshal(m["messages"], &msgs)
		for _, msg := range msgs {
			for _, b := range msg.Content {
				if b.Type == "thinking" || b.Type == "redacted_thinking" {
					n++
				}
			}
		}
	case llm.DialectResponses:
		var items []struct{ Type string }
		_ = json.Unmarshal(m["input"], &items)
		for _, it := range items {
			if it.Type == "reasoning" {
				n++
			}
		}
	case llm.DialectGemini:
		var contents []struct {
			Parts []struct {
				ThoughtSignature string `json:"thoughtSignature"`
			}
		}
		_ = json.Unmarshal(m["contents"], &contents)
		for _, c := range contents {
			for _, p := range c.Parts {
				if p.ThoughtSignature != "" && p.ThoughtSignature != "skip_thought_signature_validator" {
					n++
				}
			}
		}
	default:
		var msgs []struct {
			ReasoningContent string `json:"reasoning_content"`
		}
		_ = json.Unmarshal(m["messages"], &msgs)
		for _, msg := range msgs {
			if msg.ReasoningContent != "" {
				n++
			}
		}
	}
	return n
}

func m3LiveReasoning(t *testing.T, d m3Dialect, s *m3Session, usage []m3LiveUsage) {
	t.Helper()
	carried, resets := 0, 0
	for i, r := range s.requests {
		n := m3CarriedReasoning(t, d, r.body)
		if n > 0 {
			carried++
		}
		if i == 0 || s.requests[i-1].turn != r.turn {
			continue
		}
		prev := s.requests[i-1]
		was := m3CarriedReasoning(t, d, prev.body)
		if kind := m3ResetKind(n, was, d.replays, usage[i-1].reasoned); kind != "" {
			resets++
			declared := bytes.Count(r.body, []byte(m3ResetNote)) > bytes.Count(prev.body, []byte(m3ResetNote))
			if kind == "fell" {
				t.Errorf("live %s: turn %d request %d dropped reasoning its turn was carrying: it carries %d reasoning block(s), the request before it %d (declared to the identity: %t)",
					d.name, r.turn, r.round, n, was, declared)
			} else {
				t.Errorf("live %s: turn %d request %d carries no more reasoning than the request before it (%d block(s)), whose answer reasoned; that answer finished a reasoning item it can carry: %t (declared to the identity: %t)",
					d.name, r.turn, r.round, n, usage[i-1].completed, declared)
			}
		}
	}
	t.Logf("live row: %-28s %8d %8d %7d", d.name, len(s.requests), carried, resets)
	if strings.HasPrefix(d.name, "anthropic") && carried == 0 {
		t.Errorf("live %s: no request carried thinking into a later call of its turn, so whether the vendor keeps it was not asked", d.name)
	}
}

func m3LiveShare(t *testing.T, d m3Dialect, s *m3Session, usage []m3LiveUsage) {
	t.Helper()
	input, cached := 0, 0
	for i, r := range s.requests {
		if r.turn > 1 {
			input += usage[i].input
			cached += usage[i].cached
		}
	}
	t.Logf("live %s: after the first turn, %d of %d input tokens were read from the cache (%.1f%%)", d.name, cached, input, m3Share(cached, input))
	if (strings.HasPrefix(d.name, "anthropic") || d.name == "openai-chat-explicit-cache") && cached == 0 {
		t.Errorf("live %s: nothing was read from the cache after the first turn", d.name)
	}
}
