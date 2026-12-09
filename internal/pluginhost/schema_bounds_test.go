package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/broker"
	"github.com/aiii-dot-id/aii-os/internal/jsonschema"
)

func exactCompactSchema(t *testing.T, targetBytes int, includeInvalidKeyword bool) (map[string]any, []byte) {
	t.Helper()
	makeObj := func(pad int) map[string]any {
		prop := map[string]any{
			"type": "string",
			"enum": []any{strings.Repeat("x", pad)},
		}
		if includeInvalidKeyword {
			prop["$ref"] = "#/$defs/x"
		}
		return map[string]any{
			"type":       "object",
			"properties": map[string]any{"id": prop},
		}
	}
	base, err := json.Marshal(makeObj(0))
	if err != nil {
		t.Fatalf("marshal base schema: %v", err)
	}
	pad := targetBytes - len(base)
	if pad < 0 {
		t.Fatalf("targetBytes %d smaller than base schema %d", targetBytes, len(base))
	}
	schema := makeObj(pad)
	raw, err := json.Marshal(schema)
	if err != nil {
		t.Fatalf("marshal padded schema: %v", err)
	}
	if len(raw) != targetBytes {
		t.Fatalf("exactCompactSchema: got %d bytes, want %d", len(raw), targetBytes)
	}
	return schema, raw
}

func TestInputSchemaOneByteOverBoundRefusesBeforeCompile(t *testing.T) {
	st := newBrokerStore(t)
	h, err := broker.New(broker.Config{Store: st})
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name      string
		optBound  int
		wantBound int
	}{
		{"default_16k", 0, DefaultMaxInputSchemaBytes},
		{"custom_512", 512, 512},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var opts *Options
			if tc.optBound > 0 {
				opts = &Options{MaxInputSchemaBytes: tc.optBound}
			}

			_, atBoundRaw := exactCompactSchema(t, tc.wantBound, false)
			compileCalls := 0
			prevCompile := compileJSONSchema
			compileJSONSchema = func(raw map[string]any) (*jsonschema.Schema, error) {
				compileCalls++
				return prevCompile(raw)
			}
			defer func() { compileJSONSchema = prevCompile }()

			ap, err := Activate(context.Background(), contractPkg(t, "org.example.fit", []byte(`[{"id":"ping","input":"schemas/in.json"}]`), atBoundRaw, nil), newRegistry(t), opts)
			if err != nil {
				t.Fatalf("Activate at exact bound %d failed: %v", tc.wantBound, err)
			}
			_ = ap.Deactivate(context.Background())
			if compileCalls != 1 {
				t.Fatalf("Activate at exact bound %d: compileCalls = %d, want 1", tc.wantBound, compileCalls)
			}

			for _, invalidKW := range []bool{false, true} {
				_, overRaw := exactCompactSchema(t, tc.wantBound+1, invalidKW)
				compileCalls = 0
				_, err = Activate(context.Background(), contractPkg(t, "org.example.over", []byte(`[{"id":"ping","input":"schemas/in.json"}]`), overRaw, nil), newRegistry(t), opts)
				var size *SchemaSizeError
				var ce *jsonschema.CompileError
				if !errors.As(err, &size) || size.Bytes != tc.wantBound+1 || size.Max != tc.wantBound {
					t.Fatalf("Activate at bound+1 (invalidKW=%v): want *SchemaSizeError{%d/%d}, got %v", invalidKW, tc.wantBound+1, tc.wantBound, err)
				}
				if errors.As(err, &ce) {
					t.Fatalf("Activate at bound+1 (invalidKW=%v): returned *CompileError instead of size refusal: %v", invalidKW, err)
				}
				if compileCalls != 0 {
					t.Fatalf("Activate at bound+1 (invalidKW=%v): jsonschema.Compile called %d times, want 0", invalidKW, compileCalls)
				}
			}

			pubPkg := effectsPkg(t, "org.example.mcp", []byte(`[{"id":"roundtrip","summary":"Refresh","effects":"write.local","capabilities":["tools.publish"]}]`), responderGuest(), []string{"tools.publish"})
			h.ReplacePolicy(map[string]broker.Grant{"org.example.mcp": bindUnsignedTestGrant(t, pubPkg, broker.Grant{Tools: true})}, nil)
			pubOpts := &Options{Broker: h, MaxInputSchemaBytes: tc.optBound}
			pub, err := Activate(context.Background(), pubPkg, newRegistry(t), pubOpts)
			if err != nil {
				t.Fatalf("Activate publisher: %v", err)
			}
			defer func() { _ = pub.Deactivate(context.Background()) }()

			atBoundMap, _ := exactCompactSchema(t, tc.wantBound, false)
			compileCalls = 0
			if _, err := pub.PublishTool(broker.PublishedTool{
				Name:    "server.fit",
				Summary: "Fits exactly",
				Effects: "read.internal",
				Input:   atBoundMap,
			}); err != nil {
				t.Fatalf("PublishTool at exact bound %d failed: %v", tc.wantBound, err)
			}
			if compileCalls != 1 {
				t.Fatalf("PublishTool at exact bound %d: compileCalls = %d, want 1", tc.wantBound, compileCalls)
			}

			for _, invalidKW := range []bool{false, true} {
				overMap, _ := exactCompactSchema(t, tc.wantBound+1, invalidKW)
				compileCalls = 0
				_, err = pub.PublishTool(broker.PublishedTool{
					Name:    "server.over",
					Summary: "One byte over",
					Effects: "read.internal",
					Input:   overMap,
				})
				var size *SchemaSizeError
				var ce *jsonschema.CompileError
				if !errors.As(err, &size) || size.Bytes != tc.wantBound+1 || size.Max != tc.wantBound {
					t.Fatalf("PublishTool at bound+1 (invalidKW=%v): want *SchemaSizeError{%d/%d}, got %v", invalidKW, tc.wantBound+1, tc.wantBound, err)
				}
				if errors.As(err, &ce) {
					t.Fatalf("PublishTool at bound+1 (invalidKW=%v): returned *CompileError instead of size refusal: %v", invalidKW, err)
				}
				if compileCalls != 0 {
					t.Fatalf("PublishTool at bound+1 (invalidKW=%v): jsonschema.Compile called %d times, want 0", invalidKW, compileCalls)
				}
			}
		})
	}
}

