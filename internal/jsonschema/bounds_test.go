package jsonschema

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"regexp/syntax"
	"strings"
	"testing"
)

// Bound pattern compilation (raw bytes, AST counted-repeat expansion before
// Simplify, and compiled NFA instruction count) while accepting valid patterns
// right inside each limit.
func TestPatternCompileBudgetsRejectOversizedAndAcceptBoundary(t *testing.T) {
	// Exact byte-limit boundary: 4 wrapper bytes ("^[", "]$") + 1,020 letters = 1,024 bytes
	// (3 compiled NFA instructions, well within maxPatternInsts) passes; +1 letter = 1,025 bytes
	// refuses specifically on the byte limit before regex parsing.
	bytesAtLimit := "^[" + strings.Repeat("a", 1020) + "]$"
	if len(bytesAtLimit) != maxPatternBytes {
		t.Fatalf("precondition: bytesAtLimit length = %d, want %d", len(bytesAtLimit), maxPatternBytes)
	}
	bytesOverLimit := "^[" + strings.Repeat("a", 1021) + "]$"
	if len(bytesOverLimit) != maxPatternBytes+1 {
		t.Fatalf("precondition: bytesOverLimit length = %d, want %d", len(bytesOverLimit), maxPatternBytes+1)
	}

	// 1. Counted-repeat expansion accepted by Go's regexp.Compile (e.g. a{257},
	//    a{150}b{150}) must be refused by our budget; exact boundary a{256} is accepted.
	for _, tc := range []struct {
		name           string
		pattern        string
		accept         bool
		wantReasonPart string
	}{
		{"repeat_at_limit", "^a{256}$", true, ""},
		{"repeat_over_limit", "^a{257}$", false, "repetition expansion exceeds limit"},
		{"cumulative_repeats_over_limit", "^a{150}b{150}$", false, "repetition expansion exceeds limit"},
		{"unbounded_min_over_limit", "^a{257,}$", false, "repetition expansion exceeds limit"},
		{"nested_repeat_at_limit", "^(?:a{16}){16}$", true, ""},
		{"nested_repeat_over_limit", "^(?:a{17}){16}$", false, "repetition expansion exceeds limit"},
		{"bytes_at_limit", bytesAtLimit, true, ""},
		{"bytes_over_limit", bytesOverLimit, false, fmt.Sprintf("pattern length %d exceeds limit of %d bytes", maxPatternBytes+1, maxPatternBytes)},
		{"nfa_insts_under_limit", "^(?:[a-z][0-9][a-z][0-9][a-z]){180}$", true, ""},
		{"nfa_insts_over_limit", "^(?:[a-z][0-9][a-z][0-9][a-z]){220}$", false, "NFA instructions, exceeding limit"},
		{"real_unicode_class", `^[^\p{Cc}\p{Cf}\p{Zl}\p{Zp}]+$`, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := Compile(map[string]any{
				"type":    "string",
				"pattern": tc.pattern,
			})
			if tc.accept {
				if err != nil {
					t.Fatalf("expected pattern %q to compile, got %v", tc.pattern, err)
				}
				if s == nil {
					t.Fatal("compiled schema is nil")
				}
				return
			}
			var ce *CompileError
			if !errors.As(err, &ce) || ce.Keyword != "pattern" || ce.Path != "#" {
				t.Fatalf("expected *CompileError at # keyword pattern for %q, got %v", tc.pattern, err)
			}
			if tc.wantReasonPart != "" && !strings.Contains(ce.Reason, tc.wantReasonPart) {
				t.Fatalf("reason %q does not contain %q", ce.Reason, tc.wantReasonPart)
			}
		})
	}

	// Verify the boundary pattern validates matching and non-matching strings.
	s, err := Compile(map[string]any{"type": "string", "pattern": "^a{256}$"})
	if err != nil {
		t.Fatalf("compile boundary pattern: %v", err)
	}
	if err := s.Validate(strings.Repeat("a", 256)); err != nil {
		t.Fatalf("boundary pattern rejected valid 256-a string: %v", err)
	}
	if err := s.Validate(strings.Repeat("a", 255)); err == nil {
		t.Fatal("boundary pattern accepted 255-a string")
	}

	// Verify the released 574-byte id.aiii.voice 0.1.0-beta.12.1 display_label/label/meant
	// Unicode format-exclusion pattern stays far within both cost budgets (0/256 repeat
	// expansion, 13/1024 compiled NFA instructions) and compiles under maxPatternBytes=1024.
	const voiceReleasedPat = "^[^\\x00-\\x1f\\x7f-\\x9f\\xad\u0600-\u0605\u061c\u06dd\u070f\u0890-\u0891\u08e2\u180e\u200b-\u200f\u2028-\u202e\u2060-\u2064\u2066-\u206f\ufeff\ufff9-\ufffb\U000110bd\U000110cd\U00013430-\U0001343f\U0001bca0-\U0001bca3\U0001d173-\U0001d17a\U000e0001\U000e0020-\U000e007f]*(?:[^\\x00-\\x20\\x7f-\\xa0\\xad\u0600-\u0605\u061c\u06dd\u070f\u0890-\u0891\u08e2\u1680\u180e\u2000-\u200f\u2028-\u202f\u205f-\u2064\u2066-\u206f\u3000\ufeff\ufff9-\ufffb\U000110bd\U000110cd\U00013430-\U0001343f\U0001bca0-\U0001bca3\U0001d173-\U0001d17a\U000e0001\U000e0020-\U000e007f](?:[\u200c\u200d][^\\x00-\\x20\\x7f-\\xa0\\xad\u0600-\u0605\u061c\u06dd\u070f\u0890-\u0891\u08e2\u1680\u180e\u2000-\u200f\u2028-\u202f\u205f-\u2064\u2066-\u206f\u3000\ufeff\ufff9-\ufffb\U000110bd\U000110cd\U00013430-\U0001343f\U0001bca0-\U0001bca3\U0001d173-\U0001d17a\U000e0001\U000e0020-\U000e007f])+[^\\x00-\\x1f\\x7f-\\x9f\\xad\u0600-\u0605\u061c\u06dd\u070f\u0890-\u0891\u08e2\u180e\u200b-\u200f\u2028-\u202e\u2060-\u2064\u2066-\u206f\ufeff\ufff9-\ufffb\U000110bd\U000110cd\U00013430-\U0001343f\U0001bca0-\U0001bca3\U0001d173-\U0001d17a\U000e0001\U000e0020-\U000e007f]*)*$"
	if len(voiceReleasedPat) != 574 {
		t.Fatalf("voiceReleasedPat length = %d, want 574", len(voiceReleasedPat))
	}
	patSum := sha256.Sum256([]byte(voiceReleasedPat))
	if got := hex.EncodeToString(patSum[:]); got != "b2a77a8ce7bdbbd11b010a88136625494a234245b39554c8ac1cdd7871a588c5" {
		t.Fatalf("voiceReleasedPat sha256 = %s, want b2a77a8ce7bdbbd11b010a88136625494a234245b39554c8ac1cdd7871a588c5", got)
	}
	ast, err := syntax.Parse(voiceReleasedPat, syntax.Perl)
	if err != nil {
		t.Fatalf("syntax.Parse voiceReleasedPat: %v", err)
	}
	rep, ok := patternRepeatExpansion(ast, maxPatternRepeatExpansion)
	if !ok || rep != 0 {
		t.Fatalf("voiceReleasedPat repeat_expansion = (%d, %v), want (0, true)", rep, ok)
	}
	prog, err := syntax.Compile(ast.Simplify())
	if err != nil {
		t.Fatalf("syntax.Compile voiceReleasedPat: %v", err)
	}
	if len(prog.Inst) != 13 {
		t.Fatalf("voiceReleasedPat NFA insts = %d, want 13", len(prog.Inst))
	}
	vs, err := Compile(map[string]any{"type": "string", "pattern": voiceReleasedPat})
	if err != nil {
		t.Fatalf("Compile voiceReleasedPat: %v", err)
	}
	if err := vs.Validate("Ada Lovelace"); err != nil {
		t.Fatalf("voiceReleasedPat rejected plain name: %v", err)
	}
	if err := vs.Validate("\u200bLeadingZWSP"); err == nil {
		t.Fatal("voiceReleasedPat accepted leading zero-width space")
	}
}

