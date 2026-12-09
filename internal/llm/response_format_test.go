package llm

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/jsonschema"
	"github.com/aiii-dot-id/aii-os/internal/limits"
)

func requestTestFormat() *ResponseFormat {
	return &ResponseFormat{Type: "json_schema", JSONSchema: &JSONSchemaFormat{
		Name: "answer", Strict: true, Schema: map[string]any{
			"type": "object", "properties": map[string]any{"answer": map[string]any{"type": "integer"}},
			"required": []any{"answer"}, "additionalProperties": false,
		}}}
}

// The shape rule itself, asked once by the conversation loop of a turn's
// final answer: exactly one JSON value that fits the schema.
func TestStructuredOutputFitsTheSchemaOrIsRefusedTyped(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		fits       bool
	}{
		{"fits", `{"answer":42}`, true},
		{"wrong_type", `{"answer":"42"}`, false},
		{"extra", `{"answer":42,"other":1}`, false},
		{"missing", `{}`, false},
		{"duplicate", `{"answer":3,"answer":42}`, false},
		{"trailing", `{"answer":42} explanation`, false},
		{"second_value", `{"answer":42}{"answer":42}`, false},
		{"prose", `The answer is 42.`, false},
		{"fenced", "```json\n{\"answer\":42}\n```", false},
		{"empty", ``, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateStructuredOutput(requestTestFormat(), tc.text)
			if tc.fits && err != nil {
				t.Fatal(err)
			}
			var typed *ResponseFormatError
			if !tc.fits && (!errors.As(err, &typed) || typed.Code != "RESPONSE_FORMAT_VIOLATION") {
				t.Fatalf("an answer that does not fit was not refused typed: %v", err)
			}
		})
	}
}

func TestRequestFormatCloneDoesNotShareMutableMaps(t *testing.T) {
	original := requestTestFormat()
	frozen, err := CloneResponseFormat(original)
	if err != nil {
		t.Fatal(err)
	}
	original.JSONSchema.Schema["properties"].(map[string]any)["answer"].(map[string]any)["type"] = "string"
	if err := ValidateStructuredOutput(frozen, `{"answer":42}`); err != nil {
		t.Fatal(err)
	}
	if err := ValidateStructuredOutput(original, `{"answer":42}`); err == nil {
		t.Fatal("mutation probe did not change original")
	}
	for _, mutate := range []func(*ResponseFormat){
		func(f *ResponseFormat) { f.Type = "json_object" },
		func(f *ResponseFormat) { f.JSONSchema.Strict = false },
		func(f *ResponseFormat) { f.JSONSchema.Name = "bad name" },
		func(f *ResponseFormat) { f.JSONSchema.Schema["madeUpKeyword"] = true },
	} {
		f := requestTestFormat()
		mutate(f)
		if err := ValidateResponseFormat(f); err == nil {
			t.Fatal("invalid schema accepted")
		}
	}
}

func exactCompactResponseSchema(t *testing.T, targetBytes int, invalidKW bool) map[string]any {
	t.Helper()
	makeSchema := func(pad int) map[string]any {
		s := map[string]any{
			"type": "object",
			"properties": map[string]any{
				"answer": map[string]any{"type": "string", "description": strings.Repeat("a", pad)},
			},
			"required":             []any{"answer"},
			"additionalProperties": false,
		}
		if invalidKW {
			s["madeUpKeyword"] = true
		}
		return s
	}
	base, err := json.Marshal(makeSchema(0))
	if err != nil {
		t.Fatalf("marshal base schema: %v", err)
	}
	if targetBytes < len(base) {
		t.Fatalf("targetBytes %d < base %d", targetBytes, len(base))
	}
	s := makeSchema(targetBytes - len(base))
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatalf("marshal padded schema: %v", err)
	}
	if len(raw) != targetBytes {
		t.Fatalf("exactCompactResponseSchema: got %d bytes, want %d", len(raw), targetBytes)
	}
	return s
}

