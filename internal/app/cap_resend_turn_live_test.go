package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/interaction"
	"github.com/aiii-dot-id/aii-os/internal/llm"
)

func TestACapResendIsADispatchOfItsOwnInTheSameTurn(t *testing.T) {
	var mu sync.Mutex
	var fields []string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var body map[string]any
		caps := "a body that does not decode"
		if json.NewDecoder(req.Body).Decode(&body) == nil {
			var present []string
			for _, k := range []string{"max_tokens", "max_completion_tokens"} {
				if v, ok := body[k]; ok {
					present = append(present, fmt.Sprintf("%s=%#v", k, v))
				}
			}
			caps = "{" + strings.Join(present, " ") + "}"
		}
		_, old := body["max_tokens"]
		mu.Lock()
		fields = append(fields, caps)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if old {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"Unsupported parameter: 'max_tokens' is not supported with this model.","type":"invalid_request_error","param":"max_tokens","code":"unsupported_parameter"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"c","object":"chat.completion","model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
	}))
	t.Cleanup(up.Close)
	relay := newM3ControlRelay(t, up.URL)
	ru, err := url.Parse(relay.srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	att := newM3Attempts()
	client := llm.New(&llm.ClientConfig{Entry: "Vendor Entry", Endpoint: up.URL, APIKey: "k", Model: "gpt-new", Provider: "openai",
		Retries: -1, TimeoutSeconds: 5, MaxOutputTokens: 1234, NoStream: true, CapFieldRetry: llm.CapFieldNoModelRow,
		Transport: att.transport(ru)})
	ctx := interaction.WithTurn(t.Context(), "turn_cap")
	if _, err := client.Chat(ctx, []llm.Message{{Role: "user", Content: "go"}}, llm.ChatOptions{}); err != nil {
		t.Fatalf("the resend was answered, so the call is: %v", err)
	}
	sent := att.snapshot()
	if len(sent) != 2 {
		t.Fatalf("%d dispatches; want the refused request and the resend, each its own", len(sent))
	}
	if sent[0].n == sent[1].n {
		t.Fatalf("the resend shares the refused request's dispatch %d", sent[0].n)
	}
	for _, a := range sent {
		if a.turn != "turn_cap" {
			t.Fatalf("dispatch %d is attributed to turn %q; the resend belongs to the turn that sent the first body, turn_cap", a.n, a.turn)
		}
	}
	mu.Lock()
	got := strings.Join(fields, ", ")
	mu.Unlock()
	if got != "{max_tokens=1234}, {max_completion_tokens=1234}" {
		t.Fatalf("the stand-in was sent the cap fields %s; want exactly max_tokens=1234, then exactly max_completion_tokens=1234", got)
	}
	if _, problems := m3Join(sent, relay.got()); len(problems) != 0 {
		t.Fatalf("what the relay read does not join what was dispatched: %v", problems)
	}
}