// H11-speech-evals-01 (D440.2, codex 210321Z): uniqueItems must match
// equalJSON on signed zero, equivalent decoded numbers, objects with
// different key order, and distinct heterogeneous values.
func TestUniqueItemsMatchesEqualJSONSemantics(t *testing.T) {
	s := compileText(t, `{"type":"array","uniqueItems":true}`)

	negZero := math.Copysign(0, -1)
	if !equalJSON(float64(0), negZero) {
		t.Fatal("precondition: equalJSON(+0.0, -0.0) must be true")
	}

	dupCases := []struct {
		name string
		val  any
	}{
		{"signed_zero_go_values", []any{float64(0), negZero}},
		{"signed_zero_decoded_json", decode(t, `[-0.0, 0]`)},
		{"equivalent_numbers_int_float", decode(t, `[1, 1.0]`)},
		{"equivalent_numbers_exp", decode(t, `[100, 1e2]`)},
		{"equivalent_numbers_fraction", decode(t, `[0.5, 5e-1]`)},
		{"objects_different_key_order", decode(t, `[{"a":1,"b":{"x":2,"y":3}}, {"b":{"y":3,"x":2},"a":1}]`)},
		{"nested_arrays_with_signed_zero", []any{[]any{float64(0), map[string]any{"a": 1.0, "b": 2.0}}, []any{negZero, map[string]any{"b": 2.0, "a": 1.0}}}},
	}
	for _, tc := range dupCases {
		t.Run("dup_"+tc.name, func(t *testing.T) {
			arr := tc.val.([]any)
			if !equalJSON(arr[0], arr[1]) {
				t.Fatalf("precondition: equalJSON(%#v, %#v) was false", arr[0], arr[1])
			}
			err := s.Validate(arr)
			var ve *ValidationError
			if !errors.As(err, &ve) || ve.Path != "$[1]" {
				t.Fatalf("want duplicate *ValidationError at $[1], got %v", err)
			}
		})
	}

	distinct := decode(t, `[0, -1, 1, "0", false, true, null, [], {}, {"a":1}, {"a":2}, {"a":"1"}, [1,2], [2,1], {"a":1,"b":2}, {"a":2,"b":1}]`).([]any)
	for i := range distinct {
		for j := i + 1; j < len(distinct); j++ {
			if equalJSON(distinct[i], distinct[j]) {
				t.Fatalf("precondition: distinct[%d] == distinct[%d]", i, j)
			}
		}
	}
	if err := s.Validate(distinct); err != nil {
		t.Fatalf("distinct heterogeneous values rejected: %v", err)
	}
}

