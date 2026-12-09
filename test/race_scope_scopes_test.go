package test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestAnAggregateScopeIsHeldToTheChildrenItLaunched(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the race scope runner requires a POSIX shell")
	}
	source, err := os.ReadFile("run_race_scope.sh")
	if err != nil {
		t.Fatal(err)
	}
	const point = "\ncase \"$scope\" in\n\treference)"
	const fixture = "\ncase \"$scope\" in\n" +
		" fixture-ok) echo 'race scope fixture-ok: PASS'; exit 0 ;;\n" +
		" fixture-broken) echo 'race scope fixture-broken: FAIL'; exit 1 ;;\n" +
		" fixture-also-ok) echo 'race scope fixture-also-ok: PASS'; exit 0 ;;\n" +
		" fixture-parent) run_scopes fixture-ok fixture-broken || exit 1; echo 'race scope fixture-parent: PASS' ;;\n" +
		" fixture-good) run_scopes fixture-ok fixture-also-ok || exit 1; echo 'race scope fixture-good: PASS' ;;\n" +
		"\treference)"
	const judge = "\tscopedecide scopes \"$jobs\" \"$rs_started\" \"$run_dir\" \"$@\"\n"
	if strings.Count(string(source), point) != 1 || strings.Count(string(source), judge) != 1 {
		t.Fatal("the control could not be made: the runner no longer has the lines it changes")
	}
	script := strings.Replace(string(source), point, fixture, 1)
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go")
	}

	run := func(t *testing.T, text, scope string) (string, error) {
		root := t.TempDir()
		for _, dir := range []string{"test", "build scratch"} {
			if err := os.Mkdir(filepath.Join(root, dir), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(root, "test", "run_race_scope.sh"), []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "bash", filepath.Join(root, "test", "run_race_scope.sh"), scope)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "AII_GO="+goBin, "TMPDIR="+filepath.Join(root, "build scratch"))
		out, err := cmd.CombinedOutput()
		if ctx.Err() != nil {
			t.Fatalf("the runner did not end:\n%s", out)
		}
		return string(out), err
	}
	t.Run("a passing aggregate", func(t *testing.T) {
		out, err := run(t, script, "fixture-good")
		if err != nil || !strings.Contains(out, "race scope fixture-good: PASS") {
			t.Fatalf("a parent of two passing children, below a parent with a space: %v, want a pass:\n%s", err, out)
		}
	})
	t.Run("as launched", func(t *testing.T) {
		out, err := run(t, script, "fixture-parent")
		if err == nil || strings.Contains(out, "race scope fixture-parent: PASS") ||
			!strings.Contains(out, "=== SCOPE fixture-ok (ok)") || !strings.Contains(out, "=== SCOPE fixture-broken (FAILED)") {
			t.Fatalf("a parent with a failed child: %v, want a failure naming it:\n%s", err, out)
		}
	})
	t.Run("the passing row in place of the failed one", func(t *testing.T) {
		cut := strings.Replace(script, judge, "\tok_row=$(head -n 3 \"$jobs\") && printf '%s\\n%s\\n' \"$ok_row\" \"$ok_row\" > \"$jobs\" || exit 9\n"+judge, 1)
		out, err := run(t, cut, "fixture-parent")
		if err == nil || strings.Contains(out, "race scope fixture-parent: PASS") || !strings.Contains(out, "as it was started") {
			t.Fatalf("a parent whose job file named the passing child twice: %v, want the row refused and no PASS:\n%s", err, out)
		}
	})
}

func TestTheScopeNamesAreReadBeforeAnyScopeStarts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the race scope runner requires a POSIX shell")
	}
	source, err := os.ReadFile("run_race_scope.sh")
	if err != nil {
		t.Fatal(err)
	}
	const stub = "\nrun_scopes() {\n"
	const producer = "\t\tprintf '%s\\n' \"${package##*/}\" || return 1\n"
	if strings.Count(string(source), stub) != 1 || strings.Count(string(source), producer) != 1 {
		t.Fatal("the control could not be made: the runner no longer has the lines it changes")
	}
	stubbed := strings.Replace(string(source), stub, "\nrun_scopes() { echo \"SCOPES STARTED $*\"; return 0; }\nrun_scopes_real() {\n", 1)
	failing := strings.Replace(stubbed, producer, "\t\tprintf '%s\\n' \"${package##*/}\"; return 1\n", 1)
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go")
	}
	run := func(t *testing.T, text string) (string, error) {
		root := t.TempDir()
		for _, dir := range []string{"test", "build scratch"} {
			if err := os.Mkdir(filepath.Join(root, dir), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(root, "test", "run_race_scope.sh"), []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "bash", filepath.Join(root, "test", "run_race_scope.sh"), "parallel")
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "AII_GO="+goBin, "TMPDIR="+filepath.Join(root, "build scratch"))
		out, err := cmd.CombinedOutput()
		if ctx.Err() != nil {
			t.Fatalf("the runner did not end:\n%s", out)
		}
		return string(out), err
	}
	t.Run("the producer whole", func(t *testing.T) {
		out, err := run(t, stubbed)
		want := "SCOPES STARTED app dashboard identity store pluginhost updates witness plugincatalog memory rest"
		if err != nil || !strings.Contains(out, want) || !strings.Contains(out, "race scope parallel: PASS") {
			t.Fatalf("parallel with its scope names whole: %v, want %q and a PASS:\n%s", err, want, out)
		}
	})
	t.Run("the producer fails after one name", func(t *testing.T) {
		out, err := run(t, failing)
		if err == nil || strings.Contains(out, "SCOPES STARTED") || strings.Contains(out, ": PASS") {
			t.Fatalf("parallel with a scope-name producer that failed: %v, want an error before any scope starts:\n%s", err, out)
		}
	})
}