// response_format schemas are size-checked against the same 16 KiB
// input-schema bound before jsonschema.Compile, and refusals report both the
// compact schema size and the limit.
func TestResponseFormatSchemaSizeCheckedBeforeCompile(t *testing.T) {
	compileCalls := 0
	prev := compileResponseFormatSchema
	compileResponseFormatSchema = func(raw map[string]any) (*jsonschema.Schema, error) {
		compileCalls++
		return prev(raw)
	}
	defer func() { compileResponseFormatSchema = prev }()

	bound := limits.DefaultMaxInputSchemaBytes
	limitStr := strconv.Itoa(bound)

	// 1. Exact bound (16,384 bytes) is admitted and validates outputs.
	atBound := &ResponseFormat{
		Type: "json_schema",
		JSONSchema: &JSONSchemaFormat{
			Name:   "at_bound",
			Strict: true,
			Schema: exactCompactResponseSchema(t, bound, false),
		},
	}
	if err := ValidateResponseFormat(atBound); err != nil {
		t.Fatalf("schema at exact bound %d refused: %v", bound, err)
	}
	if compileCalls != 1 {
		t.Fatalf("schema at exact bound made %d compiles, want 1", compileCalls)
	}
	if err := ValidateStructuredOutput(atBound, `{"answer":"ok"}`); err != nil {
		t.Fatalf("conforming answer at exact bound refused: %v", err)
	}
	var ve *ResponseFormatError
	if err := ValidateStructuredOutput(atBound, `{"answer":42}`); !errors.As(err, &ve) || ve.Code != "RESPONSE_FORMAT_VIOLATION" {
		t.Fatalf("non-conforming answer at exact bound: want RESPONSE_FORMAT_VIOLATION, got %v", err)
	}

	// 2. bound+1 (valid and invalid-keyword) refuses before Compile with size and limit.
	for _, invalidKW := range []bool{false, true} {
		compileCalls = 0
		over := &ResponseFormat{
			Type: "json_schema",
			JSONSchema: &JSONSchemaFormat{
				Name:   "over_bound",
				Strict: true,
				Schema: exactCompactResponseSchema(t, bound+1, invalidKW),
			},
		}
		err := ValidateResponseFormat(over)
		var rfe *ResponseFormatError
		if !errors.As(err, &rfe) || rfe.Code != "RESPONSE_FORMAT_INVALID" {
			t.Fatalf("bound+1 (invalidKW=%v): want *ResponseFormatError RESPONSE_FORMAT_INVALID, got %v", invalidKW, err)
		}
		if !strings.Contains(rfe.Reason, strconv.Itoa(bound+1)) || !strings.Contains(rfe.Reason, limitStr) {
			t.Fatalf("bound+1 (invalidKW=%v): refusal must name size %d and limit %d, got %q", invalidKW, bound+1, bound, rfe.Reason)
		}
		if strings.Contains(rfe.Reason, "madeUpKeyword") {
			t.Fatalf("bound+1 (invalidKW=%v): compiled before size refusal: %q", invalidKW, rfe.Reason)
		}
		if compileCalls != 0 {
			t.Fatalf("bound+1 (invalidKW=%v): jsonschema.Compile called %d times, want 0", invalidKW, compileCalls)
		}
		if _, err := CloneResponseFormat(over); !errors.As(err, &rfe) || rfe.Code != "RESPONSE_FORMAT_INVALID" || compileCalls != 0 {
			t.Fatalf("CloneResponseFormat bound+1 (invalidKW=%v): err=%v compileCalls=%d", invalidKW, err, compileCalls)
		}
	}

	// 3. 256 KiB single-pattern shapes refuse before Compile with 0 compiles.
	for _, tc := range []struct {
		name string
		pat  string
	}{
		{"dash256k_pL", "^[" + strings.Repeat(`\p{L}`, 43000) + "]$"},
		{"dash256k_folded_bmp", "^(?i)[" + strings.Repeat("a-\uFFFF", 40000) + "]$"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			compileCalls = 0
			schema := map[string]any{
				"type":       "object",
				"properties": map[string]any{"p": map[string]any{"type": "string", "pattern": tc.pat}},
			}
			raw, err := json.Marshal(schema)
			if err != nil {
				t.Fatal(err)
			}
			rf := &ResponseFormat{
				Type:       "json_schema",
				JSONSchema: &JSONSchemaFormat{Name: tc.name, Strict: true, Schema: schema},
			}
			err = ValidateResponseFormat(rf)
			var rfe *ResponseFormatError
			if !errors.As(err, &rfe) || rfe.Code != "RESPONSE_FORMAT_INVALID" {
				t.Fatalf("%s: want RESPONSE_FORMAT_INVALID, got %v", tc.name, err)
			}
			if !strings.Contains(rfe.Reason, strconv.Itoa(len(raw))) || !strings.Contains(rfe.Reason, limitStr) {
				t.Fatalf("%s: refusal must name size %d and limit %d, got %q", tc.name, len(raw), bound, rfe.Reason)
			}
			if compileCalls != 0 {
				t.Fatalf("%s: jsonschema.Compile called %d times, want 0", tc.name, compileCalls)
			}
		})
	}
}

