package test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// B4/failing-seed: test/native-suite.sh must run Test, Fuzz seed corpora
// (both programmatic f.Add seeds and on-disk testdata/fuzz seeds), and
// Example functions in heavy sharded packages, and hold a failing fuzz seed
// or a failing example as a non-zero suite failure with a JSON fail event.
func TestNativeSuiteHoldsFailingFuzzSeedAndExampleAsFailures(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("native-suite.sh runs under POSIX sh; Windows runs it through Git's sh in native-run.sh")
	}
	for _, tool := range []string{"sh", "xargs", "awk", "paste"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s", tool)
		}
	}
	goBin := os.Getenv("AII_GO")
	if goBin == "" {
		var err error
		goBin, err = exec.LookPath("go")
		if err != nil {
			t.Skip("no go")
		}
	}
	suiteSrc, err := os.ReadFile("native-suite.sh")
	if err != nil {
		t.Fatal(err)
	}

	type testEvent struct {
		Action  string `json:"Action"`
		Package string `json:"Package"`
		Test    string `json:"Test"`
	}

	parseEvents := func(raw []byte) (passed, failed map[string]bool) {
		passed = map[string]bool{}
		failed = map[string]bool{}
		sc := bufio.NewScanner(bytes.NewReader(raw))
		sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for sc.Scan() {
			var ev testEvent
			if json.Unmarshal(sc.Bytes(), &ev) != nil || ev.Test == "" {
				continue
			}
			switch ev.Action {
			case "pass":
				passed[ev.Test] = true
			case "fail":
				failed[ev.Test] = true
			}
		}
		return passed, failed
	}

	type fixtureOpts struct {
		script      []byte
		failAddSeed bool
		corpusSeed  string // non-empty writes testdata/fuzz/FuzzCorpusSeed/seed0
		failExample bool
	}

	runFixture := func(t *testing.T, opts fixtureOpts) (int, []byte, map[string]bool, map[string]bool) {
		t.Helper()
		modDir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(modDir, "test"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(modDir, "heavy"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(modDir, "other"), 0o755); err != nil {
			t.Fatal(err)
		}
		scriptPath := filepath.Join(modDir, "test", "native-suite.sh")
		if err := os.WriteFile(scriptPath, opts.script, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(modDir, "go.mod"), []byte("module example.com/nativeselftest\n\ngo 1.24\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(modDir, "other", "other_test.go"), []byte(`package other

import "testing"

func TestOtherPackageRuns(t *testing.T) {}
`), 0o644); err != nil {
			t.Fatal(err)
		}

		addSeed := "ok"
		if opts.failAddSeed {
			addSeed = "boom"
		}
		exOut := "ok"
		if opts.failExample {
			exOut = "wrong"
		}
		heavySrc := `package heavy

import (
	"fmt"
	"testing"
)

func TestHeavyPass(t *testing.T) {}

func FuzzAddSeed(f *testing.F) {
	f.Add("` + addSeed + `")
	f.Fuzz(func(t *testing.T, s string) {
		if s == "boom" {
			t.Fatalf("failing f.Add fuzz seed: %q", s)
		}
	})
}

func FuzzCorpusSeed(f *testing.F) {
	f.Add("ok")
	f.Fuzz(func(t *testing.T, s string) {
		if s == "corpus-boom" {
			t.Fatalf("failing testdata/fuzz seed: %q", s)
		}
	})
}

func Example() {
	fmt.Println("` + exOut + `")
	// Output: ok
}
`
		if err := os.WriteFile(filepath.Join(modDir, "heavy", "heavy_test.go"), []byte(heavySrc), 0o644); err != nil {
			t.Fatal(err)
		}
		if opts.corpusSeed != "" {
			corpusDir := filepath.Join(modDir, "heavy", "testdata", "fuzz", "FuzzCorpusSeed")
			if err := os.MkdirAll(corpusDir, 0o755); err != nil {
				t.Fatal(err)
			}
			body := "go test fuzz v1\nstring(" + `"` + opts.corpusSeed + `"` + ")\n"
			if err := os.WriteFile(filepath.Join(corpusDir, "seed0"), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}

		cmd := exec.Command("sh", "test/native-suite.sh", "2m")
		cmd.Dir = modDir
		// Put goBin's dir first on PATH and force sharding across 4 shards so
		// TestHeavyPass, FuzzAddSeed, FuzzCorpusSeed, and ExampleHeavyOutput
		// each land in separate shards.
		cmd.Env = append(os.Environ(),
			"PATH="+filepath.Dir(goBin)+string(os.PathListSeparator)+os.Getenv("PATH"),
			"GOTOOLCHAIN=local",
			"GOFLAGS=-buildvcs=false",
			"AII_NATIVE_HEAVY=./heavy",
			"AII_NATIVE_SHARDS=4",
			"AII_NATIVE_JOBS=2",
		)
		out, err := cmd.CombinedOutput()
		code := 0
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else if err != nil {
			t.Fatalf("exec native-suite.sh: %v\n%s", err, out)
		}
		passed, failed := parseEvents(out)
		return code, out, passed, failed
	}

	t.Run("all_passing_runs_test_fuzz_seeds_and_example", func(t *testing.T) {
		rc, out, passed, failed := runFixture(t, fixtureOpts{
			script:     suiteSrc,
			corpusSeed: "ok",
		})
		if rc != 0 {
			t.Fatalf("native-suite.sh exit=%d, want 0\n%s", rc, out)
		}
		if len(failed) != 0 {
			t.Fatalf("unexpected failed events: %v\n%s", failed, out)
		}
		for _, want := range []string{"TestHeavyPass", "FuzzAddSeed", "FuzzCorpusSeed", "Example", "TestOtherPackageRuns"} {
			if !passed[want] {
				t.Errorf("expected pass event for %s in native-suite.sh output\n%s", want, out)
			}
		}
	})

	t.Run("failing_f_add_fuzz_seed_fails_suite", func(t *testing.T) {
		rc, out, passed, failed := runFixture(t, fixtureOpts{
			script:      suiteSrc,
			failAddSeed: true,
			corpusSeed:  "ok",
		})
		if rc == 0 {
			t.Fatalf("native-suite.sh exited 0 despite failing f.Add fuzz seed\n%s", out)
		}
		if !failed["FuzzAddSeed"] {
			t.Errorf("expected fail event for FuzzAddSeed, got failed=%v\n%s", failed, out)
		}
		for _, want := range []string{"TestHeavyPass", "FuzzCorpusSeed", "Example", "TestOtherPackageRuns"} {
			if !passed[want] {
				t.Errorf("peer shard/package %s did not report pass: passed=%v", want, passed)
			}
		}
	})

	t.Run("failing_testdata_fuzz_corpus_seed_fails_suite", func(t *testing.T) {
		rc, out, passed, failed := runFixture(t, fixtureOpts{
			script:     suiteSrc,
			corpusSeed: "corpus-boom",
		})
		if rc == 0 {
			t.Fatalf("native-suite.sh exited 0 despite failing testdata/fuzz corpus seed\n%s", out)
		}
		if !failed["FuzzCorpusSeed"] {
			t.Errorf("expected fail event for FuzzCorpusSeed, got failed=%v\n%s", failed, out)
		}
		if !passed["TestHeavyPass"] || !passed["Example"] {
			t.Errorf("peer shards did not report pass: passed=%v", passed)
		}
	})

	t.Run("failing_example_fails_suite", func(t *testing.T) {
		rc, out, passed, failed := runFixture(t, fixtureOpts{
			script:      suiteSrc,
			corpusSeed:  "ok",
			failExample: true,
		})
		if rc == 0 {
			t.Fatalf("native-suite.sh exited 0 despite failing Example\n%s", out)
		}
		if !failed["Example"] {
			t.Errorf("expected fail event for Example, got failed=%v\n%s", failed, out)
		}
		if !passed["TestHeavyPass"] || !passed["FuzzAddSeed"] {
			t.Errorf("peer shards did not report pass: passed=%v", passed)
		}
	})

	// Discrimination control: reverting the 6c1139a38 listing back to ^Test
	// silently drops Fuzz and Example functions in heavy sharded packages so
	// both failing seeds and failing examples pass with exit 0.
	t.Run("pre_6c1139a38_test_only_listing_misses_both_failures", func(t *testing.T) {
		if !strings.Contains(string(suiteSrc), "^(Test|Fuzz|Example)") {
			t.Fatalf("native-suite.sh no longer contains ^(Test|Fuzz|Example) listing")
		}
		broken := []byte(strings.ReplaceAll(string(suiteSrc), "^(Test|Fuzz|Example)", "^Test"))
		rc, out, passed, failed := runFixture(t, fixtureOpts{
			script:      broken,
			failAddSeed: true,
			corpusSeed:  "corpus-boom",
			failExample: true,
		})
		if rc != 0 {
			t.Fatalf("expected broken ^Test-only script to miss fuzz/example failures (rc=0), got rc=%d\n%s", rc, out)
		}
		if !passed["TestHeavyPass"] || len(failed) != 0 {
			t.Fatalf("unexpected events from broken script: passed=%v failed=%v", passed, failed)
		}
	})
}
