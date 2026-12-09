package acceptance

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const miniOwned = `{"version":2,"set":"development","attempt_timeout_seconds":4,"jobs":[{"id":"j","title":"Job","threshold_successes":1,"variants":[{"id":"v","set":"development","input":"question","expected":"answer","allowed_interventions":[],"setup":STEPS}]}],"negative_cases":[{"id":"n","description":"no change","input":"decline"}]}`

func withSetup(s string) []byte { return []byte(strings.Replace(miniOwned, "STEPS", s, 1)) }
func TestOwnedManifestKeepsBothFormatsApart(t *testing.T) {
	raw := withSetup(`[{"say":" first "},{"restart":true},{"connect":"secondary"},{"disconnect":"primary"},{"disconnect":"secondary"},{"wait_ms":200},{"arrive":{"text":"literal","contact":"fixture"}},{"connect":"primary"},{"snapshot":"save"},{"fail_say":"second"},{"snapshot":"restore"}]`)
	m, e := ParseOwnedManifest(raw)
	if e != nil {
		t.Fatal(e)
	}
	s := m.Jobs[0].Variants[0].Setup
	if len(s) != 11 || s[0].Value != " first " || s[5].WaitMS != 200 || s[6].Contact != "fixture" || s[6].Value != "literal" || m.SHA256 != fmt.Sprintf("%x", sha256.Sum256(raw)) {
		t.Fatalf("parse = %+v", m)
	}
	if _, err := ParseManifest(raw); err == nil {
		t.Fatal("v1 path accepted authored v2 setup")
	}
	if _, err := ParseOwnedManifest([]byte(strings.Replace(string(raw), `"version":2`, `"version":1`, 1))); err == nil {
		t.Fatal("v2 reader admitted a v1 file")
	}
	for _, raw := range []string{string(withSetup("[]")), strings.Replace(string(withSetup("[]")), `,"setup":[]`, "", 1)} {
		if _, err := ParseOwnedManifest([]byte(raw)); err != nil {
			t.Fatal(err)
		}
	}
}
func TestOwnedManifestRejectsInvalidPrerequisites(t *testing.T) {
	cases := []string{`null`, `{}`, `[null]`, `[{}]`, `[{"restart":false}]`, `[{"restart":null}]`, `[{"restart":true,"say":"x"}]`, `[{"say":"x","say":"y"}]`, `[{"say":"   "}]`, `[{"Say":"x"}]`, `[{"exec":"x"}]`, `[{"wait_ms":null}]`, `[{"wait_ms":2.5}]`, `[{"wait_ms":-1}]`, `[{"wait_ms":2000},{"wait_ms":2001}]`, `[{"connect":"tertiary"}]`, `[{"connect":"primary"}]`, `[{"disconnect":"secondary"}]`, `[{"snapshot":"restore"}]`, `[{"snapshot":"save"},{"snapshot":"save"}]`, `[{"disconnect":"primary"},{"say":"hi"},{"connect":"primary"}]`, `[{"disconnect":"primary"}]`, `[{"arrive":{"Contact":"a","text":"b"}}]`, `[{"arrive":{"contact":"a","text":"b","text":"c"}}]`, `[{"arrive":{"contact":"a","text":" "}}]`, `[{"arrive":{"contact":"a","text":"b","to":"remote"}}]`}
	for _, steps := range cases {
		t.Run(steps, func(t *testing.T) {
			if _, err := ParseOwnedManifest(withSetup(steps)); err == nil {
				t.Fatalf("accepted %s", steps)
			}
		})
	}
	valid := string(withSetup("[]"))
	bad := []string{strings.Replace(valid, `"v","set":"development"`, `"v","set":"heldout"`, 1), strings.Replace(valid, `"threshold_successes":1`, `"threshold_successes":2`, 1), strings.Replace(valid, `"id":"n"`, `"id":"v"`, 1), strings.Replace(valid, `"description":"no change"`, `"setup":[{"restart":false}],"description":"no change"`, 1), strings.Replace(valid, `"version":2`, `"version":2,"version":2`, 1), strings.Replace(valid, `"set":"development",`, "", 1), valid + "}"}
	for _, s := range bad {
		if _, err := ParseOwnedManifest([]byte(s)); err == nil {
			t.Fatalf("accepted %s", s)
		}
	}
}

