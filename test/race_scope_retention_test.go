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

func TestRaceScopeRetainsConcurrentInvocations(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the race scope runner requires a POSIX shell")
	}
	source, err := os.ReadFile("run_race_scope.sh")
	if err != nil {
		t.Fatal(err)
	}

	const point = "\ncase \"$scope\" in\n\treference)"
	const fixture = "\ncase \"$scope\" in\n" +
		" fixture-parent) run_scopes fixture-left fixture-right fixture-broken ;;\n" +
		" fixture-left|fixture-right|fixture-broken)\n" +
		"  start_job \"$run_dir/common.log\" printf '%s\\n' \"$scope\"\n" +
		"  wait \"$started_pid\"\n" +
		"  untrack_job \"$started_pid\"\n" +
		"  printf '%s\\n' \"$run_dir\" > \"$FIXTURE_ROOT/$scope\"\n" +
		"  for _ in $(seq 100); do\n" +
		"   [ ! -s \"$FIXTURE_ROOT/fixture-left\" ] || [ ! -s \"$FIXTURE_ROOT/fixture-right\" ] || [ ! -s \"$FIXTURE_ROOT/fixture-broken\" ] || exit 0\n" +
		"   sleep 0.03\n" +
		"  done\n" +
		"  exit 88 ;;\n" +
		" reference)"
	if strings.Count(string(source), point) != 1 {
		t.Fatal("could not locate the runner dispatch")
	}
	script := strings.Replace(string(source), point, fixture, 1)
	for _, relative := range []bool{false, true} {
		name := "absolute"
		if relative {
			name = "relative"
		}
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			for _, dir := range []string{"test", "retained output", "tmp", "bin"} {
				if err := os.Mkdir(filepath.Join(root, dir), 0700); err != nil {
					t.Fatal(err)
				}
			}
			write := func(path, content string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(root, path), []byte(content), 0700); err != nil {
					t.Fatal(err)
				}
			}
			write("test/run_race_scope.sh", script)
			goBin, err := exec.LookPath("go")
			if err != nil {
				t.Fatal(err)
			}
			caller := root
			target := filepath.Join(root, "retained output")
			output := target
			if relative {
				caller = filepath.Join(root, "caller")
				output = "retained output"
				target = filepath.Join(caller, output)
				if err := os.MkdirAll(target, 0700); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "bash", filepath.Join(root, "test", "run_race_scope.sh"), "fixture-parent")
			cmd.Dir = caller

			cmd.Env = append(os.Environ(), "AII_GO="+goBin, "AII_TEST_RETAIN_DIR="+output,
				"FIXTURE_ROOT="+root, "TMPDIR="+filepath.Join(root, "tmp"),
				"AII_SCOPEDECIDE_SEAM=retain-copy-fails-on=fixture-broken")
			log, err := cmd.CombinedOutput()
			exitErr, ok := err.(*exec.ExitError)
			if !ok || exitErr.ExitCode() != 1 || ctx.Err() != nil {
				t.Fatalf("expected the interrupted child to fail the parent: %v\n%s", err, log)
			}
			captures, err := os.ReadDir(target)
			if err != nil {
				t.Fatal(err)
			}
			if len(captures) != 4 {
				t.Fatalf("expected one capture per invocation, got %d:\n%s", len(captures), log)
			}
			seen := map[string]bool{}
			for _, capture := range captures {
				dir := filepath.Join(target, capture.Name())
				raw, e := os.ReadFile(filepath.Join(dir, "scope"))
				if e != nil {
					t.Fatalf("capture missing scope: %v", e)
				}
				owner := strings.TrimSpace(string(raw))
				if seen[owner] {
					t.Fatalf("duplicate capture for %s", owner)
				}
				seen[owner] = true
				_, markErr := os.Stat(filepath.Join(dir, ".retained-complete"))
				if owner == "fixture-broken" {
					if !os.IsNotExist(markErr) || !strings.Contains(string(log), dir) {
						t.Fatalf("interrupted copy has wrong completion or diagnostic: %v\n%s", markErr, log)
					}
					path, e := os.ReadFile(filepath.Join(root, owner))
					if e != nil {
						t.Fatal(e)
					}
					if preserved, e := os.ReadFile(filepath.Join(strings.TrimSpace(string(path)), "common.log")); e != nil || string(preserved) != "fixture-broken\n" {
						t.Fatalf("failed capture lost its source: %q, %v", preserved, e)
					}
					continue
				}
				if markErr != nil {
					t.Fatalf("%s failed to complete retention: %v", owner, markErr)
				}
				if owner == "fixture-parent" {
					raw, e := os.ReadFile(filepath.Join(dir, "scope-exit"))
					if e != nil || string(raw) != "1\n" {
						t.Fatalf("parent lost the child failure: %q, %v", raw, e)
					}
					continue
				}
				raw, e = os.ReadFile(filepath.Join(dir, "common.log"))
				if e != nil || string(raw) != owner+"\n" {
					t.Fatalf("%s retained another child's data: %q, %v", owner, raw, e)
				}
			}
			for _, scope := range []string{"fixture-parent", "fixture-left", "fixture-right", "fixture-broken"} {
				if !seen[scope] {
					t.Errorf("no capture for %s", scope)
				}
			}
		})
	}
}

