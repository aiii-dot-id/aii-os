package test

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestTheScopeTakesTheUnprivilegedRecordOnlyAsAnArgument(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the race scope runner requires a POSIX shell")
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	runner, err := filepath.Abs("run_race_scope.sh")
	if err != nil {
		t.Fatal(err)
	}
	run := func(t *testing.T, tmpdir string, args ...string) (string, int) {
		t.Helper()
		cmd := exec.Command("bash", append([]string{runner}, args...)...)
		var env []string
		for _, kv := range os.Environ() {
			if !strings.HasPrefix(kv, "TMPDIR=") {
				env = append(env, kv)
			}
		}
		cmd.Env = append(env, "TMPDIR="+tmpdir)
		out, err := cmd.CombinedOutput()
		code := 0
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		return string(out), code
	}
	const closing = "unprivileged: PASS 28 top-level tests / 32 required entries across 8 packages, 0 skipped\n"
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte(closing)))
	record := func(t *testing.T, dir string) string {
		t.Helper()
		p := filepath.Join(dir, "unprivileged.record")
		if err := os.WriteFile(p, []byte(closing), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	t.Run("a record in the run's TMPDIR is taken", func(t *testing.T) {
		tmp := t.TempDir()
		out, code := run(t, tmp, "--answered", record(t, tmp), sum, "self-test")
		if code != 0 || !strings.Contains(out, "race scope self-test: PASS") {
			t.Fatalf("exit %d:\n%s", code, out)
		}
	})
	t.Run("a record that is not there ends the run", func(t *testing.T) {
		tmp := t.TempDir()
		out, code := run(t, tmp, "--answered", filepath.Join(tmp, "absent"), sum, "self-test")
		if code == 0 || !strings.Contains(out, "test scope: the unprivileged record "+filepath.Join(tmp, "absent")+" cannot be read") {
			t.Fatalf("exit %d:\n%s", code, out)
		}
	})

	t.Run("a record changed after gatetmp's check ends the run", func(t *testing.T) {
		tmp := t.TempDir()
		p := record(t, tmp)
		if err := os.WriteFile(p, []byte("unprivileged: PASS ./internal/updates TestPlanted\n"+closing), 0o600); err != nil {
			t.Fatal(err)
		}
		out, code := run(t, tmp, "--answered", p, sum, "self-test")
		if code == 0 || !strings.Contains(out, "cannot be read as test/gatetmp took it") || !strings.Contains(out, "its digest is") || strings.Contains(out, "race scope self-test: PASS") {
			t.Fatalf("exit %d:\n%s", code, out)
		}
	})
	t.Run("a record below no folder of the run's TMPDIR ends the run", func(t *testing.T) {
		tmp, elsewhere := t.TempDir(), t.TempDir()
		p := record(t, elsewhere)
		out, code := run(t, tmp, "--answered", p, sum, "self-test")
		if code == 0 || !strings.Contains(out, "is not at or above this run's TMPDIR") {
			t.Fatalf("exit %d:\n%s", code, out)
		}
	})
	t.Run("an --answered with no scope or no digest is refused", func(t *testing.T) {
		tmp := t.TempDir()
		for _, args := range [][]string{{"--answered", record(t, tmp), sum}, {"--answered", record(t, tmp), "self-test"}} {
			out, code := run(t, tmp, args...)
			if code != 2 || !strings.Contains(out, "--answered takes a record, its digest and a scope") {
				t.Fatalf("%q: exit %d:\n%s", args, code, out)
			}
		}
	})
	t.Run("a digest that is not one ends the run", func(t *testing.T) {
		tmp := t.TempDir()
		out, code := run(t, tmp, "--answered", record(t, tmp), "", "self-test")
		if code == 0 || !strings.Contains(out, "not 64 lowercase hex") {
			t.Fatalf("exit %d:\n%s", code, out)
		}
	})

	src, err := os.ReadFile(runner)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`answered=$(scopedecide answered "$answered_arg" "$answered_sha" "${TMPDIR:-/tmp}") || exit 1`,
		`set -- -answered "$answered" "$@"`,
		`-critical "$script_dir/release_critical.txt" "$@"`,
		`"$script_dir/run_race_scope.sh" --answered "$answered_arg" "$answered_sha" "$child_scope"`,
	} {
		if strings.Count(string(src), want) != 1 {
			t.Errorf("test/run_race_scope.sh does not pass the record on as %q", want)
		}
	}
	if strings.Contains(string(src), "${answered:+") {
		t.Error("test/run_race_scope.sh tests the record's ref for being empty")
	}
	if strings.Contains(string(src), "AII_RACE_SCOPE_ANSWERED") {
		t.Error("test/run_race_scope.sh reads the record from an environment variable")
	}
}
