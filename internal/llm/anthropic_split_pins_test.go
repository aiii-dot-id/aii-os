package llm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestChatAnthropicSplitPinsContentTypeMismatchAndNoPostBytesRetry(t *testing.T) {
	t.Run("non-stream request receiving SSE text delta then EOF decodes SSE, tells observer, and never retries", func(t *testing.T) {
		var reqCount atomic.Int32
		var sawStreamField atomic.Bool
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			reqCount.Add(1)
			raw, _ := io.ReadAll(r.Body)
			var body map[string]any
			if err := json.Unmarshal(raw, &body); err == nil {
				if v, ok := body["stream"].(bool); ok && v {
					sawStreamField.Store(true)
				}
			}
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			w.WriteHeader(http.StatusOK)

			io.WriteString(w, "event: message_start\n"+
				"data: {\"type\":\"message_start\",\"message\":{\"id\":\"m_sse\",\"content\":[],\"usage\":{\"input_tokens\":3,\"output_tokens\":0}}}\n\n"+
				"data: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n"+
				"data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"partial-chunk\"}}\n\n")
		}))
		defer srv.Close()

		c := New(&ClientConfig{
			Endpoint:        srv.URL,
			APIKey:          "sk-test",
			Model:           "claude-fable-5",
			Provider:        "anthropic",
			Headers:         anthropicHeaders(),
			MaxOutputTokens: 1024,
			NoStream:        true,
			Retries:         2,
			RetryBackoffMS:  1,
		})
		say, got := told()
		_, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "hi"}}, ChatOptions{OnText: say})
		if err == nil || !strings.Contains(err.Error(), "decode anthropic response:") {
			t.Fatalf("expected decode anthropic response error on truncated SSE, got %v", err)
		}
		if sawStreamField.Load() {
			t.Fatalf("expected req.Stream == false when NoStream=true")
		}
		if n := reqCount.Load(); n != 1 {
			t.Fatalf("post-bytes SSE decode failure must NOT retry: got %d HTTP requests, want 1", n)
		}
		if strings.Join(*got, "|") != "partial-chunk" {
			t.Fatalf("SSE observer must receive streamed text prior to decode failure: got %q", *got)
		}
	})

	t.Run("stream request receiving truncated application/json decodes JSON and never retries", func(t *testing.T) {
		var reqCount atomic.Int32
		var sawStreamTrue atomic.Bool
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			reqCount.Add(1)
			raw, _ := io.ReadAll(r.Body)
			var body map[string]any
			if err := json.Unmarshal(raw, &body); err == nil {
				if v, ok := body["stream"].(bool); ok && v {
					sawStreamTrue.Store(true)
				}
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			io.WriteString(w, `{"id":"m_json","content":[{"type":"text","text":"cut`)
		}))
		defer srv.Close()

		c := New(&ClientConfig{
			Endpoint:        srv.URL,
			APIKey:          "sk-test",
			Model:           "claude-fable-5",
			Provider:        "anthropic",
			Headers:         anthropicHeaders(),
			MaxOutputTokens: 1024,
			NoStream:        false,
			Retries:         2,
			RetryBackoffMS:  1,
		})
		say, got := told()
		_, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "hi"}}, ChatOptions{OnText: say})
		if err == nil || !strings.Contains(err.Error(), "decode anthropic response:") {
			t.Fatalf("expected decode anthropic response error on truncated JSON, got %v", err)
		}
		var synErr *json.SyntaxError
		if !errors.As(err, &synErr) {
			t.Fatalf("truncated application/json must fail via json.Unmarshal (*json.SyntaxError), not SSE: got %T: %v", err, err)
		}
		if !sawStreamTrue.Load() {
			t.Fatalf("expected req.Stream == true when NoStream=false")
		}
		if n := reqCount.Load(); n != 1 {
			t.Fatalf("post-bytes JSON decode failure must NOT retry: got %d HTTP requests, want 1", n)
		}
		if len(*got) != 0 {
			t.Fatalf("JSON decode path must not call text observer, got %q", *got)
		}
	})

	t.Run("pre-response 503 retry increments claudeHeaders attempt monotonically with stable promptID", func(t *testing.T) {
		var mu sync.Mutex
		var retryCounts []string
		var promptIDs []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			retryCounts = append(retryCounts, r.Header.Get("x-stainless-retry-count"))
			promptIDs = append(promptIDs, r.Header.Get("x-claude-code-prompt-id"))
			n := len(retryCounts)
			mu.Unlock()
			if n == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				io.WriteString(w, `{"type":"error","error":{"type":"overloaded_error","message":"try again"}}`)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"id":"m_ok","model":"claude-fable-5","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":5,"output_tokens":2}}`)
		}))
		defer srv.Close()

		c := New(&ClientConfig{
			Endpoint:        srv.URL,
			Credential:      fixedCredential{token: "oauth-tok"},
			ClaudeCode:      claude2283Profile(),
			Model:           "claude-fable-5",
			Provider:        "anthropic",
			MaxOutputTokens: 1024,
			Retries:         1,
			RetryBackoffMS:  1,
		})
		resp, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "hi"}}, ChatOptions{})
		if err != nil {
			t.Fatalf("expected retry to succeed on attempt 2, got %v", err)
		}
		if resp.Choices[0].Message.Content != "ok" {
			t.Fatalf("unexpected reply: %q", resp.Choices[0].Message.Content)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(retryCounts) != 2 || retryCounts[0] != "0" || retryCounts[1] != "1" {
			t.Fatalf("expected monotonic retry counts [0 1], got %v", retryCounts)
		}
		if promptIDs[0] == "" || promptIDs[0] != promptIDs[1] {
			t.Fatalf("expected non-empty identical promptID across retries, got %v", promptIDs)
		}
	})
}

func TestChatAnthropicSplitPinsFourSlotCacheBudgetAndReservationOrder(t *testing.T) {
	var captured anthRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &captured); err != nil {
			t.Errorf("unmarshal request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"m1","content":[{"type":"text","text":"done"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":1}}`)
	}))
	defer srv.Close()

	c := New(&ClientConfig{
		Endpoint:        srv.URL,
		APIKey:          "sk-test",
		Model:           "claude-fable-5",
		Provider:        "anthropic",
		Headers:         anthropicHeaders(),
		MaxOutputTokens: 1024,
		Cache:           &CachePolicy{Mode: CacheAuto, TTL: "1h", TailTTL: "5m"},
	})
	msgs := []Message{
		{Role: "system", Content: "sys-1"},
		{Role: "system", Content: "sys-2"},
		{Role: "system", Content: "sys-3"},
		{Role: "user", Content: "turn-1"},
		{Role: "assistant", Content: "reply-1"},
		{Role: "user", Content: "turn-2", CacheBefore: true},
	}
	tools := []ToolDefinition{
		{Type: "function", Function: ToolFunction{Name: "t1", Description: "d1"}},
		{Type: "function", Function: ToolFunction{Name: "t2", Description: "d2"}},
	}
	if _, err := c.Chat(context.Background(), msgs, ChatOptions{Tools: tools}); err != nil {
		t.Fatalf("Chat: %v", err)
	}

	if len(captured.System) != 3 {
		t.Fatalf("expected 3 system blocks, got %d", len(captured.System))
	}
	if captured.System[0].CacheControl == nil || captured.System[0].CacheControl.TTL != "1h" ||
		captured.System[1].CacheControl == nil || captured.System[1].CacheControl.TTL != "1h" ||
		captured.System[2].CacheControl != nil {
		t.Fatalf("system cache markers wrong: [0]=%v [1]=%v [2]=%v", captured.System[0].CacheControl, captured.System[1].CacheControl, captured.System[2].CacheControl)
	}
	if captured.Tools[0].CacheControl != nil || captured.Tools[1].CacheControl == nil {
		t.Fatalf("tool cache markers wrong: [0]=%v [1]=%v", captured.Tools[0].CacheControl, captured.Tools[1].CacheControl)
	}
	if captured.Messages[1].Content[0].CacheControl != nil {
		t.Fatalf("CacheBefore must not steal reserved tail slot; got %+v", captured.Messages[1].Content[0].CacheControl)
	}
	tailCC := captured.Messages[2].Content[0].CacheControl
	if tailCC == nil || tailCC.TTL != "5m" {
		t.Fatalf("tail must receive reserved slot with TailTTL=5m, got %+v", tailCC)
	}
}

