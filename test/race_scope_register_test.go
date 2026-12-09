package test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestRetentionKeepsEachRegisteredJobByItsPathBelowTheRunFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the race scope runner requires a POSIX shell")
	}
	source, err := os.ReadFile("run_race_scope.sh")
	if err != nil {
		t.Fatal(err)
	}
	const point = "\ncase \"$scope\" in\n\treference)"
	const fixture = "\ncase \"$scope\" in\n" +
		" fixture-pair)\n" +
		"  mkdir \"$run_dir/browser-0\" \"$run_dir/browser-1\" \"$run_dir/browser-2\"\n" +
		"  start_job \"$run_dir/browser-0/listed.list.out\" sh -c 'echo zero; exit 3'\n" +
		"  wait \"$started_pid\" || :\n" +
		"  untrack_job \"$started_pid\"\n" +
		"  start_job \"$run_dir/browser-1/listed.list.out\" sh -c 'echo one; exit 5'\n" +
		"  wait \"$started_pid\" || :\n" +
		"  untrack_job \"$started_pid\"\n" +
		"  printf '%s\\n' lookalike > \"$run_dir/browser-2/listed.list.out\"\n" +
		"  printf '%s\\n' \"$run_dir\" > \"$FIXTURE_ROOT/run-dir\"\n" +
		"  exit 0 ;;\n" +
		" reference)"
	if strings.Count(string(source), point) != 1 {
		t.Fatal("could not locate the runner dispatch")
	}
	script := strings.Replace(string(source), point, fixture, 1)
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
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "bash", filepath.Join(root, "test", "run_race_scope.sh"), "fixture-pair")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "AII_GO="+goBin, "AII_TEST_RETAIN_DIR="+target,
		"FIXTURE_ROOT="+root, "TMPDIR="+filepath.Join(root, "tmp"))
	log, runErr := cmd.CombinedOutput()
	if ctx.Err() != nil || runErr != nil {
		t.Fatalf("the runner over the fixture: %v (%v); want it to pass:\n%s", runErr, ctx.Err(), log)
	}
	captures, err := os.ReadDir(target)
	if err != nil || len(captures) != 1 {
		t.Fatalf("want one capture, got %v (%v):\n%s", captures, err, log)
	}
	capture := filepath.Join(target, captures[0].Name())
	if _, err := os.Stat(filepath.Join(capture, ".retained-complete")); err != nil {
		t.Fatalf("the capture is not marked complete: %v\n%s", err, log)
	}
	sum := func(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }
	for _, want := range []struct{ name, body string }{
		{"browser-0/listed.list.out", "zero\n"},
		{"browser-0/listed.list.out.rc", "3 " + sum("zero\n") + "\n"},
		{"browser-1/listed.list.out", "one\n"},
		{"browser-1/listed.list.out.rc", "5 " + sum("one\n") + "\n"},
	} {
		if raw, err := os.ReadFile(filepath.Join(capture, want.name)); err != nil || string(raw) != want.body {
			t.Errorf("the capture's %s is %q (%v), want %q", want.name, raw, err, want.body)
		}
	}
	if _, err := os.Lstat(filepath.Join(capture, "browser-2")); !os.IsNotExist(err) {
		t.Errorf("the capture holds browser-2, which no job wrote (%v)", err)
	}
	if _, err := os.Lstat(filepath.Join(capture, "listed.list.out")); !os.IsNotExist(err) {
		t.Errorf("the capture holds a listed.list.out at its top, which no job wrote there (%v)", err)
	}
	raw, err := os.ReadFile(filepath.Join(root, "run-dir"))
	if err != nil {
		t.Fatalf("the fixture scope did not run: %v\n%s", err, log)
	}
	if _, err := os.Lstat(strings.TrimSpace(string(raw))); !os.IsNotExist(err) {
		t.Errorf("the run folder of a passing run is still there: %v", err)
	}
}
