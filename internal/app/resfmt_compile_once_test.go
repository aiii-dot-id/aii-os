package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/conversation"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/jsonschema"
	"github.com/aiii-dot-id/aii-os/internal/llm"
	"github.com/coder/websocket"
)

func TestStructuredTurnCompilesResponseFormatOnce(t *testing.T) {
	t.Run("conforming_structured_turn_5_to_1_name_isolated", func(t *testing.T) {
		const measuredName = "measured_answer_conforming"
		a, root := dispatchApp(t)
		defer stopApp(t, a)
		file := filepath.Join(root, "answer.txt")
		if err := writeFileForTest(file, "answer is 42\n"); err != nil {
			t.Fatal(err)
		}
		var calls atomic.Int32
		provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {

			if _, err := jsonschema.Compile(map[string]any{
				"type":                 "object",
				"properties":           map[string]any{"other": map[string]any{"type": "string"}},
				"additionalProperties": false,
			}); err != nil {
				t.Errorf("background jsonschema.Compile failed: %v", err)
			}
			if err := llm.ValidateResponseFormat(&llm.ResponseFormat{
				Type: "json_schema",
				JSONSchema: &llm.JSONSchemaFormat{
					Name:   "background_other_contract",
					Strict: true,
					Schema: map[string]any{"type": "object", "additionalProperties": false},
				},
			}); err != nil {
				t.Errorf("background ValidateResponseFormat failed: %v", err)
			}
			w.Header().Set("Content-Type", "application/json")
			if calls.Add(1) == 1 {
				args, _ := json.Marshal(map[string]any{"file_path": file})
				io.WriteString(w, callReply("Checking the source.", toolCall("read-1", "read", string(args))))
			} else {
				io.WriteString(w, textReply(`{"answer":42}`))
			}
		}))
		defer provider.Close()
		a.llmSwap.Swap(llm.New(&llm.ClientConfig{Endpoint: provider.URL, Model: "fake", NoStream: true, Retries: -1}))

		var options conversation.RequestOptions
		if err := json.Unmarshal([]byte(`{"allowed_tools":["read"],"response_format":{"type":"json_schema","json_schema":{"name":"`+measuredName+`","strict":true,"schema":{"type":"object","properties":{"answer":{"type":"integer"}},"required":["answer"],"additionalProperties":false}}}}`), &options); err != nil {
			t.Fatal(err)
		}
		h := &dashboard.WSHandler{Speaker: "identity"}
		a.wireTurnHooks(h)
		server := dashboard.New("127.0.0.1", 0, h)
		if _, err := server.Start(t.TempDir()); err != nil {
			t.Fatal(err)
		}
		defer server.Shutdown(context.Background())
		conn := dialWSS(t, server.Origin())
		defer conn.Close(websocket.StatusNormalClosure, "")

		compiles, restore := llm.ObserveResponseFormatCompileForTest(measuredName)
		defer restore()

		request, _ := json.Marshal(dashboard.ClientMessage{
			Type:           "chat",
			RequestID:      "compile-once-fits",
			Message:        "read the source",
			RequestOptions: &options,
		})
		if err := conn.Write(t.Context(), websocket.MessageText, request); err != nil {
			t.Fatal(err)
		}
		got := readUntil(t, conn, func(m *dashboard.ServerMessage) bool {
			return m.Type == "error" || m.Type == "response" && m.Done && m.Role == "identity"
		})
		gotCompiles := compiles()
		t.Logf("name=%s compiles=%d", measuredName, gotCompiles)

		if got.Type == "error" {
			t.Fatalf("structured turn failed: %s", got.Message)
		}
		if got.RequestID != "compile-once-fits" || string(got.StructuredOutput) != `{"answer":42}` || !strings.Contains(got.Message, "Checking the source.") {
			t.Fatalf("structured turn result mismatch: %+v", got)
		}
		if calls.Load() != 2 {
			t.Fatalf("provider calls = %d, want 2", calls.Load())
		}
		if gotCompiles != 1 {
			t.Fatalf("conforming structured turn compiled schema %q %d times, want 1", measuredName, gotCompiles)
		}
	})

	t.Run("schema_violating_json_structured_turn_3_to_1_name_isolated", func(t *testing.T) {
		const measuredName = "measured_answer_schema_violation"
		a, _ := dispatchApp(t)
		defer stopApp(t, a)
		var calls atomic.Int32
		provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("Content-Type", "application/json")

			io.WriteString(w, textReply(`{"answer":"forty-two"}`))
		}))
		defer provider.Close()
		a.llmSwap.Swap(llm.New(&llm.ClientConfig{Endpoint: provider.URL, Model: "fake", NoStream: true, Retries: -1}))

		var options conversation.RequestOptions
		if err := json.Unmarshal([]byte(`{"allowed_tools":["read"],"response_format":{"type":"json_schema","json_schema":{"name":"`+measuredName+`","strict":true,"schema":{"type":"object","properties":{"answer":{"type":"integer"}},"required":["answer"],"additionalProperties":false}}}}`), &options); err != nil {
			t.Fatal(err)
		}
		h := &dashboard.WSHandler{Speaker: "identity"}
		a.wireTurnHooks(h)
		server := dashboard.New("127.0.0.1", 0, h)
		if _, err := server.Start(t.TempDir()); err != nil {
			t.Fatal(err)
		}
		defer server.Shutdown(context.Background())
		conn := dialWSS(t, server.Origin())
		defer conn.Close(websocket.StatusNormalClosure, "")

		compiles, restore := llm.ObserveResponseFormatCompileForTest(measuredName)
		defer restore()

		request, _ := json.Marshal(dashboard.ClientMessage{
			Type:           "chat",
			RequestID:      "compile-once-schema-violates",
			Message:        "what is the answer",
			RequestOptions: &options,
		})
		if err := conn.Write(t.Context(), websocket.MessageText, request); err != nil {
			t.Fatal(err)
		}
		words := readUntil(t, conn, func(m *dashboard.ServerMessage) bool {
			return m.Type == "error" || m.Type == "response" && m.Done && m.Role == "identity"
		})
		if words.Type != "response" || words.RequestID != "compile-once-schema-violates" || words.RequestErrorCode != "RESPONSE_FORMAT_VIOLATION" || len(words.StructuredOutput) != 0 {
			t.Fatalf("unexpected response frame: %+v", words)
		}
		failed := readUntil(t, conn, func(m *dashboard.ServerMessage) bool { return m.Type == "error" })
		gotCompiles := compiles()
		t.Logf("name=%s compiles=%d", measuredName, gotCompiles)

		if failed.RequestID != "compile-once-schema-violates" || failed.RequestErrorCode != "RESPONSE_FORMAT_VIOLATION" {
			t.Fatalf("unexpected error frame: %+v", failed)
		}
		if calls.Load() != 1 {
			t.Fatalf("provider calls = %d, want 1", calls.Load())
		}
		if gotCompiles != 1 {
			t.Fatalf("schema-violating JSON turn compiled schema %q %d times, want 1", measuredName, gotCompiles)
		}
	})

	t.Run("prose_violating_structured_turn_2_to_1_name_isolated", func(t *testing.T) {
		const measuredName = "measured_answer_prose_violation"
		a, _ := dispatchApp(t)
		defer stopApp(t, a)
		var calls atomic.Int32
		provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("Content-Type", "application/json")

			io.WriteString(w, textReply("The answer is forty-two."))
		}))
		defer provider.Close()
		a.llmSwap.Swap(llm.New(&llm.ClientConfig{Endpoint: provider.URL, Model: "fake", NoStream: true, Retries: -1}))

		var options conversation.RequestOptions
		if err := json.Unmarshal([]byte(`{"allowed_tools":["read"],"response_format":{"type":"json_schema","json_schema":{"name":"`+measuredName+`","strict":true,"schema":{"type":"object","properties":{"answer":{"type":"integer"}},"required":["answer"],"additionalProperties":false}}}}`), &options); err != nil {
			t.Fatal(err)
		}
		h := &dashboard.WSHandler{Speaker: "identity"}
		a.wireTurnHooks(h)
		server := dashboard.New("127.0.0.1", 0, h)
		if _, err := server.Start(t.TempDir()); err != nil {
			t.Fatal(err)
		}
		defer server.Shutdown(context.Background())
		conn := dialWSS(t, server.Origin())
		defer conn.Close(websocket.StatusNormalClosure, "")

		compiles, restore := llm.ObserveResponseFormatCompileForTest(measuredName)
		defer restore()

		request, _ := json.Marshal(dashboard.ClientMessage{
			Type:           "chat",
			RequestID:      "compile-once-prose-violates",
			Message:        "what is the answer",
			RequestOptions: &options,
		})
		if err := conn.Write(t.Context(), websocket.MessageText, request); err != nil {
			t.Fatal(err)
		}
		words := readUntil(t, conn, func(m *dashboard.ServerMessage) bool {
			return m.Type == "error" || m.Type == "response" && m.Done && m.Role == "identity"
		})
		if words.Type != "response" || words.RequestID != "compile-once-prose-violates" || words.RequestErrorCode != "RESPONSE_FORMAT_VIOLATION" || len(words.StructuredOutput) != 0 {
			t.Fatalf("unexpected response frame: %+v", words)
		}
		failed := readUntil(t, conn, func(m *dashboard.ServerMessage) bool { return m.Type == "error" })
		gotCompiles := compiles()
		t.Logf("name=%s compiles=%d", measuredName, gotCompiles)

		if failed.RequestID != "compile-once-prose-violates" || failed.RequestErrorCode != "RESPONSE_FORMAT_VIOLATION" {
			t.Fatalf("unexpected error frame: %+v", failed)
		}
		if calls.Load() != 1 {
			t.Fatalf("provider calls = %d, want 1", calls.Load())
		}
		if gotCompiles != 1 {
			t.Fatalf("prose-violating turn compiled schema %q %d times, want 1", measuredName, gotCompiles)
		}
	})
}

