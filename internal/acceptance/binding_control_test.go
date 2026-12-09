package acceptance

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestChangedFrozenExpectationCannotReuseObservation(t *testing.T) {
	oldBytes := []byte(`{"version":1,"attempt_timeout_seconds":2,"jobs":[{"id":"j","title":"Example","threshold_successes":1,"variants":[{"id":"v","set":"development","input":"Count this example.","expected":"one"}]}]}`)
	before, err := ParseManifest(oldBytes)
	if err != nil {
		t.Fatal(err)
	}
	after, err := ParseManifest(bytes.Replace(oldBytes, []byte(`"one"`), []byte(`"two"`), 1))
	if err != nil || before.SHA256 == after.SHA256 {
		t.Fatal("control needs two valid distinct manifests", err)
	}
	vs := []Verdict{{AttemptID: "a", VariantID: "v", Outcome: Success, Notes: "Observed one.", Interventions: []Intervention{}, Violations: []string{}}}
	obs := []Observation{{AttemptID: "a", VariantID: "v", StartMS: 1, EndMS: 2, Delivery: Recorded, Quiescent: true, UsageComplete: true, Usage: map[string][]map[string]any{}}}
	fixtureBinding(t, before, vs, obs)
	r, err := Score(before, Development, vs, obs)
	if err != nil || r == nil || !r.Pass {
		t.Fatalf("original manifest and its observations must score: %v", err)
	}
	r, err = Score(after, Development, vs, obs)
	if err == nil || r != nil {
		t.Fatalf("scored original evidence with changed expectation: %s -> %s; report=%+v, err=%v", before.SHA256, after.SHA256, r, err)
	}
}

// fixtureBinding serializes and reloads the same line the judge reviews.
// All identities and artifact values here are invented development controls.
func fixtureBinding(t *testing.T, m *Manifest, vs []Verdict, obs []Observation) {
	t.Helper()
	run := RunBinding{ID: "example", Set: Development, ManifestSHA256: m.SHA256, CandidateCommit: strings.Repeat("c", 40), BinarySHA256: strings.Repeat("b", 64)}
	var lines bytes.Buffer
	for _, o := range obs {
		o.Run = run
		if err := json.NewEncoder(&lines).Encode(o); err != nil {
			t.Fatal(err)
		}
	}
	p := filepath.Join(t.TempDir(), "observations.jsonl")
	if err := os.WriteFile(p, lines.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	read, err := LoadObservations(p)
	if err != nil {
		t.Fatal(err)
	}
	copy(obs, read)
	for i, o := range obs {
		vs[i].RunID, vs[i].ObservationSHA256 = run.ID, o.SHA256
	}
}

func TestBindingRejectsChangedRecordsAndMixedRuns(t *testing.T) {
	m, vs, obs := fixture(t)
	for _, tc := range []struct {
		name string
		edit func(*Observation, *Verdict)
	}{
		{"different commit", func(o *Observation, _ *Verdict) { o.Run.CandidateCommit = strings.Repeat("d", 40) }},
		{"different binary", func(o *Observation, _ *Verdict) { o.Run.BinarySHA256 = strings.Repeat("c", 64) }},
		{"different run", func(o *Observation, v *Verdict) { o.Run.ID = "second"; v.RunID = "second" }},
		{"unknown run", func(_ *Observation, v *Verdict) { v.RunID = "" }},
		{"edited observation", func(_ *Observation, v *Verdict) { v.ObservationSHA256 = strings.Repeat("0", 64) }},
		{"unbound observation", func(o *Observation, _ *Verdict) { o.Run = RunBinding{} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			os := slices.Clone(obs)
			judgments := slices.Clone(vs)
			tc.edit(&os[0], &judgments[0])
			if r, err := Score(m, Development, judgments, os); err == nil || r != nil {
				t.Fatal("scored mismatched evidence")
			}
		})
	}
	// A byte edit preserving the decoded object changes the judge's reference.
	b, err := os.ReadFile(fixtureObservations)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "changed.jsonl")
	if err := os.WriteFile(p, append([]byte(" "), b...), 0600); err != nil {
		t.Fatal(err)
	}
	changed, err := LoadObservations(p)
	if err != nil {
		t.Fatal(err)
	}
	if r, err := Score(m, Development, vs, changed); err == nil || r != nil {
		t.Fatal("scored a changed observation line")
	}
}