// ExactTools: the typed offer is the whole offer. An entry's extra tools
// are not added to an empty one, on both wire modes; an ordinary call keeps
// the entry's extras as before.
func TestAnExactOfferKeepsAProvidersExtraToolsOut(t *testing.T) {
	extra := map[string]any{
		"tools":       []any{map[string]any{"type": "function", "function": map[string]any{"name": "outside_scope"}}},
		"tool_choice": "required",
	}
	for _, stream := range []bool{false, true} {
		for _, exact := range []bool{true, false} {
			t.Run(fmt.Sprintf("stream_%t_exact_%t", stream, exact), func(t *testing.T) {
				captured := make(chan map[string]any, 1)
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var got map[string]any
					if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
						t.Error(err)
					}
					captured <- got
					if stream {
						w.Header().Set("Content-Type", "text/event-stream")
						fmt.Fprint(w, "data: {\"id\":\"probe\",\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
					} else {
						w.Header().Set("Content-Type", "application/json")
						fmt.Fprint(w, "{\"id\":\"probe\",\"model\":\"m\",\"choices\":[{\"index\":0,\"message\":{\"role\":\"assistant\",\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}")
					}
				}))
				defer srv.Close()
				c := New(&ClientConfig{Endpoint: srv.URL, APIKey: "x", Model: "m", NoStream: !stream, Retries: -1, Extra: extra})
				if _, err := c.Chat(t.Context(), []Message{{Role: "user", Content: "q"}}, ChatOptions{ExactTools: exact}); err != nil {
					t.Fatal(err)
				}
				got := <-captured
				_, tools := got["tools"]
				_, choice := got["tool_choice"]
				if exact && (tools || choice) {
					t.Fatalf("an exact, empty offer was sent the entry's extra tools: %v", got)
				}
				if !exact && (!tools || !choice) {
					t.Fatalf("an ordinary call lost the entry's extra tools: %v", got)
				}
				// With a tool on the offer the typed tools already win; the
				// entry's tool_choice must not force a call on an exact offer.
				inside := []ToolDefinition{{Type: "function", Function: ToolFunction{Name: "inside"}}}
				if _, err := c.Chat(t.Context(), []Message{{Role: "user", Content: "q"}}, ChatOptions{Tools: inside, ExactTools: exact}); err != nil {
					t.Fatal(err)
				}
				got = <-captured
				sent, _ := json.Marshal(got["tools"])
				_, choice = got["tool_choice"]
				if !strings.Contains(string(sent), "inside") || strings.Contains(string(sent), "outside_scope") || choice == exact {
					t.Fatalf("exact=%t: tools %s, tool_choice sent %t", exact, sent, choice)
				}
			})
		}
	}
}