func TestAdmittedRequestOptionsKeepDisplayAndValidatorImmutableOnReturnedViewMutation(t *testing.T) {
	const name = "admitted_enum_const"
	compiles, restore := llm.ObserveResponseFormatCompileForTest(name)
	defer restore()

	allowed := []string{"read"}
	format := &llm.ResponseFormat{
		Type: "json_schema",
		JSONSchema: &llm.JSONSchemaFormat{
			Name:   name,
			Strict: true,
			Schema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"answer": map[string]any{"type": "integer"},
					"choice": map[string]any{"type": "string", "enum": []any{"alpha", "beta"}},
					"tag":    map[string]any{"const": map[string]any{"k": "pinned"}},
				},
				"required":             []any{"answer", "choice", "tag"},
				"additionalProperties": false,
			},
		},
	}
	ctx, err := conversation.WithRequestOptions(t.Context(), conversation.RequestOptions{
		AllowedTools:   &allowed,
		ResponseFormat: format,
	})
	if err != nil {
		t.Fatalf("WithRequestOptions: %v", err)
	}
	beforeNote, err := conversation.LimitsNote(ctx, nil)
	if err != nil {
		t.Fatalf("LimitsNote before mutation: %v", err)
	}

	returned, ok := conversation.RequestOptionsFromContext(ctx)
	if !ok || returned.ResponseFormat == nil || returned.AllowedTools == nil {
		t.Fatalf("RequestOptionsFromContext lost admitted options: ok=%v opts=%+v", ok, returned)
	}
	(*returned.AllowedTools)[0] = "shell"
	props := returned.ResponseFormat.JSONSchema.Schema["properties"].(map[string]any)
	props["answer"].(map[string]any)["type"] = "string"
	props["choice"].(map[string]any)["enum"].([]any)[0] = "mutated"
	props["tag"].(map[string]any)["const"].(map[string]any)["k"] = "mutated"

	afterNote, err := conversation.LimitsNote(ctx, nil)
	if err != nil {
		t.Fatalf("LimitsNote after mutation: %v", err)
	}
	if afterNote != beforeNote {
		t.Fatalf("LimitsNote changed after mutating RequestOptionsFromContext view:\nbefore: %s\nafter:  %s", beforeNote, afterNote)
	}
	if strings.Contains(afterNote, "mutated") {
		t.Fatalf("LimitsNote leaked mutated schema text: %s", afterNote)
	}
	if err := conversation.ValidateStructuredOutput(ctx, `{"answer":42,"choice":"alpha","tag":{"k":"pinned"}}`); err != nil {
		t.Fatalf("admitted conforming output refused after view mutation: %v", err)
	}
	if err := conversation.ValidateStructuredOutput(ctx, `{"answer":"42","choice":"mutated","tag":{"k":"mutated"}}`); err == nil {
		t.Fatal("mutated output accepted after view mutation")
	}
	if err := conversation.ValidateStructuredOutput(ctx, `{"answer":42,"choice":"mutated","tag":{"k":"pinned"}}`); err == nil {
		t.Fatal("mutated enum accepted after view mutation")
	}
	if err := conversation.ValidateStructuredOutput(ctx, `{"answer":42,"choice":"alpha","tag":{"k":"mutated"}}`); err == nil {
		t.Fatal("mutated object const accepted after view mutation")
	}
	if got := compiles(); got != 1 {
		t.Fatalf("admission + LimitsNote + 4 validations compiled schema %q %d times, want 1", name, got)
	}
	if err := conversation.ValidateStructuredOutput(t.Context(), "plain unconstrained text"); err != nil {
		t.Fatalf("unconstrained context returned %v, want nil", err)
	}
}