func exactCompactOutputSchema(t *testing.T, targetBytes int, echoedType string) []byte {
	t.Helper()
	makeObj := func(pad int) map[string]any {
		return map[string]any{
			"type":     "object",
			"required": []string{"echoed"},
			"properties": map[string]any{
				"echoed": map[string]any{"type": echoedType},
				"pad":    map[string]any{"type": "string", "enum": []any{strings.Repeat("x", pad)}},
			},
		}
	}
	base, err := json.Marshal(makeObj(0))
	if err != nil {
		t.Fatalf("marshal base output schema: %v", err)
	}
	pad := targetBytes - len(base)
	if pad < 0 {
		t.Fatalf("targetBytes %d smaller than base output schema %d", targetBytes, len(base))
	}
	raw, err := json.Marshal(makeObj(pad))
	if err != nil {
		t.Fatalf("marshal padded output schema: %v", err)
	}
	if len(raw) != targetBytes {
		t.Fatalf("exactCompactOutputSchema: got %d bytes, want %d", len(raw), targetBytes)
	}
	return raw
}

func TestOutputSchemaOver16KiBStillLoads(t *testing.T) {

	t.Run("enforces_violation", func(t *testing.T) {
		outRaw := exactCompactOutputSchema(t, 19678, "string")
		reg := newRegistry(t)
		ap, err := Activate(
			context.Background(),
			contractPkg(t, "org.example.bigout", []byte(`[{"id":"ping","output":"schemas/out.json"}]`), nil, outRaw),
			reg,
			nil,
		)
		if err != nil {
			t.Fatalf("output schema of 19,678 bytes must not be refused by 16 KiB input bound: %v", err)
		}
		defer func() { _ = ap.Deactivate(context.Background()) }()

		res, err := reg.Execute(context.Background(), ap.ToolNames[0], map[string]any{})
		if err != nil || res.ReasonCode != ReasonResultRefused || !strings.Contains(res.Error, "result refused") || !strings.Contains(res.Error, "$.echoed") {
			t.Fatalf("19,678-byte output contract must refuse boolean echoed with %s naming $.echoed: err=%v res=%+v", ReasonResultRefused, err, res)
		}
		if res.Output != "" {
			t.Fatalf("a refused result must return empty Output, got %q", res.Output)
		}
	})

	t.Run("accepts_conforming", func(t *testing.T) {
		outRaw := exactCompactOutputSchema(t, 19678, "boolean")
		reg := newRegistry(t)
		ap, err := Activate(
			context.Background(),
			contractPkg(t, "org.example.bigoutok", []byte(`[{"id":"ping","output":"schemas/out.json"}]`), nil, outRaw),
			reg,
			nil,
		)
		if err != nil {
			t.Fatalf("output schema of 19,678 bytes must not be refused by 16 KiB input bound: %v", err)
		}
		defer func() { _ = ap.Deactivate(context.Background()) }()

		res, err := reg.Execute(context.Background(), ap.ToolNames[0], map[string]any{})
		if err != nil || res.Error != "" {
			t.Fatalf("conforming result must pass 19,678-byte output contract: err=%v res=%+v", err, res)
		}
		var got map[string]any
		if err := json.Unmarshal([]byte(res.Output), &got); err != nil {
			t.Fatalf("decode conforming output %q: %v", res.Output, err)
		}
		if echoed, ok := got["echoed"].(bool); !ok || !echoed {
			t.Fatalf("conforming output must decode top-level echoed=true, got %#v (raw %q)", got, res.Output)
		}
	})
}