func TestChatAnthropicSplitPinsMessageTranslationAndRequestFields(t *testing.T) {
	t.Run("translation order, merged tool_results, PDF document block, and RequireTool precedence", func(t *testing.T) {
		var captured anthRequest
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			if err := json.Unmarshal(raw, &captured); err != nil {
				t.Errorf("unmarshal request: %v", err)
			}
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"id":"m2","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":1}}`)
		}))
		defer srv.Close()

		c := New(&ClientConfig{
			Endpoint:        srv.URL,
			APIKey:          "sk-test",
			Model:           "claude-fable-5",
			Provider:        "anthropic",
			Headers:         anthropicHeaders(),
			MaxOutputTokens: 1024,
			Cache:           &CachePolicy{Mode: CacheOff},
		})
		tc1 := ToolCall{ID: "call_1", Type: "function"}
		tc1.Function.Name = "lookup"
		tc1.Function.Arguments = `{"k":"v1"}`
		tc2 := ToolCall{ID: "call_2", Type: "function"}
		tc2.Function.Name = "lookup"
		tc2.Function.Arguments = `{"k":"v2"}`
		msgs := []Message{
			{Role: "system", Content: "sys"},
			{
				Role:    "user",
				Content: "inspect these",
				Images: []Image{
					{MediaType: "image/png", Data: []byte{0x89, 0x50}},
					{MediaType: "application/pdf", Data: []byte("%PDF-1.4")},
				},
			},
			{
				Role:    "assistant",
				Content: "checking",
				Thinking: []ThinkingBlock{
					{Kind: "thinking", Text: "step 1", Signature: "sig1"},
					{Kind: "redacted_thinking", Data: "opaque"},
				},
				ToolCalls: []ToolCall{tc1, tc2},
			},
			{Role: "tool", ToolCallID: "call_1", Content: "res1"},
			{Role: "tool", ToolCallID: "call_2", Content: "res2"},
		}
		oneTool := []ToolDefinition{{Type: "function", Function: ToolFunction{Name: "lookup", Description: "lookup"}}}

		_, err := c.Chat(context.Background(), msgs, ChatOptions{Tools: oneTool, RequireTool: true})
		if err != nil {
			t.Fatalf("Chat: %v", err)
		}
		if captured.ToolChoice == nil || captured.ToolChoice.Type != "any" {
			t.Fatalf("RequireTool must emit tool_choice type=any, got %+v", captured.ToolChoice)
		}
		if _, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "plain"}}, ChatOptions{Tools: oneTool, DisableTools: true}); err != nil {
			t.Fatalf("Chat DisableTools: %v", err)
		}
		if captured.ToolChoice == nil || captured.ToolChoice.Type != "none" {
			t.Fatalf("DisableTools must emit tool_choice type=none, got %+v", captured.ToolChoice)
		}

		if _, err := c.Chat(context.Background(), msgs, ChatOptions{Tools: oneTool, RequireTool: true}); err != nil {
			t.Fatalf("Chat: %v", err)
		}
		if len(captured.Messages) != 3 {
			t.Fatalf("expected 3 messages (user, assistant, merged tool_results), got %d", len(captured.Messages))
		}

		uBlocks := captured.Messages[0].Content
		if len(uBlocks) != 3 || uBlocks[0].Type != "image" || uBlocks[1].Type != "document" || uBlocks[2].Type != "text" {
			t.Fatalf("user media block ordering wrong: %+v", uBlocks)
		}

		aBlocks := captured.Messages[1].Content
		if len(aBlocks) != 5 || aBlocks[0].Type != "thinking" || aBlocks[1].Type != "redacted_thinking" || aBlocks[2].Type != "text" ||
			aBlocks[3].Type != "tool_use" || aBlocks[3].ID != "call_1" ||
			aBlocks[4].Type != "tool_use" || aBlocks[4].ID != "call_2" {
			t.Fatalf("assistant block ordering wrong: %+v", aBlocks)
		}

		tBlocks := captured.Messages[2].Content
		if captured.Messages[2].Role != "user" || len(tBlocks) != 2 ||
			tBlocks[0].Type != "tool_result" || tBlocks[0].ToolUseID != "call_1" || tBlocks[0].Content != "res1" ||
			tBlocks[1].Type != "tool_result" || tBlocks[1].ToolUseID != "call_2" || tBlocks[1].Content != "res2" {
			t.Fatalf("consecutive tool_results must merge into one user message with preserved IDs and order: %+v", captured.Messages[2])
		}
	})

	t.Run("systemOnly moves system prompt to user message with empty req.System", func(t *testing.T) {
		var captured anthRequest
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &captured)
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"id":"m3","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`)
		}))
		defer srv.Close()

		c := New(&ClientConfig{
			Endpoint:        srv.URL,
			APIKey:          "sk-test",
			Model:           "claude-fable-5",
			Provider:        "anthropic",
			Headers:         anthropicHeaders(),
			MaxOutputTokens: 1024,
		})
		if _, err := c.Chat(context.Background(), []Message{{Role: "system", Content: "solo system"}}, ChatOptions{}); err != nil {
			t.Fatalf("systemOnly Chat: %v", err)
		}
		if len(captured.System) != 0 {
			t.Fatalf("systemOnly must leave req.System empty, got %+v", captured.System)
		}
		if len(captured.Messages) != 1 || captured.Messages[0].Role != "user" || captured.Messages[0].Content[0].Text != "solo system" {
			t.Fatalf("systemOnly must emit single user message, got %+v", captured.Messages)
		}
	})

	t.Run("invalid NativeContent and unsupported media fail before HTTP", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()

		c := New(&ClientConfig{
			Endpoint:        srv.URL,
			APIKey:          "sk-test",
			Model:           "claude-fable-5",
			Provider:        "anthropic",
			Headers:         anthropicHeaders(),
			MaxOutputTokens: 1024,
		})
		if _, err := c.Chat(context.Background(), []Message{{Role: "assistant", NativeDialect: "anthropic", NativeContent: json.RawMessage(`{"not":"an-array"}`)}}, ChatOptions{}); err == nil || !strings.Contains(err.Error(), "invalid native assistant replay:") {
			t.Fatalf("expected invalid native assistant replay error, got %v", err)
		}
		if _, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "x", Images: []Image{{MediaType: "audio/wav", Data: []byte("RIFF")}}}}, ChatOptions{}); err == nil {
			t.Fatalf("expected unwritten media type error, got nil")
		}
		if calls.Load() != 0 {
			t.Fatalf("validation failures must not hit HTTP, got %d calls", calls.Load())
		}
	})
}