// H11-speech-evals-01 (D440.2, codex 210321Z): operation-count linearity control
// (no wall-clock timing noise) distinguishing linear canonical hashing from the
// old O(n^2) pairwise loop, plus pre-allocation / work-budget refusal controls.
func TestUniqueItemsIsLinearAndBoundedBeforeAllocation(t *testing.T) {
	s := compileText(t, `{"type":"array","uniqueItems":true}`)

	measureOps := func(n int) int {
		items := make([]any, n)
		for i := 0; i < n; i++ {
			items[i] = map[string]any{
				"id":   float64(i),
				"name": fmt.Sprintf("item-%04d", i),
				"tags": []any{"a", float64(i % 7)},
			}
		}
		ops := 0
		prev := uniqueItemOp
		uniqueItemOp = func() { ops++ }
		defer func() { uniqueItemOp = prev }()

		if err := s.Validate(items); err != nil {
			t.Fatalf("Validate(%d distinct items): %v", n, err)
		}
		return ops
	}

	ops200 := measureOps(200)
	ops400 := measureOps(400)
	if ops200 <= 0 || ops400 <= 0 {
		t.Fatalf("operation counter did not observe uniqueItems work: ops200=%d ops400=%d", ops200, ops400)
	}
	// Linear scaling: doubling n from 200 to 400 should at most ~double ops
	// (old O(n^2) pairwise loop jumps 4x: 19,900 -> 79,800).
	if ops400 > 2*400 || ops400 > (ops200*5)/2 {
		t.Fatalf("uniqueItems scaled superlinearly: ops(200)=%d ops(400)=%d (ratio=%.2f)", ops200, ops400, float64(ops400)/float64(ops200))
	}

	// Pre-allocation bound: an array past maxUniqueItems must fail closed
	// BEFORE hashing item 0 or reserving a table proportional to len(items).
	t.Run("refuses_item_count_before_work", func(t *testing.T) {
		over := make([]any, 10001)
		for i := range over {
			over[i] = float64(i)
		}
		ops := 0
		prev := uniqueItemOp
		uniqueItemOp = func() { ops++ }
		defer func() { uniqueItemOp = prev }()

		err := s.Validate(over)
		var ve *ValidationError
		if !errors.As(err, &ve) || ve.Path != "$" {
			t.Fatalf("want *ValidationError at $ for oversized uniqueItems array, got %v", err)
		}
		if ops != 0 {
			t.Fatalf("oversized array performed %d uniqueItems ops before refusing; want 0", ops)
		}
	})

	// Byte-budget bound: large strings refuse before materializing full copies.
	t.Run("refuses_byte_budget_exceeded", func(t *testing.T) {
		big := strings.Repeat("x", 600*1024)
		err := s.Validate([]any{big + "1", big + "2"})
		var ve *ValidationError
		if !errors.As(err, &ve) || ve.Path != "$[1]" {
			t.Fatalf("want *ValidationError at $[1] when byte budget exceeded, got %v", err)
		}
	})

	// Node-budget bound: wide/complex items refuse before unbounded traversal.
	t.Run("refuses_node_budget_exceeded", func(t *testing.T) {
		wide := make(map[string]any, 70000)
		for i := 0; i < 70000; i++ {
			wide[fmt.Sprintf("k%d", i)] = float64(i)
		}
		err := s.Validate([]any{wide, map[string]any{"other": 1.0}})
		var ve *ValidationError
		if !errors.As(err, &ve) || ve.Path != "$[0]" {
			t.Fatalf("want *ValidationError at $[0] when node budget exceeded, got %v", err)
		}
	})

	// Key-byte-budget bound (codex 212948Z): object keys exceeding the byte
	// budget must be charged while collecting and refused BEFORE sort.Strings.
	t.Run("refuses_object_key_byte_budget_before_sort", func(t *testing.T) {
		bigKey := strings.Repeat("k", 400*1024)
		overKeys := map[string]any{
			bigKey + "a": 1.0,
			bigKey + "b": 2.0,
			bigKey + "c": 3.0,
		}
		sortCalls := 0
		prev := uniqueKeySortOp
		uniqueKeySortOp = func() { sortCalls++ }
		defer func() { uniqueKeySortOp = prev }()

		err := s.Validate([]any{overKeys, map[string]any{"other": 1.0}})
		var ve *ValidationError
		if !errors.As(err, &ve) || ve.Path != "$[0]" {
			t.Fatalf("want *ValidationError at $[0] when object key bytes exceed budget, got %v", err)
		}
		if sortCalls != 0 {
			t.Fatalf("over-budget object keys reached sort.Strings %d time(s); want 0", sortCalls)
		}
	})
}