func TestPackageWithVoice574BytePatternActivates(t *testing.T) {
	const voiceDisplayLabelPattern = "^[^\\x00-\\x1f\\x7f-\\x9f\\xad\u0600-\u0605\u061c\u06dd\u070f\u0890-\u0891\u08e2\u180e\u200b-\u200f\u2028-\u202e\u2060-\u2064\u2066-\u206f\ufeff\ufff9-\ufffb\U000110bd\U000110cd\U00013430-\U0001343f\U0001bca0-\U0001bca3\U0001d173-\U0001d17a\U000e0001\U000e0020-\U000e007f]*(?:[^\\x00-\\x20\\x7f-\\xa0\\xad\u0600-\u0605\u061c\u06dd\u070f\u0890-\u0891\u08e2\u1680\u180e\u2000-\u200f\u2028-\u202f\u205f-\u2064\u2066-\u206f\u3000\ufeff\ufff9-\ufffb\U000110bd\U000110cd\U00013430-\U0001343f\U0001bca0-\U0001bca3\U0001d173-\U0001d17a\U000e0001\U000e0020-\U000e007f](?:[\u200c\u200d][^\\x00-\\x20\\x7f-\\xa0\\xad\u0600-\u0605\u061c\u06dd\u070f\u0890-\u0891\u08e2\u1680\u180e\u2000-\u200f\u2028-\u202f\u205f-\u2064\u2066-\u206f\u3000\ufeff\ufff9-\ufffb\U000110bd\U000110cd\U00013430-\U0001343f\U0001bca0-\U0001bca3\U0001d173-\U0001d17a\U000e0001\U000e0020-\U000e007f])+[^\\x00-\\x1f\\x7f-\\x9f\\xad\u0600-\u0605\u061c\u06dd\u070f\u0890-\u0891\u08e2\u180e\u200b-\u200f\u2028-\u202e\u2060-\u2064\u2066-\u206f\ufeff\ufff9-\ufffb\U000110bd\U000110cd\U00013430-\U0001343f\U0001bca0-\U0001bca3\U0001d173-\U0001d17a\U000e0001\U000e0020-\U000e007f]*)*$"
	if len(voiceDisplayLabelPattern) != 574 {
		t.Fatalf("precondition: pattern bytes = %d, want 574", len(voiceDisplayLabelPattern))
	}
	inRaw, err := json.Marshal(map[string]any{
		"type":     "object",
		"required": []string{"display_label"},
		"properties": map[string]any{
			"display_label": map[string]any{
				"type":    "string",
				"pattern": voiceDisplayLabelPattern,
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	reg := newRegistry(t)
	ap, err := Activate(
		context.Background(),
		contractPkg(t, "org.example.voicepat", []byte(`[{"id":"ping","input":"schemas/in.json"}]`), inRaw, nil),
		reg,
		nil,
	)
	if err != nil {
		t.Fatalf("package with 574-byte voice pattern must activate: %v", err)
	}
	defer func() { _ = ap.Deactivate(context.Background()) }()

	if res, err := reg.Execute(context.Background(), ap.ToolNames[0], map[string]any{"display_label": "Alice"}); err != nil || res.Error != "" {
		t.Fatalf("valid display_label rejected: res=%+v err=%v", res, err)
	}
	if res, err := reg.Execute(context.Background(), ap.ToolNames[0], map[string]any{"display_label": "bad\u200blabel"}); err != nil || !strings.Contains(res.Error, "arguments refused before the call") {
		t.Fatalf("invalid display_label must be refused before call: res=%+v err=%v", res, err)
	}
}

func TestPublishToolChecksDuplicateAndCapacityBeforeCompile(t *testing.T) {
	st := newBrokerStore(t)
	pubPkg := effectsPkg(t, "org.example.mcp", []byte(`[{"id":"roundtrip","summary":"Refresh","effects":"write.local","capabilities":["tools.publish"]}]`), responderGuest(), []string{"tools.publish"})
	h, err := broker.New(broker.Config{Store: st, Grants: map[string]broker.Grant{"org.example.mcp": bindUnsignedTestGrant(t, pubPkg, broker.Grant{Tools: true})}})
	if err != nil {
		t.Fatal(err)
	}
	pub, err := Activate(
		context.Background(),
		pubPkg,
		newRegistry(t),
		&Options{Broker: h},
	)
	if err != nil {
		t.Fatalf("Activate publisher: %v", err)
	}
	defer func() { _ = pub.Deactivate(context.Background()) }()

	compileCalls := 0
	prevCompile := compileJSONSchema
	compileJSONSchema = func(raw map[string]any) (*jsonschema.Schema, error) {
		compileCalls++
		return prevCompile(raw)
	}
	defer func() { compileJSONSchema = prevCompile }()

	validSchema := func() map[string]any {
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"q": map[string]any{"type": "string", "pattern": "^[a-z]+$"},
			},
		}
	}
	invalidKWSchema := func() map[string]any {
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"q": map[string]any{"type": "string", "$ref": "#/$defs/x"},
			},
		}
	}

	const attempts = 10
	for i := 0; i < attempts; i++ {
		_, err := pub.PublishTool(broker.PublishedTool{
			Name:    "server.dup",
			Summary: "Duplicate probe",
			Effects: "read.internal",
			Input:   validSchema(),
		})
		if i == 0 {
			if err != nil {
				t.Fatalf("initial publish failed: %v", err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), "already published") {
			t.Fatalf("duplicate attempt %d: want already-published refusal, got %v", i+1, err)
		}
	}
	if compileCalls != 1 {
		t.Fatalf("%d duplicate PublishTool attempts made %d compiles, want 1", attempts, compileCalls)
	}

	if _, err := pub.PublishTool(broker.PublishedTool{
		Name:    "server.dup",
		Summary: "Duplicate invalid-keyword probe",
		Effects: "read.internal",
		Input:   invalidKWSchema(),
	}); err == nil || !strings.Contains(err.Error(), "already published") {
		t.Fatalf("duplicate invalid-keyword attempt: want already-published refusal before compile, got %v", err)
	}
	if compileCalls != 1 {
		t.Fatalf("duplicate invalid-keyword attempt incremented compiles to %d, want 1", compileCalls)
	}

	compileCalls = 0
	if _, err := pub.PublishTool(broker.PublishedTool{
		Name:    "roundtrip",
		Summary: "Collides with declared op",
		Effects: "read.internal",
		Input:   invalidKWSchema(),
	}); err == nil || !strings.Contains(err.Error(), "declares an operation of that name") {
		t.Fatalf("declared-operation collision: want refusal before compile, got %v", err)
	}
	if compileCalls != 0 {
		t.Fatalf("declared-operation collision made %d compiles, want 0", compileCalls)
	}

	for i := 1; i < MaxPublishedTools; i++ {
		if _, err := pub.PublishTool(broker.PublishedTool{
			Name:    "server.slot" + string(rune('a'+i%26)) + string(rune('a'+i/26)),
			Summary: "Slot filler",
			Effects: "read.internal",
		}); err != nil {
			t.Fatalf("fill slot %d: %v", i, err)
		}
	}
	compileCalls = 0
	for i, schema := range []map[string]any{validSchema(), invalidKWSchema()} {
		_, err := pub.PublishTool(broker.PublishedTool{
			Name:    "server.overcap",
			Summary: "Over capacity",
			Effects: "read.internal",
			Input:   schema,
		})
		var ce *jsonschema.CompileError
		if err == nil || !strings.Contains(err.Error(), "ceiling") || errors.As(err, &ce) {
			t.Fatalf("over-capacity attempt %d: want ceiling refusal before compile, got %v", i+1, err)
		}
	}
	if compileCalls != 0 {
		t.Fatalf("over-capacity attempts made %d compiles, want 0", compileCalls)
	}
	if got := len(pub.Published()); got != MaxPublishedTools {
		t.Fatalf("published count = %d, want %d", got, MaxPublishedTools)
	}

	if err := pub.WithdrawTool("server.dup"); err != nil {
		t.Fatalf("WithdrawTool(server.dup): %v", err)
	}
	t.Run("last_slot_race_and_lock_free_compile", func(t *testing.T) {
		entered := make(chan struct{}, 2)
		release := make(chan struct{})
		var releaseOnce sync.Once
		unlock := func() { releaseOnce.Do(func() { close(release) }) }
		var wg sync.WaitGroup
		var toolsWG sync.WaitGroup
		var raceCompiles atomic.Int32

		saved := compileJSONSchema
		defer func() { compileJSONSchema = saved }()
		defer func() {
			unlock()
			wg.Wait()
			toolsWG.Wait()
		}()

		compileJSONSchema = func(raw map[string]any) (*jsonschema.Schema, error) {
			raceCompiles.Add(1)
			entered <- struct{}{}
			<-release
			return prevCompile(raw)
		}

		errs := make([]error, 2)
		for i, name := range []string{"server.race_a", "server.race_b"} {
			wg.Add(1)
			go func(idx int, tool string) {
				defer wg.Done()
				_, errs[idx] = pub.PublishTool(broker.PublishedTool{
					Name:    tool,
					Summary: "Concurrent last slot",
					Effects: "read.internal",
					Input:   validSchema(),
				})
			}(i, name)
		}

		for i := 0; i < 2; i++ {
			select {
			case <-entered:
			case <-time.After(2 * time.Second):
				t.Fatalf("contender %d did not enter compileJSONSchema concurrently within 2s (pubMu held across compile)", i+1)
			}
		}

		toolsDone := make(chan int, 1)
		toolsWG.Add(1)
		go func() {
			defer toolsWG.Done()
			toolsDone <- len(pub.Tools())
		}()
		select {
		case n := <-toolsDone:
			if n == 0 {
				t.Fatal("pub.Tools() returned empty while PublishTool compiled outside pubMu")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("pub.Tools() blocked for 2s while PublishTool compiled (pubMu held across compile)")
		}

		unlock()
		wg.Wait()
		toolsWG.Wait()

		if got := raceCompiles.Load(); got != 2 {
			t.Fatalf("last-slot race compiles = %d, want 2", got)
		}
		wins, ceilingRefusals := 0, 0
		for _, e := range errs {
			switch {
			case e == nil:
				wins++
			case strings.Contains(e.Error(), "ceiling"):
				ceilingRefusals++
			default:
				t.Fatalf("unexpected last-slot race error: %v", e)
			}
		}
		if wins != 1 || ceilingRefusals != 1 {
			t.Fatalf("last-slot race: wins=%d ceilingRefusals=%d, want 1 and 1 (errs=%v)", wins, ceilingRefusals, errs)
		}
		if got := len(pub.Published()); got != MaxPublishedTools {
			t.Fatalf("post-race published count = %d, want %d", got, MaxPublishedTools)
		}
	})

	t.Run("withdrawn_refuses_before_compile", func(t *testing.T) {
		wreg := newRegistry(t)
		wpub, err := Activate(
			context.Background(),
			effectsPkg(t, "org.example.mcp", []byte(`[{"id":"roundtrip","summary":"Refresh","effects":"write.local","capabilities":["tools.publish"]}]`), responderGuest(), []string{"tools.publish"}),
			wreg,
			&Options{Broker: h},
		)
		if err != nil {
			t.Fatalf("Activate withdrawn-test publisher: %v", err)
		}
		defer func() { _ = wpub.Deactivate(context.Background()) }()

		var authorized atomic.Bool
		authorized.Store(true)
		wpub.Authorize(authorized.Load)

		compileCalls = 0
		firstName, err := wpub.PublishTool(broker.PublishedTool{
			Name:    "server.while_authorized",
			Summary: "Authorized publish",
			Effects: "read.internal",
			Input:   validSchema(),
		})
		if err != nil {
			t.Fatalf("authorized publish failed: %v", err)
		}
		if compileCalls != 1 {
			t.Fatalf("authorized publish compiles = %d, want 1", compileCalls)
		}
		if _, ok := wreg.Get(firstName); !ok {
			t.Fatalf("authorized tool %s missing from registry", firstName)
		}
		beforeNames := len(wreg.Names())

		authorized.Store(false)
		compileCalls = 0
		for i, tc := range []struct {
			name   string
			schema map[string]any
		}{
			{"server.after_withdraw_valid", validSchema()},
			{"server.after_withdraw_invalid", invalidKWSchema()},
		} {
			gotName, err := wpub.PublishTool(broker.PublishedTool{
				Name:    tc.name,
				Summary: "After withdrawal",
				Effects: "read.internal",
				Input:   tc.schema,
			})
			var ce *jsonschema.CompileError
			if !errors.Is(err, ErrWithdrawn) || errors.As(err, &ce) {
				t.Fatalf("withdrawn publish %d (%s): want ErrWithdrawn before compile, got name=%q err=%v", i+1, tc.name, gotName, err)
			}
			if gotName != "" {
				t.Fatalf("withdrawn publish %d returned non-empty name %q", i+1, gotName)
			}
		}
		if compileCalls != 0 {
			t.Fatalf("withdrawn publish attempts made %d compiles, want 0", compileCalls)
		}
		if got := len(wpub.Published()); got != 1 {
			t.Fatalf("withdrawn published count = %d, want 1", got)
		}
		if got := len(wreg.Names()); got != beforeNames {
			t.Fatalf("registry tool count changed after withdrawn publish: got %d, want %d", got, beforeNames)
		}
	})
}