func TestRaceScopeRetentionFailsWhenItsListCannotBeOpened(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the race scope runner requires a POSIX shell")
	}
	source, err := os.ReadFile("run_race_scope.sh")
	if err != nil {
		t.Fatal(err)
	}
	const point = "\ncase \"$scope\" in\n\treference)"
	const fixture = "\ncase \"$scope\" in\n" +
		" fixture-one)\n" +
		"  start_job \"$run_dir/common.log\" printf '%s\\n' one\n" +
		"  wait \"$started_pid\"\n" +
		"  untrack_job \"$started_pid\"\n" +
		"  printf '%s\\n' \"$run_dir\" > \"$FIXTURE_ROOT/run-dir\"\n" +
		"  exit 0 ;;\n" +
		" reference)"
	if strings.Count(string(source), point) != 1 {
		t.Fatal("could not locate the runner dispatch")
	}
	script := strings.Replace(string(source), point, fixture, 1)
	for _, c := range []struct{ name, seam string }{
		{"list lost", "retain-list-lost"},
		{"list cut by its last entry", "retain-list-cut=last"},
		{"list emptied", "retain-list-cut=all"},
		{"list kept", ""},
	} {
		lost := c.seam != ""
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			for _, dir := range []string{"test", "retained", "tmp", "bin"} {
				if err := os.Mkdir(filepath.Join(root, dir), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(root, "test", "run_race_scope.sh"), []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(root, "retained")
			var seam []string
			if lost {
				seam = []string{"AII_SCOPEDECIDE_SEAM=" + c.seam}
			}
			goBin, err := exec.LookPath("go")
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "bash", filepath.Join(root, "test", "run_race_scope.sh"), "fixture-one")
			cmd.Dir = root
			cmd.Env = append(append(os.Environ(), "AII_GO="+goBin, "AII_TEST_RETAIN_DIR="+target,
				"FIXTURE_ROOT="+root, "TMPDIR="+filepath.Join(root, "tmp")), seam...)
			log, runErr := cmd.CombinedOutput()
			if ctx.Err() != nil {
				t.Fatalf("the runner did not end: %v\n%s", runErr, log)
			}
			captures, err := os.ReadDir(target)
			if err != nil {
				t.Fatal(err)
			}
			if len(captures) != 1 {
				t.Fatalf("want one capture, got %d:\n%s", len(captures), log)
			}
			capture := filepath.Join(target, captures[0].Name())
			_, markErr := os.Stat(filepath.Join(capture, ".retained-complete"))
			raw, err := os.ReadFile(filepath.Join(root, "run-dir"))
			if err != nil {
				t.Fatalf("the fixture scope did not run: %v\n%s", err, log)
			}
			runDir := strings.TrimSpace(string(raw))
			if lost {
				if runErr == nil || !os.IsNotExist(markErr) || !strings.Contains(string(log), "test scope: incomplete diagnostic capture: "+capture) {
					t.Fatalf("a list that could not be read whole: %v, mark %v; want a failed run, no mark, and the capture named:\n%s", runErr, markErr, log)
				}
				if kept, err := os.ReadFile(filepath.Join(runDir, "common.log")); err != nil || string(kept) != "one\n" {
					t.Fatalf("the run directory was not kept with its file: %q, %v\n%s", kept, err, log)
				}
				return
			}
			if runErr != nil || markErr != nil {
				t.Fatalf("a list left in place: %v, mark %v; want a passing run and a complete capture:\n%s", runErr, markErr, log)
			}
			if copied, err := os.ReadFile(filepath.Join(capture, "common.log")); err != nil || string(copied) != "one\n" {
				t.Fatalf("the capture does not hold the expected file: %q, %v", copied, err)
			}
			if _, err := os.Lstat(runDir); !os.IsNotExist(err) {
				t.Fatalf("the run directory of a passing run is still there: %v", err)
			}
		})
	}
}