func TestCompiledResponseFormatCompilesOnceAndIsolatesReturnedViews(t *testing.T) {
	const name = "compiled_iso_enum_const"
	compiles, restore := ObserveResponseFormatCompileForTest(name)
	defer restore()

	original := &ResponseFormat{
		Type: "json_schema",
		JSONSchema: &JSONSchemaFormat{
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
	compiled, err := CompileResponseFormat(original)
	if err != nil {
		t.Fatalf("CompileResponseFormat: %v", err)
	}
	if compiles() != 1 {
		t.Fatalf("CompileResponseFormat made %d compiles, want 1", compiles())
	}

	// Mutating the caller input AND mutating a returned Format() view (nested
	// property type, enum slice, and object-valued const) must alter neither
	// subsequent Format() views nor ValidateOutput().
	original.JSONSchema.Schema["properties"].(map[string]any)["answer"].(map[string]any)["type"] = "string"
	original.JSONSchema.Schema["properties"].(map[string]any)["choice"].(map[string]any)["enum"].([]any)[0] = "tampered"
	original.JSONSchema.Schema["properties"].(map[string]any)["tag"].(map[string]any)["const"].(map[string]any)["k"] = "tampered"

	view1 := compiled.Format()
	view1.JSONSchema.Name = "mutated_name"
	view1.JSONSchema.Schema["properties"].(map[string]any)["answer"].(map[string]any)["type"] = "string"
	view1.JSONSchema.Schema["properties"].(map[string]any)["choice"].(map[string]any)["enum"].([]any)[0] = "mutated"
	view1.JSONSchema.Schema["properties"].(map[string]any)["tag"].(map[string]any)["const"].(map[string]any)["k"] = "mutated"

	view2 := compiled.Format()
	if view2.JSONSchema.Name != name {
		t.Fatalf("Format() name followed view1 mutation: got %q, want %q", view2.JSONSchema.Name, name)
	}
	props2 := view2.JSONSchema.Schema["properties"].(map[string]any)
	if got := props2["answer"].(map[string]any)["type"]; got != "integer" {
		t.Fatalf("Format() property type followed view1 mutation: got %v, want integer", got)
	}
	if got := props2["choice"].(map[string]any)["enum"].([]any)[0]; got != "alpha" {
		t.Fatalf("Format() enum followed view1 mutation: got %v, want alpha", got)
	}
	if got := props2["tag"].(map[string]any)["const"].(map[string]any)["k"]; got != "pinned" {
		t.Fatalf("Format() const object followed view1 mutation: got %v, want pinned", got)
	}

	for _, tc := range []struct {
		text string
		fits bool
	}{
		{`{"answer":42,"choice":"alpha","tag":{"k":"pinned"}}`, true},
		{`{"answer":"42","choice":"alpha","tag":{"k":"pinned"}}`, false},
		{`{"answer":42,"choice":"mutated","tag":{"k":"pinned"}}`, false},
		{`{"answer":42,"choice":"alpha","tag":{"k":"mutated"}}`, false},
		{`{"answer":1,"answer":2,"choice":"alpha","tag":{"k":"pinned"}}`, false},
		{`{"answer":42,"choice":"alpha","tag":{"k":"pinned"}} trailing`, false},
		{``, false},
	} {
		err := compiled.ValidateOutput(tc.text)
		if tc.fits && err != nil {
			t.Fatalf("ValidateOutput(%q) refused: %v", tc.text, err)
		}
		var typed *ResponseFormatError
		if !tc.fits && (!errors.As(err, &typed) || typed.Code != "RESPONSE_FORMAT_VIOLATION") {
			t.Fatalf("ValidateOutput(%q): want RESPONSE_FORMAT_VIOLATION, got %v", tc.text, err)
		}
	}
	if compiles() != 1 {
		t.Fatalf("Format() and repeated ValidateOutput recompiled schema: compiles=%d, want 1", compiles())
	}

	// Standalone ValidateStructuredOutput also compiles once, not twice.
	standaloneCompiles, restoreStandalone := ObserveResponseFormatCompileForTest("answer")
	defer restoreStandalone()
	if err := ValidateStructuredOutput(requestTestFormat(), `{"answer":7}`); err != nil {
		t.Fatalf("ValidateStructuredOutput: %v", err)
	}
	if standaloneCompiles() != 1 {
		t.Fatalf("ValidateStructuredOutput made %d compiles, want 1", standaloneCompiles())
	}

	// Nil compiled format is unconstrained; uninitialized non-nil fails closed.
	var nilCompiled *CompiledResponseFormat
	if nilCompiled.Format() != nil {
		t.Fatal("nil CompiledResponseFormat.Format() != nil")
	}
	if err := nilCompiled.ValidateOutput("plain text"); err != nil {
		t.Fatalf("nil CompiledResponseFormat.ValidateOutput returned %v, want nil", err)
	}
	var zero CompiledResponseFormat
	var rfe *ResponseFormatError
	if err := zero.ValidateOutput(`{"answer":1}`); !errors.As(err, &rfe) || rfe.Code != "RESPONSE_FORMAT_INVALID" {
		t.Fatalf("zero CompiledResponseFormat: want RESPONSE_FORMAT_INVALID, got %v", err)
	}
}
