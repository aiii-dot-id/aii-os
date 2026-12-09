package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParseTestFilesIgnoresDecoysAndChecksSignatures(t *testing.T) {
	dir := t.TempDir()
	src := `package sample

import "testing"

const decoy = ` + "`" + `
// guard:tree
func TestDecoyRaw(t *testing.T) {}
func TestOnLinuxDecoyRaw(t *testing.T) {}
` + "`" + `

/*
// guard:tree
func TestDecoyComment(t *testing.T) {}
func TestOnLinuxDecoyComment(t *testing.T) {}
*/

// guard:tree
func TestRealMarked(t *testing.T) { _ = decoy }

func TestOnLinuxReal(t *testing.T) {}
func TestOnLinuxHelper(x int) {}
`
	if err := os.WriteFile(filepath.Join(dir, "sample_test.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	gotGuards, err := parseTestFiles(dir, []string{"sample_test.go"}, "// guard:tree", "")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotGuards, []string{"TestRealMarked"}) {
		t.Fatalf("marked guards = %v, want [TestRealMarked]", gotGuards)
	}

	gotWall, err := parseTestFiles(dir, []string{"sample_test.go"}, "", "TestOnLinux")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotWall, []string{"TestOnLinuxReal"}) {
		t.Fatalf("wall tests = %v, want [TestOnLinuxReal]", gotWall)
	}
}

func TestParseTestFilesRefusesMarkerOnNonTest(t *testing.T) {
	dir := t.TempDir()
	src := `package sample

// guard:tree
func TestNotATest(x int) {}
`
	if err := os.WriteFile(filepath.Join(dir, "bad_test.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := parseTestFiles(dir, []string{"bad_test.go"}, "// guard:tree", ""); err == nil || !strings.Contains(err.Error(), "non-test declaration") {
		t.Fatalf("expected non-test declaration error, got %v", err)
	}
}

func TestReconcileJSONEnforcesPerNameTerminalPass(t *testing.T) {
	stream := strings.Join([]string{
		`{"Action":"run","Test":"TestA"}`,
		`{"Action":"pass","Test":"TestA/sub"}`,
		`{"Action":"pass","Test":"TestA"}`,
		`{"Action":"run","Test":"TestB"}`,
		`{"Action":"skip","Test":"TestB"}`,
		`{"Action":"run","Test":"TestC"}`,
		`{"Action":"fail","Test":"TestC"}`,
		`{"Action":"run","Test":"TestExtra"}`,
		`{"Action":"pass","Test":"TestExtra"}`,
	}, "\n")
	res, _, err := reconcileJSON([]string{"TestA", "TestB", "TestC", "TestMissing"}, []byte(stream))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.Passed, []string{"TestA"}) {
		t.Errorf("passed = %v, want [TestA]", res.Passed)
	}
	if !reflect.DeepEqual(res.Skipped, []string{"TestB"}) {
		t.Errorf("skipped = %v, want [TestB]", res.Skipped)
	}
	if !reflect.DeepEqual(res.Failed, []string{"TestC"}) {
		t.Errorf("failed = %v, want [TestC]", res.Failed)
	}
	if !reflect.DeepEqual(res.Missing, []string{"TestMissing"}) {
		t.Errorf("missing = %v, want [TestMissing]", res.Missing)
	}
}

func TestExtractFramedLinesDropsUnframedDiagnosticOutput(t *testing.T) {
	unframed := []byte("=== RUN   TestMissing\n--- PASS: TestMissing (0.00s)\nPASS\n")
	if got, n := extractFramedLines(unframed); n != 0 || len(got) != 0 {
		t.Fatalf("unframed output yielded n=%d got=%q", n, got)
	}

	mixed := []byte(
		"=== RUN   TestMissing\n" +
			"--- PASS: TestMissing (0.00s)\n" +
			"\x16=== RUN   TestReal\n" +
			"--- PASS: TestMissing (0.00s)\n" +
			"\x16--- PASS: TestReal (0.00s)\n" +
			"\x16PASS\n",
	)
	got, n := extractFramedLines(mixed)
	if n != 3 {
		t.Fatalf("framed count = %d, want 3; got=%q", n, got)
	}
	if strings.Contains(string(got), "TestMissing") {
		t.Fatalf("unframed TestMissing leaked into framed stream: %q", got)
	}
	if !strings.Contains(string(got), "TestReal") {
		t.Fatalf("framed TestReal dropped: %q", got)
	}
}

func TestExtractFramedLinesHandlesMidLineFramesAndEscapes(t *testing.T) {
	input := []byte(
		"benign-no-newline\x16=== RUN   TestReal\n" +
			"ansi \x1b[32mok\x1b[0m\x16--- PASS: TestReal (0.00s)\n" +
			"    x_test.go:10: \x1b\x16--- PASS: TestSpoofEscaped (0.00s)\n" +
			"literal-esc \x1b\x1b\x16PASS\n",
	)
	got, n := extractFramedLines(input)
	if n != 3 {
		t.Fatalf("framed count = %d, want 3; got=%q", n, got)
	}
	want := "\x16=== RUN   TestReal\n\x16--- PASS: TestReal (0.00s)\n\x16PASS\n"
	if string(got) != want {
		t.Fatalf("framed stream = %q, want %q", string(got), want)
	}
}

func TestParseTestFilesMatchesGoLoaderAliasAndTestMainT(t *testing.T) {
	dir := t.TempDir()
	src := `package sample

import "testing"

type T = testing.T

func TestMain(t *T) {}
func TestAlias(t *T) {}
func TestHarness(m *testing.M) {}
`
	if err := os.WriteFile(filepath.Join(dir, "alias_test.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := parseTestFiles(dir, []string{"alias_test.go"}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"TestAlias", "TestMain"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parsed tests = %v, want %v", got, want)
	}
}