func TestChatAnthropicSplitPinsResponseDecodingContracts(t *testing.T) {
	t.Run("unknown stop_reason passes through, ReasoningAccount omits redacted/blank, OutputTokens gated on Reported", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("request-id", "req_pin_42")

			io.WriteString(w, `{
				"id": "msg_pin_1",
				"model": "claude-fable-5",
				"content": [
					{"type": "thinking", "thinking": "first thought", "signature": "s1"},
					{"type": "redacted_thinking", "data": "secret-blob"},
					{"type": "thinking", "thinking": "   ", "signature": "s2"},
					{"type": "thinking", "thinking": "second thought", "signature": "s3"},
					{"type": "text", "text": "line one"},
					{"type": "text", "text": "line two"}
				],
				"stop_reason": "refusal",
				"usage": {"input_tokens": 10, "output_tokens": -1}
			}`)
		}))
		defer srv.Close()

		c := New(&ClientConfig{
			Endpoint:        srv.URL,
			APIKey:          "sk-test",
			Model:           "claude-fable-5",
			Provider:        "anthropic",
			Headers:         anthropicHeaders(),
			MaxOutputTokens: 1024,
			NoStream:        true,
		})
		resp, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "hi"}}, ChatOptions{})
		if err != nil {
			t.Fatalf("Chat: %v", err)
		}
		if resp.RequestID != "req_pin_42" || resp.ID != "msg_pin_1" || resp.ModelID != "claude-fable-5" {
			t.Fatalf("response metadata mismatch: id=%q model=%q reqID=%q", resp.ID, resp.ModelID, resp.RequestID)
		}
		ch := resp.Choices[0]
		if ch.FinishReason != "refusal" {
			t.Fatalf("unknown StopReason must pass through unchanged, got %q", ch.FinishReason)
		}
		if ch.Message.Content != "line one\nline two" {
			t.Fatalf("text blocks must join with newline, got %q", ch.Message.Content)
		}
		if ch.ReasoningAccount != "first thought\n\nsecond thought" {
			t.Fatalf("ReasoningAccount mismatch: got %q", ch.ReasoningAccount)
		}
		if resp.Usage.Reported {
			t.Fatalf("negative output_tokens must not mark Usage.Reported=true")
		}
		if ch.Message.OutputTokens != 0 {
			t.Fatalf("OutputTokens must stay 0 when Usage.Reported==false, got %d", ch.Message.OutputTokens)
		}
	})
}