// A PATTERN BUDGET IS THE HOST'S OWN LIMIT, AND SAYS SO. Each of the three
// budgets refuses with HostLimit set: the same bytes meet it on every
// attempt under this build, and no setting moves it. A pattern that is not
// RE2 at all is the schema's own fault, not the host's limit.
func TestAPatternBudgetRefusalIsMarkedTheHostsOwnLimit(t *testing.T) {
	for _, tc := range []struct {
		name, pattern string
		limit         bool
	}{
		{"bytes", strings.Repeat("a", maxPatternBytes+1), true},
		{"repeat_expansion", "^a{257}$", true},
		{"nfa_instructions", "^(?:[a-z][0-9][a-z][0-9][a-z]){220}$", true},
		{"not_re2", "^(a$", false},
	} {
		_, err := Compile(map[string]any{"type": "string", "pattern": tc.pattern})
		var ce *CompileError
		if !errors.As(err, &ce) || ce.Keyword != "pattern" || ce.HostLimit != tc.limit {
			t.Errorf("%s: want a pattern refusal with HostLimit %v, got %#v (%v)", tc.name, tc.limit, ce, err)
		}
	}
}

// A PATTERN THAT IS NOT RE2 IS THE PACKAGE'S OWN FAULT, AND SAYS SO: no
// host and no setting gets past it, only other bytes. A budget refusal is
// the host's limit and not this.
func TestAPatternThatIsNotRE2IsThePackagesFault(t *testing.T) {
	_, err := Compile(map[string]any{"type": "string", "pattern": "^(a$"})
	var ce *CompileError
	if !errors.As(err, &ce) || !ce.NotRE2 || !ce.PackageFault() || ce.HostLimit {
		t.Fatalf("a pattern that is not RE2: want NotRE2 and PackageFault, not HostLimit: %#v (%v)", ce, err)
	}
	_, err = Compile(map[string]any{"type": "string", "pattern": "^a{257}$"})
	if !errors.As(err, &ce) || ce.NotRE2 || ce.PackageFault() {
		t.Fatalf("a budget refusal is not the package's fault: %#v (%v)", ce, err)
	}
}
