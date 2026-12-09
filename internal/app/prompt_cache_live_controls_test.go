package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/llm"
)

func m3LiveClient(t *testing.T, d m3Dialect) llm.ClientConfig {
	t.Helper()
	dir := t.TempDir()
	model := m3LiveModel(t, d)
	if m := os.Getenv("AII_PROMPT_LIVE_MODEL"); m != "" {
		model = m
	}
	entry := liveProvider(t, d.entry, model)
	switch d.name {
	case "openai-chat":
		url := os.Getenv("AII_PROMPT_LIVE_LOCAL_URL")
		local := os.Getenv("AII_PROMPT_LIVE_LOCAL_MODEL")
		if url == "" || local == "" {
			t.Fatal("the local row needs AII_PROMPT_LIVE_LOCAL_URL and AII_PROMPT_LIVE_LOCAL_MODEL: the operator's own server and the model it serves")
		}
		entry = liveProvider(t, d.entry, local)
		entry.URL = url
		entry.APIKey = os.Getenv("AII_PROMPT_LIVE_LOCAL_KEY")
		entry.ReplayReasoning = true
	case "anthropic", "openai-chat-explicit-cache", "gemini", "responses-api-key":
		if os.Getenv(entry.VendorKeyEnv) == "" {
			t.Fatalf("the %s row needs %s", d.name, entry.VendorKeyEnv)
		}
		entry.APIKeyEnv = entry.VendorKeyEnv
		if api := m3LiveAPIType(d); api != "" {
			entry.APIType = api
		}
	default:
		m3KeepOriginal(t, entry)
	}
	writeTestProviders(t, dir, entry)
	r := New(&Config{LLM: LLMConfig{Provider: entry.Name, Model: entry.DefaultModel, TimeoutSeconds: 300, Retries: -1}, SourcePath: filepath.Join(dir, "config.json")})
	t.Cleanup(func() { stopAppBackground(t, r) })
	cc, _, err := r.resolveLLM()
	if err != nil {
		t.Fatalf("live %s: resolve %q: %v", d.name, d.entry, err)
	}
	if got := llm.DialectFor(cc.Provider); got != m3DialectOf(d) {
		t.Fatalf("live %s: the entry %q resolved to the %q dialect, want %q", d.name, d.entry, got, m3DialectOf(d))
	}
	t.Logf("live %s: %s at %s, model %s", d.name, d.entry, cc.Endpoint, cc.Model)
	return cc
}

func m3LiveAPIType(d m3Dialect) string {
	switch d.name {
	case "openai-chat-explicit-cache":
		return "openai"
	case "responses-api-key":
		return "responses"
	}
	return ""
}

func m3LiveModel(t *testing.T, d m3Dialect) string {
	t.Helper()
	if d.name == "openai-chat-explicit-cache" {
		return "gpt-5.4-mini"
	}
	return m3Model(t, d)
}

func TestTheLiveRowsOnAKeyAskTheirOwnDialect(t *testing.T) {
	assertLiveRowsAskTheirOwnDialect(t)
	t.Run("ignores-caller-live-model-override", func(t *testing.T) {
		const callerOverride = "caller-override-model"
		t.Setenv("AII_PROMPT_LIVE_MODEL", callerOverride)
		t.Run("inner", assertLiveRowsAskTheirOwnDialect)
		if got := os.Getenv("AII_PROMPT_LIVE_MODEL"); got != callerOverride {
			t.Errorf("caller AII_PROMPT_LIVE_MODEL = %q after subtest, want %q", got, callerOverride)
		}
	})
}

func assertLiveRowsAskTheirOwnDialect(t *testing.T) {
	t.Helper()
	t.Setenv("AII_PROMPT_LIVE_MODEL", "")
	shipped := func(name string) providerEntry {
		for _, e := range embeddedRegistry().Providers {
			if e.Name == name {
				return e
			}
		}
		t.Fatalf("embedded provider %q not found", name)
		return providerEntry{}
	}
	openAI := shipped("OpenAI")
	for _, want := range []struct {
		row, model, url string
		dialect         llm.Dialect
	}{
		{"openai-chat-explicit-cache", "gpt-5.4-mini", "https://api.openai.com/v1", llm.DialectOpenAI},
		{"responses-api-key", openAI.DefaultModel, "https://api.openai.com/v1", llm.DialectResponses},
		{"anthropic", shipped("Anthropic").DefaultModel, shipped("Anthropic").URL, llm.DialectAnthropic},
		{"gemini", shipped("Google Gemini").DefaultModel, shipped("Google Gemini").URL, llm.DialectGemini},
	} {
		t.Run(want.row, func(t *testing.T) {
			var d m3Dialect
			for _, x := range m3Dialects() {
				if x.name == want.row {
					d = x
				}
			}
			if d.name == "" {
				t.Fatalf("no row %q", want.row)
			}
			t.Setenv(shipped(d.entry).VendorKeyEnv, "m3-offline-fixture-key")
			cc := m3LiveClient(t, d)
			if got := llm.DialectFor(cc.Provider); got != want.dialect {
				t.Errorf("%s resolves to the %q dialect, want %q", want.row, got, want.dialect)
			}
			if cc.Model != want.model {
				t.Errorf("%s asks model %q, want %q", want.row, cc.Model, want.model)
			}
			if got, w := strings.TrimSuffix(cc.Endpoint, "/"), strings.TrimSuffix(want.url, "/"); got != w {
				t.Errorf("%s is sent to %q, want %q", want.row, got, w)
			}
		})
	}
}

