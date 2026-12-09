package identity

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/ledger"
)

// NO CONFIDENCE IS SIGNED THAT WAS NOT STATED. The commit verb signs a
// working style's or a belief's confidence only when one is given: left out, the record carries no
// member (the 0.8 a working style was given is gone). A given one is held to a number from 0 to 1;
// a null, one out of range and one that is not a number are refused in words, and nothing is
// appended. This is the verb's rule for its own callers: the model is never offered the argument
// (internal/app: the tool adapter refuses it).
func TestNoConfidenceIsSignedThatWasNotStated(t *testing.T) {
	engine, st, lg, kp, _ := setupEngine(t)
	evt, err := lg.Append(ledger.EventExperienceCreate, 3, map[string]any{"id": "exp_c1", "content": "an observation", "category": "observation"}, kp)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Materialize(evt); err != nil {
		t.Fatal(err)
	}
	last := func(t *testing.T) map[string]json.RawMessage {
		t.Helper()
		events, err := ledger.ReadAll(lg.Path())
		if err != nil {
			t.Fatal(err)
		}
		var p map[string]json.RawMessage
		if err := json.Unmarshal(events[len(events)-1].Payload, &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	commit := func(args map[string]any) error {
		_, err := engine.ExecuteAction(context.Background(), "verb", "commit", args)
		return err
	}
	style := func(id string, extra map[string]any) map[string]any {
		a := map[string]any{"variant": "working_style.upsert", "id": id, "content": "a way of working " + id, "evidence_refs": []any{"exp_c1"}}
		for k, v := range extra {
			a[k] = v
		}
		return a
	}
	belief := func(id string, extra map[string]any) map[string]any {
		a := map[string]any{"variant": "belief.upsert", "id": id, "statement": "a belief " + id, "evidence_refs": []any{"exp_c1"}}
		for k, v := range extra {
			a[k] = v
		}
		return a
	}

	for _, c := range []struct {
		how  string
		args map[string]any
		want string // the signed member's bytes, "" for none
	}{
		{"a working style with none", style("ws_none", nil), ""},
		{"a belief with none", belief("b_none", nil), ""},
		{"a working style with 0.7", style("ws_seven", map[string]any{"confidence": 0.7}), "0.7"},
		{"a belief with a stated zero", belief("b_zero", map[string]any{"confidence": 0.0}), "0"},
	} {
		if err := commit(c.args); err != nil {
			t.Fatalf("%s: %v", c.how, err)
		}
		got, ok := last(t)["confidence"]
		if c.want == "" && ok {
			t.Errorf("%s: signed %s, a confidence nobody stated", c.how, got)
		}
		if c.want != "" && string(got) != c.want {
			t.Errorf("%s: signed %q, want %s", c.how, got, c.want)
		}
	}

	before := lg.LastSeq()
	for _, c := range []struct {
		how   string
		value any
	}{{"null", nil}, {"1.5", 1.5}, {"-0.1", -0.1}, {"a word", "high"}} {
		for _, args := range []map[string]any{style("ws_bad", map[string]any{"confidence": c.value}), belief("b_bad", map[string]any{"confidence": c.value})} {
			err := commit(args)
			if err == nil || !strings.Contains(err.Error(), "confidence must be a number from 0 to 1") {
				t.Errorf("a %s confidence (%s): %v", c.how, args["variant"], err)
			}
		}
	}
	if lg.LastSeq() != before {
		t.Errorf("a refused confidence appended: %d → %d", before, lg.LastSeq())
	}
}