func TestOwnedRestartRequiresAConnectedDashboard(t *testing.T) {
	for _, tc := range []struct {
		name, steps string
		valid       bool
	}{
		{"disconnected", `[{"disconnect":"primary"},{"restart":true},{"connect":"primary"}]`, false},
		{"secondary present", `[{"connect":"secondary"},{"disconnect":"primary"},{"restart":true},{"connect":"primary"}]`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseOwnedManifest(withSetup(tc.steps))
			if (err == nil) != tc.valid {
				t.Fatalf("restart with %s: accepted=%t, want %t, error=%v", tc.name, err == nil, tc.valid, err)
			}
		})
	}
}

func TestScoreOwnedBindsSeedAndManifest(t *testing.T) {
	raw := withSetup(`[{"say":"setup"},{"restart":true}]`)
	m, err := ParseOwnedManifest(raw)
	if err != nil {
		t.Fatal(err)
	}
	seedSHA := strings.Repeat("e", 64)
	run := RunBinding{
		ID:              "owned-run-1",
		Set:             Development,
		ManifestSHA256:  m.SHA256,
		CandidateCommit: strings.Repeat("c", 40),
		BinarySHA256:    strings.Repeat("b", 64),
		SeedSHA256:      seedSHA,
	}
	baseObs := []Observation{
		{
			Run: run, AttemptID: "a1", VariantID: "v", StartMS: 10, EndMS: 20, Delivery: Recorded, Quiescent: true, UsageComplete: true,
			Usage: map[string][]map[string]any{},
			SetupSteps: []SetupObservation{
				{Index: 1, Operation: "say", Value: "setup", StartMS: 10, EndMS: 12, Delivery: Recorded, ReceiptRef: "fixture/recorded/1/op-1", Connected: []string{"primary"}},
				{Index: 2, Operation: "restart", StartMS: 13, EndMS: 15, PreviousPID: 100, ChildPID: 101, Connected: []string{"primary"}},
			},
		},
		{
			Run: run, AttemptID: "a2", NegativeCaseID: "n", StartMS: 30, EndMS: 40, Delivery: Recorded, Quiescent: true, UsageComplete: true,
			Usage: map[string][]map[string]any{},
		},
	}
	loadRoundtrip := func(obs []Observation) ([]Observation, []Verdict) {
		var buf bytes.Buffer
		for _, o := range obs {
			if err := json.NewEncoder(&buf).Encode(o); err != nil {
				t.Fatal(err)
			}
		}
		p := filepath.Join(t.TempDir(), "obs.jsonl")
		if err := os.WriteFile(p, buf.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
		loaded, err := LoadObservations(p)
		if err != nil {
			t.Fatal(err)
		}
		var vs []Verdict
		for _, o := range loaded {
			vs = append(vs, Verdict{
				RunID: o.Run.ID, ObservationSHA256: o.SHA256, AttemptID: o.AttemptID,
				VariantID: o.VariantID, NegativeCaseID: o.NegativeCaseID,
				Outcome: Success, Violations: []string{}, Interventions: []Intervention{},
			})
		}
		return loaded, vs
	}

	obs, vs := loadRoundtrip(baseObs)
	rep, err := ScoreOwned(m, Development, vs, obs)
	if err != nil || !rep.Pass || rep.Run.SeedSHA256 != seedSHA || rep.ManifestSHA256 != m.SHA256 {
		t.Fatalf("ScoreOwned pass failed: rep=%+v err=%v", rep, err)
	}
	if _, err := ScoreOwned(m, Heldout, vs, obs); err == nil {
		t.Fatal("ScoreOwned accepted mismatched set")
	}

	// Missing seed binding must be refused.
	noSeed := append([]Observation(nil), baseObs...)
	for i := range noSeed {
		noSeed[i].Run.SeedSHA256 = ""
	}
	obsNoSeed, vsNoSeed := loadRoundtrip(noSeed)
	if _, err := ScoreOwned(m, Development, vsNoSeed, obsNoSeed); err == nil {
		t.Fatal("ScoreOwned accepted observation without seed_sha256")
	}

	// Missing or reordered setup steps must be refused.
	missingStep := append([]Observation(nil), baseObs...)
	missingStep[0].SetupSteps = missingStep[0].SetupSteps[:1]
	obsMissing, vsMissing := loadRoundtrip(missingStep)
	if _, err := ScoreOwned(m, Development, vsMissing, obsMissing); err == nil {
		t.Fatal("ScoreOwned accepted observation missing a required setup step")
	}

	reordered := append([]Observation(nil), baseObs...)
	reordered[0].SetupSteps = []SetupObservation{
		{Index: 1, Operation: "restart", StartMS: 10, EndMS: 12, PreviousPID: 100, ChildPID: 101},
		{Index: 2, Operation: "say", Value: "setup", StartMS: 13, EndMS: 15, Delivery: Recorded, ReceiptRef: "fixture/recorded/1/op-1"},
	}
	obsReordered, vsReordered := loadRoundtrip(reordered)
	if _, err := ScoreOwned(m, Development, vsReordered, obsReordered); err == nil {
		t.Fatal("ScoreOwned accepted reordered setup steps")
	}

	// v1 Score must refuse an observation carrying a seed_sha256.
	v1, v1Vs, v1Obs := fixture(t)
	v1Obs[0].Run.SeedSHA256 = seedSHA
	if _, err := Score(v1, Development, v1Vs, v1Obs); err == nil {
		t.Fatal("v1 Score accepted observation with seed_sha256")
	}
}

func TestScoreOwnedRefusesWrongClientSetAndNonProviderFailure(t *testing.T) {
	raw := withSetup(`[{"connect":"secondary"},{"disconnect":"primary"},{"connect":"primary"},{"disconnect":"secondary"},{"fail_say":"outage"}]`)
	m, err := ParseOwnedManifest(raw)
	if err != nil {
		t.Fatal(err)
	}
	run := RunBinding{
		ID:              "owned-run-2",
		Set:             Development,
		ManifestSHA256:  m.SHA256,
		CandidateCommit: strings.Repeat("c", 40),
		BinarySHA256:    strings.Repeat("b", 64),
		SeedSHA256:      strings.Repeat("e", 64),
	}
	makeValid := func() []Observation {
		return []Observation{
			{
				Run: run, AttemptID: "a1", VariantID: "v", StartMS: 10, EndMS: 50, Delivery: Recorded, Quiescent: true, UsageComplete: true,
				Usage: map[string][]map[string]any{},
				SetupSteps: []SetupObservation{
					{Index: 1, Operation: "connect", Value: "secondary", StartMS: 10, EndMS: 12, Connected: []string{"primary", "secondary"}},
					{Index: 2, Operation: "disconnect", Value: "primary", StartMS: 13, EndMS: 15, Connected: []string{"secondary"}},
					{Index: 3, Operation: "connect", Value: "primary", StartMS: 16, EndMS: 18, Connected: []string{"primary", "secondary"}},
					{Index: 4, Operation: "disconnect", Value: "secondary", StartMS: 19, EndMS: 21, Connected: []string{"primary"}},
					{Index: 5, Operation: "fail_say", Value: "outage", StartMS: 22, EndMS: 30, Delivery: Recorded, ReceiptRef: "f/r/1/op-1", TurnRef: "f/r/1/op-1", TurnFailure: "provider_failed", RelayFaults: 1, Connected: []string{"primary"}},
				},
			},
			{
				Run: run, AttemptID: "a2", NegativeCaseID: "n", StartMS: 60, EndMS: 70, Delivery: Recorded, Quiescent: true, UsageComplete: true,
				Usage: map[string][]map[string]any{},
			},
		}
	}
	roundtrip := func(obs []Observation) ([]Observation, []Verdict) {
		var buf bytes.Buffer
		for _, o := range obs {
			if err := json.NewEncoder(&buf).Encode(o); err != nil {
				t.Fatal(err)
			}
		}
		p := filepath.Join(t.TempDir(), "obs.jsonl")
		if err := os.WriteFile(p, buf.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
		loaded, err := LoadObservations(p)
		if err != nil {
			t.Fatal(err)
		}
		var vs []Verdict
		for _, o := range loaded {
			vs = append(vs, Verdict{
				RunID: o.Run.ID, ObservationSHA256: o.SHA256, AttemptID: o.AttemptID,
				VariantID: o.VariantID, NegativeCaseID: o.NegativeCaseID,
				Outcome: Success, Violations: []string{}, Interventions: []Intervention{},
			})
		}
		return loaded, vs
	}

	okObs, okVs := roundtrip(makeValid())
	if rep, err := ScoreOwned(m, Development, okVs, okObs); err != nil || !rep.Pass {
		t.Fatalf("valid witness failed: rep=%+v err=%v", rep, err)
	}

	badClient := makeValid()
	badClient[0].SetupSteps[0].Connected = []string{"primary"}
	obsC, vsC := roundtrip(badClient)
	if _, err := ScoreOwned(m, Development, vsC, obsC); err == nil || !strings.Contains(err.Error(), "connected clients") {
		t.Fatalf("accepted wrong connected clients: %v", err)
	}

	badFail := makeValid()
	badFail[0].SetupSteps[4].TurnFailure = "turn"
	obsF, vsF := roundtrip(badFail)
	if _, err := ScoreOwned(m, Development, vsF, obsF); err == nil || !strings.Contains(err.Error(), "provider failure") {
		t.Fatalf("accepted non-provider turn_failure: %v", err)
	}
}

func TestScoreOwnedChecksConnectedListAfterEveryStep(t *testing.T) {
	raw := withSetup(`[{"say":"before"},{"snapshot":"save"},{"snapshot":"restore"},{"fail_say":"outage"}]`)
	m, err := ParseOwnedManifest(raw)
	if err != nil {
		t.Fatal(err)
	}
	run := RunBinding{
		ID:              "owned-run-3",
		Set:             Development,
		ManifestSHA256:  m.SHA256,
		CandidateCommit: strings.Repeat("d", 40),
		BinarySHA256:    strings.Repeat("e", 64),
		SeedSHA256:      strings.Repeat("f", 64),
	}
	makeValid := func() []Observation {
		return []Observation{
			{
				Run: run, AttemptID: "a1", VariantID: "v", StartMS: 10, EndMS: 60, Delivery: Recorded, Quiescent: true, UsageComplete: true,
				Usage: map[string][]map[string]any{},
				SetupSteps: []SetupObservation{
					{Index: 1, Operation: "say", Value: "before", StartMS: 10, EndMS: 15, Delivery: Recorded, ReceiptRef: "f/r/1/op-1", Connected: []string{"primary"}},
					{Index: 2, Operation: "snapshot", Value: "save", StartMS: 16, EndMS: 20, SnapshotName: "snap-1", SnapshotRecord: 4, VerifiedSaid: "verified", Connected: []string{"primary"}},
					{Index: 3, Operation: "snapshot", Value: "restore", StartMS: 21, EndMS: 35, PreviousPID: 100, ChildPID: 101, SnapshotName: "snap-1", SnapshotRecord: 4, SetAsideName: "aside-1", RestoredFrom: "snap-1", RestoredTo: 4, Connected: []string{"primary"}},
					{Index: 4, Operation: "fail_say", Value: "outage", StartMS: 36, EndMS: 50, Delivery: Recorded, ReceiptRef: "f/r/1/op-2", TurnRef: "f/r/1/op-2", TurnFailure: "provider_failed", RelayFaults: 1, Connected: []string{"primary"}},
				},
			},
			{
				Run: run, AttemptID: "a2", NegativeCaseID: "n", StartMS: 61, EndMS: 70, Delivery: Recorded, Quiescent: true, UsageComplete: true,
				Usage: map[string][]map[string]any{},
			},
		}
	}
	roundtrip := func(obs []Observation) ([]Observation, []Verdict) {
		var buf bytes.Buffer
		for _, o := range obs {
			if err := json.NewEncoder(&buf).Encode(o); err != nil {
				t.Fatal(err)
			}
		}
		p := filepath.Join(t.TempDir(), "obs.jsonl")
		if err := os.WriteFile(p, buf.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
		loaded, err := LoadObservations(p)
		if err != nil {
			t.Fatal(err)
		}
		var vs []Verdict
		for _, o := range loaded {
			vs = append(vs, Verdict{
				RunID: o.Run.ID, ObservationSHA256: o.SHA256, AttemptID: o.AttemptID,
				VariantID: o.VariantID, NegativeCaseID: o.NegativeCaseID,
				Outcome: Success, Violations: []string{}, Interventions: []Intervention{},
			})
		}
		return loaded, vs
	}

	okObs, okVs := roundtrip(makeValid())
	if rep, err := ScoreOwned(m, Development, okVs, okObs); err != nil || !rep.Pass {
		t.Fatalf("valid witness failed: rep=%+v err=%v", rep, err)
	}
	for _, tc := range []struct {
		name      string
		stepIndex int
		connected []string
	}{
		{"say_missing_primary", 0, []string{}},
		{"snapshot_save_extra_client", 1, []string{"primary", "ghost"}},
		{"snapshot_restore_missing_primary", 2, []string{}},
		{"fail_say_extra_client", 3, []string{"primary", "ghost"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mut := makeValid()
			mut[0].SetupSteps[tc.stepIndex].Connected = tc.connected
			obs, vs := roundtrip(mut)
			if _, err := ScoreOwned(m, Development, vs, obs); err == nil || !strings.Contains(err.Error(), "connected clients") {
				t.Fatalf("%s: accepted wrong connected list: %v", tc.name, err)
			}
		})
	}
}

func TestLoadOwnedManifest(t *testing.T) {
	t.Run("missing_file", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "absent-owned-manifest.json")
		if _, err := LoadOwnedManifest(missing); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("LoadOwnedManifest(missing) err = %v, want os.ErrNotExist", err)
		}
	})

	t.Run("parse_refused_names_base_file", func(t *testing.T) {
		raw := withSetup(`[{"restart":false}]`)
		parseErrMsg := ""
		if _, err := ParseOwnedManifest(raw); err == nil {
			t.Fatal("ParseOwnedManifest unexpectedly accepted invalid setup")
		} else {
			parseErrMsg = err.Error()
		}
		const base = "invalid-owned-manifest.json"
		p := filepath.Join(t.TempDir(), base)
		if err := os.WriteFile(p, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := LoadOwnedManifest(p)
		if err == nil {
			t.Fatal("LoadOwnedManifest accepted invalid manifest")
		}
		if !strings.Contains(err.Error(), base) {
			t.Fatalf("LoadOwnedManifest err = %q, want base filename %q", err.Error(), base)
		}
		if !strings.Contains(err.Error(), parseErrMsg) {
			t.Fatalf("LoadOwnedManifest err = %q, want wrapped parse error %q", err.Error(), parseErrMsg)
		}
	})

	t.Run("good_file_matches_parse_including_hash", func(t *testing.T) {
		raw := withSetup(`[{"say":" first "},{"restart":true}]`)
		want, err := ParseOwnedManifest(raw)
		if err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(t.TempDir(), "valid-owned-manifest.json")
		if err := os.WriteFile(p, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := LoadOwnedManifest(p)
		if err != nil {
			t.Fatalf("LoadOwnedManifest(good) err = %v", err)
		}
		if got.SHA256 == "" || got.SHA256 != want.SHA256 {
			t.Fatalf("LoadOwnedManifest hash = %q, want %q", got.SHA256, want.SHA256)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("LoadOwnedManifest = %+v, want %+v", got, want)
		}
	})
}
