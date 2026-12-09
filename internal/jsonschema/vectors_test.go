package jsonschema

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The shared vectors: the same file the kit runs against its own
// checker (aii-plugin-sdk vectors/schema_subset.json). Every schema
// under "accept" compiles here and every entry under "refuse" is
// refused at the named keyword and path, so the two subsets cannot
// drift apart unnoticed; the kit and the host share the file, never
// the code. A refuse entry may also carry a reason, text the refusal's
// reason must contain, where keyword and path alone do not say which rule
// refused: the three pattern budgets share keyword and path, so a pattern
// refused by the wrong budget would match on them alone.
func TestSchemaSubsetVectorsMatchTheKit(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "schema_subset.json"))
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Accept []map[string]any `json:"accept"`
		Refuse []struct {
			Schema  map[string]any `json:"schema"`
			Keyword string         `json:"keyword"`
			Path    string         `json:"path"`
			Reason  string         `json:"reason"`
		} `json:"refuse"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	if len(v.Accept) == 0 || len(v.Refuse) == 0 {
		t.Fatal("the vectors must carry both accepted and refused schemas")
	}
	for i, s := range v.Accept {
		if _, err := Compile(s); err != nil {
			t.Errorf("accept[%d]: unexpected refusal %v", i, err)
		}
	}
	// Each pattern budget is named by a refuse entry's reason, which the
	// host's own refusal then contains, so that budget is the one that
	// refused: a count of reasons alone passed a file that
	// held one budget's case twice and another's not at all.
	budgets := []struct{ name, says string }{
		{"byte length", "pattern length "},
		{"repeat expansion", "pattern repetition expansion "},
		{"instruction count", " NFA instructions"},
	}
	named := make(map[string]int)
	for i, r := range v.Refuse {
		_, err := Compile(r.Schema)
		var ce *CompileError
		if !errors.As(err, &ce) || ce.Keyword != r.Keyword || ce.Path != r.Path {
			t.Errorf("refuse[%d]: want %s at %s, got %v", i, r.Keyword, r.Path, err)
			continue
		}
		if r.Reason == "" {
			continue
		}
		if !strings.Contains(ce.Reason, r.Reason) {
			t.Errorf("refuse[%d]: want the reason %q, got %q", i, r.Reason, ce.Reason)
			continue
		}
		for _, b := range budgets {
			if strings.Contains(r.Reason, b.says) {
				named[b.name]++
			}
		}
	}
	for _, b := range budgets {
		if named[b.name] == 0 {
			t.Errorf("no refuse entry's reason names the pattern %s budget (%q)", b.name, b.says)
		}
	}
}
