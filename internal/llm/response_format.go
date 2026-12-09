package llm

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sync"
	"sync/atomic"

	"github.com/aiii-dot-id/aii-os/internal/canonicaljson"
	"github.com/aiii-dot-id/aii-os/internal/jsonschema"
	"github.com/aiii-dot-id/aii-os/internal/limits"
)

var responseFormatName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

var compileResponseFormatSchema = jsonschema.Compile

type compileObserver struct {
	mu   sync.RWMutex
	next uint64
	fns  map[uint64]func(name string)
}

func (o *compileObserver) notify(name string) {
	o.mu.RLock()
	if len(o.fns) == 0 {
		o.mu.RUnlock()
		return
	}
	fns := make([]func(string), 0, len(o.fns))
	for _, fn := range o.fns {
		fns = append(fns, fn)
	}
	o.mu.RUnlock()
	for _, fn := range fns {
		fn(name)
	}
}

var responseFormatCompileObs compileObserver

func compileTrackedResponseFormatSchema(name string, schema map[string]any) (*jsonschema.Schema, error) {
	responseFormatCompileObs.notify(name)
	return compileResponseFormatSchema(schema)
}

func ObserveResponseFormatCompileForTest(name string) (count func() int64, restore func()) {
	var n atomic.Int64
	responseFormatCompileObs.mu.Lock()
	responseFormatCompileObs.next++
	id := responseFormatCompileObs.next
	if responseFormatCompileObs.fns == nil {
		responseFormatCompileObs.fns = make(map[uint64]func(string))
	}
	responseFormatCompileObs.fns[id] = func(got string) {
		if name == "" || got == name {
			n.Add(1)
		}
	}
	responseFormatCompileObs.mu.Unlock()
	var once sync.Once
	return n.Load, func() {
		once.Do(func() {
			responseFormatCompileObs.mu.Lock()
			delete(responseFormatCompileObs.fns, id)
			responseFormatCompileObs.mu.Unlock()
		})
	}
}

type ResponseFormatError struct {
	Code   string
	Reason string
}

func (e *ResponseFormatError) Error() string { return e.Code + ": " + e.Reason }
func formatError(code, reason string) error  { return &ResponseFormatError{Code: code, Reason: reason} }

type CompiledResponseFormat struct {
	typ     string
	name    string
	strict  bool
	encoded []byte
	schema  *jsonschema.Schema
}

func (c *CompiledResponseFormat) Format() *ResponseFormat {
	if c == nil || len(c.encoded) == 0 {
		return nil
	}
	var schema map[string]any
	if err := canonicaljson.DecodeStrict(c.encoded, &schema); err != nil {
		return nil
	}
	return &ResponseFormat{
		Type: c.typ,
		JSONSchema: &JSONSchemaFormat{
			Name:   c.name,
			Strict: c.strict,
			Schema: schema,
		},
	}
}

func (c *CompiledResponseFormat) ValidateOutput(text string) error {
	if c == nil {
		return nil
	}
	if c.schema == nil {
		return formatError("RESPONSE_FORMAT_INVALID", "uncompiled response format")
	}
	var value any
	if err := canonicaljson.DecodeStrict([]byte(text), &value); err != nil {
		return formatError("RESPONSE_FORMAT_VIOLATION", err.Error())
	}
	if err := c.schema.Validate(value); err != nil {
		return formatError("RESPONSE_FORMAT_VIOLATION", err.Error())
	}
	return nil
}

func CompileResponseFormat(format *ResponseFormat) (*CompiledResponseFormat, error) {
	if format == nil {
		return nil, nil
	}
	if format.Type != "json_schema" || format.JSONSchema == nil {
		return nil, formatError("RESPONSE_FORMAT_INVALID", "requires json_schema")
	}
	js := format.JSONSchema
	if !responseFormatName.MatchString(js.Name) {
		return nil, formatError("RESPONSE_FORMAT_INVALID", "name must contain 1..64 ASCII letters, digits, underscores or hyphens")
	}
	if !js.Strict {
		return nil, formatError("RESPONSE_FORMAT_INVALID", "strict must be true")
	}
	if js.Schema == nil {
		return nil, formatError("RESPONSE_FORMAT_INVALID", "schema is required")
	}
	encoded, err := json.Marshal(js.Schema)
	if err != nil {
		return nil, formatError("RESPONSE_FORMAT_INVALID", err.Error())
	}

	if len(encoded) > limits.DefaultMaxInputSchemaBytes {
		return nil, formatError("RESPONSE_FORMAT_INVALID", fmt.Sprintf("schema is %d bytes as compact JSON; limit is %d bytes", len(encoded), limits.DefaultMaxInputSchemaBytes))
	}
	var schema map[string]any
	if err := canonicaljson.DecodeStrict(encoded, &schema); err != nil {
		return nil, formatError("RESPONSE_FORMAT_INVALID", err.Error())
	}
	compiled, err := compileTrackedResponseFormatSchema(js.Name, schema)
	if err != nil {
		return nil, formatError("RESPONSE_FORMAT_INVALID", err.Error())
	}
	if compiled == nil {
		return nil, formatError("RESPONSE_FORMAT_INVALID", "schema compiler returned nil")
	}
	frozenBytes := append([]byte(nil), encoded...)
	return &CompiledResponseFormat{
		typ:     format.Type,
		name:    js.Name,
		strict:  js.Strict,
		encoded: frozenBytes,
		schema:  compiled,
	}, nil
}

func ValidateResponseFormat(format *ResponseFormat) error {
	_, err := CompileResponseFormat(format)
	return err
}

func CloneResponseFormat(format *ResponseFormat) (*ResponseFormat, error) {
	compiled, err := CompileResponseFormat(format)
	if err != nil || compiled == nil {
		return nil, err
	}
	return compiled.Format(), nil
}

func ValidateStructuredOutput(format *ResponseFormat, text string) error {
	compiled, err := CompileResponseFormat(format)
	if err != nil || compiled == nil {
		return err
	}
	return compiled.ValidateOutput(text)
}
