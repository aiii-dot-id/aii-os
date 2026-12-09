package test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// A SCOPE THAT PASSED WITH A RELEASE-CRITICAL TEST SKIPPED DID NOT PASS. The
// real runner, the real report and a list, in a module of three tests: one
// the list requires here, one that skips with a reason, one that passes.
// While the required test runs the scope passes and prints what skipped and
// why; when it skips, or is not there, the scope fails and names it.
func TestAScopeFailsWhenAReleaseCriticalTestDidNotRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("host shell runner")
	}
	goBin := os.Getenv("AII_GO")
	if goBin == "" {
		var err error
		if goBin, err = exec.LookPath("go"); err != nil {
			t.Skip("no Go toolchain")
		}
	}
	skipWhereRaceCannotRun(t, goBin)
	root := t.TempDir()
	put := func(path string, content []byte) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, path)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, path), content, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	copyIn := func(path, from string) {
		t.Helper()
		b, err := os.ReadFile(from)
		if err != nil {
			t.Fatal(err)
		}
		put(path, b)
	}
	put("go.mod", []byte("module fixture\n\ngo 1.24\n"))
	runner, err := os.ReadFile("run_race_scope.sh")
	if err != nil {
		t.Fatal(err)
	}
	// Every source file of the report, its test files aside: the program
	// may be more than one file (its regular-file read is two).
	reportFiles, err := os.ReadDir("skipreport")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range reportFiles {
		if n := e.Name(); strings.HasSuffix(n, ".go") && !strings.HasSuffix(n, "_test.go") {
			copyIn("test/skipreport/"+n, "skipreport/"+n)
		}
	}
	put("test/release_critical.txt", []byte("internal/app TestNeeded linux darwin windows\n"))
	fixture := func(needed string) {
		put("internal/app/fixture_test.go", []byte(`package app
import "testing"
`+needed+`
func TestElsewhere(t *testing.T) { t.Skip("only where there is a second disk") }
func TestPlain(t *testing.T) {}
`))
	}
	// exitOf is a run's exit: 0, the runner's own, or -1 for one that did
	// not exit.
	exitOf := func(err error) int {
		var ee *exec.ExitError
		if err == nil {
			return 0
		} else if errors.As(err, &ee) {
			return ee.ExitCode()
		}
		return -1
	}
	// run runs the runner, or SCRIPT in its place when one is given.
	// The runner builds the report from the fixture's own copy of its
	// source, with the real go: AII_SKIPREPORT, the suite's built copy, is
	// not handed on, unless a case names one.
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "AII_SKIPREPORT=") {
			env = append(env, kv)
		}
	}
	extra := []string(nil)
	run := func(script ...string) (string, error) {
		text := runner
		if len(script) == 1 {
			text = []byte(script[0])
		}
		put("test/run_race_scope.sh", text)
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, "sh", "test/run_race_scope.sh", "app")
		cmd.Dir = root
		cmd.Env = append(append(append(env, "GOTOOLCHAIN=local", "GOWORK=off", "GOFLAGS=", "AII_GO="+goBin, "AII_TEST_SHARDS=2"), extra...), nestedScopeTMPDIR(t))
		out, err := cmd.CombinedOutput()
		if ctx.Err() != nil {
			t.Fatalf("the runner timed out:\n%s", out)
		}
		return string(out), err
	}

	fixture(`func TestNeeded(t *testing.T) {}`)
	out, err := run()
	if err != nil {
		t.Fatalf("a scope whose required test ran was refused: %v\n%s", err, out)
	}
	for _, want := range []string{
		"=== SKIPS scope=app ===",
		"SKIPPED fixture/internal/app TestElsewhere: only where there is a second disk",
		"release-critical tests: every one required on " + runtime.GOOS + " ran and passed",
		"race scope app: PASS",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("a passing scope did not print %q:\n%s", want, out)
		}
	}

	// The report is run directly, so its own exits reach the scope's caller
	// : 2 for a list of logs it
	// cannot read, before it reports anything, and 1 below for a required
	// test that did not run and pass.
	const before = "\treport_skips \"$short_scope\" -elsewhere \"$elsewhere_ref\" -run \"$run_dir_id\" -logs \"$scope_logs_ref\" || return\n"
	if strings.Count(string(runner), before) != 1 {
		t.Fatal("the control could not be made: the runner no longer has the line it changes")
	}
	out, err = run(strings.Replace(string(runner), before, "\trm \"$plan/scope-logs\" || exit 9\n"+before, 1))
	if exitOf(err) != 2 || !strings.Contains(out, "skipreport: ") || strings.Contains(out, "race scope app: PASS") {
		t.Fatalf("a scope whose list of logs was gone before its report: exit %d, want 2 from the report:\n%s", exitOf(err), out)
	}

	// A report the caller's environment names as rs_bin is not this run's
	// the runner still builds its own, and passes.
	extra = []string{"rs_bin=" + filepath.Join(root, "no-such-report")}
	out, err = run()
	extra = nil
	if err != nil || !strings.Contains(out, "release-critical tests: every one required on "+runtime.GOOS+" ran and passed") {
		t.Fatalf("a scope whose environment carried rs_bin: %v, want its own report and a pass:\n%s", err, out)
	}

	// A built copy named by a relative path is refused with 2, as the gate
	// refuses its helpers.
	extra = []string{"AII_SKIPREPORT=skipreport"}
	out, err = run()
	extra = nil
	if exitOf(err) != 2 || !strings.Contains(out, "test scope: AII_SKIPREPORT names 'skipreport', not an absolute path") {
		t.Fatalf("a scope handed a skip report by a relative name: exit %d, want 2:\n%s", exitOf(err), out)
	}

	fixture(`func TestNeeded(t *testing.T) { t.Skip("the rig skips itself here") }`)
	out, err = run()
	if exitOf(err) != 1 {
		t.Fatalf("a scope with its required test skipped: exit %d, want 1:\n%s", exitOf(err), out)
	}
	if !strings.Contains(out, "RELEASE_CRITICAL_SKIPPED internal/app TestNeeded: the rig skips itself here") || strings.Contains(out, "race scope app: PASS") {
		t.Errorf("the refusal does not name the skipped test and its reason, or the scope still said PASS:\n%s", out)
	}

	// G1 (C5): the tests given elsewhere are the package's own sealed list,
	// held by the digest the manifest names, whose ref the runner hands the
	// report. A line added to that file once its writer was done excused
	// the skipped required test at the commit before (a plain file the
	// report read as it stood, and the scope passed); now the report refuses
	// it with 2, and the scope does not pass.
	const shardsLine = "\tshards=$(shards_for \"$short_scope\")\n"
	if strings.Count(string(runner), shardsLine) != 1 {
		t.Fatal("the control could not be made: the runner no longer has the line it changes")
	}
	out, err = run(strings.Replace(string(runner), shardsLine, "\tprintf 'internal/app TestNeeded\\n' >> \"$plan/elsewhere\" || exit 9\n"+shardsLine, 1))
	if exitOf(err) != 2 || !strings.Contains(out, "its digest is") || strings.Contains(out, "race scope app: PASS") {
		t.Fatalf("a scope whose list of tests given elsewhere had a line added: exit %d, want 2 from the report:\n%s", exitOf(err), out)
	}

	fixture(`func TestRenamed(t *testing.T) {}`)
	out, err = run()
	if exitOf(err) != 1 {
		t.Fatalf("a scope with its required test gone: exit %d, want 1:\n%s", exitOf(err), out)
	}
	if !strings.Contains(out, "RELEASE_CRITICAL_MISSING internal/app TestNeeded: the package ran and this test did not") {
		t.Errorf("the refusal does not say the required test did not run:\n%s", out)
	}
}