func TestOnlyAReasoningItemTheParserKeepsIsCarried(t *testing.T) {
	ev := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return "data: " + string(b) + "\n\n"
	}
	reasoning := map[string]any{"type": "reasoning", "id": "rs_1", "encrypted_content": "enc"}
	message := map[string]any{"type": "message", "id": "msg_1"}
	done := func(output ...any) string {
		if output == nil {
			output = []any{}
		}
		return ev(map[string]any{"type": "response.completed", "response": map[string]any{"id": "r", "output": output}})
	}
	for _, c := range []struct {
		name, stream string
		want         bool
	}{
		{"a provisional item only", ev(map[string]any{"type": "response.output_item.added", "item": reasoning}) + done(), false},
		{"an item the terminal output replaced", ev(map[string]any{"type": "response.output_item.done", "item": reasoning}) + done(message), false},
		{"a finished item with its encrypted content", ev(map[string]any{"type": "response.output_item.done", "item": reasoning}) + done(), true},
		{"a finished item without it", ev(map[string]any{"type": "response.output_item.done", "item": map[string]any{"type": "reasoning", "id": "rs_2"}}) + done(), false},
		{"the terminal output's own item", done(message, reasoning), true},
		{"a finished item and no terminal event", ev(map[string]any{"type": "response.output_item.done", "item": reasoning}), false},
		{"a finished item and a failure", ev(map[string]any{"type": "response.output_item.done", "item": reasoning}) +
			ev(map[string]any{"type": "response.failed", "response": map[string]any{"id": "r", "error": map[string]any{"message": "x"}}}), false},
	} {
		if got := m3ResponsesCarries(m3Objects([]byte(c.stream))); got != c.want {
			t.Errorf("%s: carried %t, want %t", c.name, got, c.want)
		}
	}
}

func m3KeepOriginal(t *testing.T, entry providerEntry) {
	t.Helper()
	path := entry.CredentialOptions["default_file"]
	if strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			t.Fatal(err)
		}
		path = filepath.Join(home, path[2:])
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Logf("live: %s is not readable here (%v); the entry reads its credential elsewhere", path, err)
		return
	}
	digest := sha256.Sum256(before)
	t.Cleanup(func() {
		after, err := os.ReadFile(path)
		if err != nil || sha256.Sum256(after) != digest {
			t.Errorf("the credential original %s changed during the row (%v)", path, err)
		}
	})
}

func m3Objects(raw []byte) []map[string]any {
	var objects []map[string]any
	add := func(b []byte) {
		var v map[string]any
		if json.Unmarshal(b, &v) == nil {
			objects = append(objects, v)
		}
	}
	if bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) {
		add(raw)
		return objects
	}
	for _, line := range bytes.Split(raw, []byte("\n")) {
		if p, ok := bytes.CutPrefix(bytes.TrimSpace(line), []byte("data:")); ok {
			add(bytes.TrimSpace(p))
		}
	}
	return objects
}

func m3ResponsesCarries(objects []map[string]any) bool {
	var items []any
	terminal := false
	for _, o := range objects {
		switch o["type"] {
		case "response.output_item.done":
			items = append(items, o["item"])
		case "response.completed", "response.incomplete":
			terminal = true
			if r, ok := o["response"].(map[string]any); ok {
				if out, ok := r["output"].([]any); ok && len(out) > 0 {
					items = out
				}
			}
		case "response.failed", "error":
			return false
		}
	}
	if !terminal {
		return false
	}
	for _, it := range items {
		if m, ok := it.(map[string]any); ok && m["type"] == "reasoning" {
			if v, ok := m["encrypted_content"].(string); ok && v != "" {
				return true
			}
		}
	}
	return false
}

func m3ResetKind(n, was int, replays, reasoned bool) string {
	switch {
	case n < was:
		return "fell"
	case replays && reasoned && n == was:
		return "flat"
	}
	return ""
}

func TestAResetIsToldAsAFallOrAFlatCount(t *testing.T) {
	for _, c := range []struct {
		n, was            int
		replays, reasoned bool
		want              string
	}{
		{0, 1, true, true, "fell"},
		{1, 2, false, false, "fell"},
		{1, 1, true, true, "flat"},
		{1, 1, true, false, ""},
		{1, 1, false, true, ""},
		{2, 1, true, true, ""},
	} {
		if got := m3ResetKind(c.n, c.was, c.replays, c.reasoned); got != c.want {
			t.Errorf("m3ResetKind(%d, %d, %t, %t) = %q, want %q", c.n, c.was, c.replays, c.reasoned, got, c.want)
		}
	}
}
