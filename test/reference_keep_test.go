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

func TestTheReferenceRunnerAndTheGateKeepWhatANestedStageLeft(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test/gate.sh is a POSIX shell script")
	}
	for _, tool := range []string{"sh", "bash", "git", "python3"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s", tool)
		}
	}
	const fakeGo = `#!/bin/sh
case "$1" in
  version) echo 'go version reference-keep-fixture'; exit 0 ;;
  list) if [ "$2" = ./... ]; then echo fake/internal/other; else echo "fake/${2#./}"; fi; exit 0 ;;
esac
case " $* " in *" -list "*) printf 'TestAlpha\nok  fake 0s\n'; exit 0 ;; esac
printf '%s\n' "$TMPDIR" >> "$FIXTURE_RECORD" || exit 9
case "${FIXTURE_CASE:-}" in
  fail-leave|pass-leave|pass-nomarker) mkdir -p "$TMPDIR/handed-home" && printf x > "$TMPDIR/handed-home/sentinel" || exit 9 ;;
  pass-clean|pass-nomarker-empty) ;;
  *) exit 8 ;;
esac
if [ "$FIXTURE_CASE" = pass-nomarker ] || [ "$FIXTURE_CASE" = pass-nomarker-empty ]; then
  d=$(dirname "$TMPDIR")
  [ "$(basename "$TMPDIR")" = tmp ] || d=$(dirname "$d")
  rm -f "$d/.aii-race-scope" || exit 9
fi
names=
for arg in "$@"; do case "$arg" in '^('*')$') names=${arg#??}; names=${names%??} ;; esac; done
for name in $(printf '%s' "$names" | tr '|' ' '); do printf '=== RUN   %s\n--- PASS: %s (0.01s)\n' "$name" "$name"; done
[ "$1" != test ] || printf 'PASS\nok  \tfake\t0.010s\n'
case "$FIXTURE_CASE" in fail-leave) exit 1 ;; *) exit 0 ;; esac
`
	runner, err := os.ReadFile("run_race_scope.sh")
	if err != nil {
		t.Fatal(err)
	}

	const sweep = "\nsweep_strays() {\n"
	if strings.Count(string(runner), sweep) != 1 {
		t.Fatalf("run_race_scope.sh no longer opens sweep_strays as this control expects")
	}
	quietRunner := strings.Replace(string(runner), sweep, "\nsweep_strays() {\n\treturn 0 # replaced by reference_keep_test.go\n", 1)
	fixture := func(t *testing.T) (root, state, tmpParent string) {
		t.Helper()

		base, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		root, state, tmpParent = filepath.Join(base, "repo"), filepath.Join(base, "state"), filepath.Join(base, "gtmp")
		for _, d := range []string{root, state, tmpParent} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		for _, name := range []string{"gate.sh", "gate-lock.sh", "toolchain.sh", "gate_space.py", "gate_space.json", "evidence-seal.sh"} {
			raw, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			write(t, root, "test/"+name, string(raw))
			if err := os.Chmod(filepath.Join(root, "test", name), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		write(t, root, "test/run_race_scope.sh", quietRunner)
		if err := os.Chmod(filepath.Join(root, "test", "run_race_scope.sh"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(state, "go"), []byte(fakeGo), 0o755); err != nil {
			t.Fatal(err)
		}
		git(t, root, "init", "-q")
		git(t, root, "add", "-A")
		git(t, root, "commit", "-qm", "fixture")
		return root, state, tmpParent
	}
	baseEnv := func() []string {
		var env []string
		for _, kv := range os.Environ() {
			if strings.HasPrefix(kv, "AII_PRIVATE_TERMS=") || strings.HasPrefix(kv, "AII_GATE_") || strings.HasPrefix(kv, "GATE_ONLY=") ||
				strings.HasPrefix(kv, "EVIDENCE_DIR=") || strings.HasPrefix(kv, "AII_RACE_SCOPE_CHAIN=") || strings.HasPrefix(kv, "AII_TEST_RETAIN_DIR=") ||
				strings.HasPrefix(kv, "AII_TEST_SHARDS=") || strings.HasPrefix(kv, "TMPDIR=") || strings.HasPrefix(kv, "FIXTURE_") ||
				strings.HasPrefix(kv, "XDG_RUNTIME_DIR=") {
				continue
			}
			env = append(env, kv)
		}
		return env
	}

	runGate := func(t *testing.T, only, root, state, tmpParent, kase, record string) (string, error) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
		defer cancel()

		cmd := gateCommand(t, ctx, root, tmpParent, append(baseEnv(), "AII_GO="+filepath.Join(state, "go"), "GATE_ONLY="+only, "AII_TEST_SHARDS=1",
			"AII_GATE_LOCK="+filepath.Join(state, "fixture.lock"), "XDG_RUNTIME_DIR="+t.TempDir(), "FIXTURE_CASE="+kase, "FIXTURE_RECORD="+record))
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	runRunner := func(t *testing.T, scope, root, state, tmpParent, kase, record string) (string, error) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, "bash", "test/run_race_scope.sh", scope)
		cmd.Dir = root
		cmd.Env = append(baseEnv(), "AII_GO="+filepath.Join(state, "go"), "TMPDIR="+tmpParent, "AII_TEST_SHARDS=1", "FIXTURE_CASE="+kase, "FIXTURE_RECORD="+record)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	type scratch struct{ tmp, runDir, job string }
	scratches := func(t *testing.T, record, out string) []scratch {
		t.Helper()
		raw, err := os.ReadFile(record)
		if err != nil {
			t.Fatalf("the stand-in suite never ran: %v\n%s", err, out)
		}
		var got []scratch
		for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			switch {
			case filepath.Base(line) == "tmp":
				got = append(got, scratch{line, filepath.Dir(line), "tmp"})
			case strings.HasPrefix(filepath.Base(line), "job.") && filepath.Base(filepath.Dir(line)) == "tmp":
				got = append(got, scratch{line, filepath.Dir(filepath.Dir(line)), filepath.Base(line)})
			default:
				t.Fatalf("the stand-in's TMPDIR %q is not a runner's scratch folder", line)
			}
		}
		return got
	}

	below := func(t *testing.T, parent, p string) string {
		t.Helper()
		rel, err := filepath.Rel(parent, p)
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			t.Fatalf("%s is not below %s", p, parent)
		}
		return filepath.Join(parent, strings.Split(rel, string(filepath.Separator))[0])
	}
	hasLine := func(out, line string) bool {
		for _, l := range strings.Split(out, "\n") {
			if l == line {
				return true
			}
		}
		return false
	}
	keptAfterFailure := func(runDir string) string {
		return "test scope: kept " + runDir + ": the run did not succeed (exit 1), so a folder a test handed over may be below it; root removes nothing recursively above it"
	}
	keptAfterSuccess := func(runDir, jobs string) string {
		return "test scope: kept " + runDir + ": after a run that succeeded, the scratch folder of " + jobs + " did not go by rmdir; root removes nothing recursively above a folder a test may have handed over"
	}
	sentinelsStand := func(t *testing.T, got []scratch, out string) {
		t.Helper()
		for _, s := range got {
			b, err := os.ReadFile(filepath.Join(s.tmp, "handed-home", "sentinel"))
			if err != nil || string(b) != "x" {
				t.Fatalf("the sentinel left in %s is gone or changed (%q, %v):\n%s", s.tmp, b, err, out)
			}
		}
	}
	entries := func(t *testing.T, dir string) []string {
		t.Helper()
		es, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, e := range es {
			names = append(names, e.Name())
		}
		return names
	}

	t.Run("reference alone, a nested stage leaves a folder and fails", func(t *testing.T) {
		root, state, tmpParent := fixture(t)
		record := filepath.Join(t.TempDir(), "record")
		out, err := runRunner(t, "reference", root, state, tmpParent, "fail-leave", record)
		got := scratches(t, record, out)
		if len(got) != 1 || got[0].job != "tmp" || filepath.Dir(got[0].runDir) != tmpParent || err == nil || !hasLine(out, keptAfterFailure(got[0].runDir)) {
			t.Fatalf("want one reference scratch folder below %s and the runner failing with its keep line (%v, %+v):\n%s", tmpParent, err, got, out)
		}
		sentinelsStand(t, got, out)
	})
	t.Run("reference alone, a nested stage leaves a folder and exits 0", func(t *testing.T) {
		root, state, tmpParent := fixture(t)
		record := filepath.Join(t.TempDir(), "record")
		out, err := runRunner(t, "reference", root, state, tmpParent, "pass-leave", record)
		got := scratches(t, record, out)
		if len(got) != 1 || filepath.Dir(got[0].runDir) != tmpParent || err == nil || !hasLine(out, keptAfterSuccess(got[0].runDir, "tmp (reference.log)")) {
			t.Fatalf("want the runner to fail with its keep line though the suite exited 0 (%v, %+v):\n%s", err, got, out)
		}
		sentinelsStand(t, got, out)
	})

	t.Run("reference alone, the marker is gone and a nested stage exits 0", func(t *testing.T) {
		root, state, tmpParent := fixture(t)
		record := filepath.Join(t.TempDir(), "record")
		out, err := runRunner(t, "reference", root, state, tmpParent, "pass-nomarker", record)
		got := scratches(t, record, out)
		want := "test scope: kept " + got[0].runDir + ": its marker is gone, so it is not known to be this run's directory; root removes nothing recursively in it"
		if len(got) != 1 || filepath.Dir(got[0].runDir) != tmpParent || err == nil || !hasLine(out, want) {
			t.Fatalf("want the runner to fail with %q (%v, %+v):\n%s", want, err, got, out)
		}
		sentinelsStand(t, got, out)
	})

	t.Run("reference alone, the marker is gone and a nested stage leaves nothing", func(t *testing.T) {
		root, state, tmpParent := fixture(t)
		record := filepath.Join(t.TempDir(), "record")
		out, err := runRunner(t, "reference", root, state, tmpParent, "pass-nomarker-empty", record)
		got := scratches(t, record, out)
		want := "test scope: kept " + got[0].runDir + ": its marker is gone, so it is not known to be this run's directory; root removes nothing recursively in it"
		if len(got) != 1 || filepath.Dir(got[0].runDir) != tmpParent || err == nil || !hasLine(out, want) {
			t.Fatalf("want the runner to fail with %q (%v, %+v):\n%s", want, err, got, out)
		}
		if _, err := os.Stat(got[0].runDir); err != nil {
			t.Fatalf("the run directory was not kept: %v", err)
		}
	})
	t.Run("reference alone, a nested stage leaves nothing", func(t *testing.T) {
		root, state, tmpParent := fixture(t)
		record := filepath.Join(t.TempDir(), "record")
		out, err := runRunner(t, "reference", root, state, tmpParent, "pass-clean", record)
		got := scratches(t, record, out)
		if err != nil || len(got) != 1 || filepath.Dir(got[0].runDir) != tmpParent {
			t.Fatalf("want the runner to pass with its run directory below %s (%v, %+v):\n%s", tmpParent, err, got, out)
		}
		if left := entries(t, tmpParent); len(left) != 0 {
			t.Fatalf("the runner left %v in %s", left, tmpParent)
		}
	})

	t.Run("scope app alone, a nested stage leaves a folder and fails", func(t *testing.T) {
		root, state, tmpParent := fixture(t)
		record := filepath.Join(t.TempDir(), "record")
		out, err := runRunner(t, "app", root, state, tmpParent, "fail-leave", record)
		got := scratches(t, record, out)
		if len(got) == 0 || got[0].job == "tmp" || filepath.Dir(got[0].runDir) != tmpParent || err == nil || !hasLine(out, keptAfterFailure(got[0].runDir)) {
			t.Fatalf("want job scratch folders below one run directory in %s and the runner failing with its keep line (%v, %+v):\n%s", tmpParent, err, got, out)
		}
		sentinelsStand(t, got, out)
	})
	t.Run("scope app alone, a nested stage leaves a folder and exits 0", func(t *testing.T) {
		root, state, tmpParent := fixture(t)
		record := filepath.Join(t.TempDir(), "record")
		out, err := runRunner(t, "app", root, state, tmpParent, "pass-leave", record)
		got := scratches(t, record, out)
		if len(got) == 0 || got[0].job == "tmp" || err == nil {
			t.Fatalf("want the runner to fail though every shard exited 0 (%v, %+v):\n%s", err, got, out)
		}
		var jobs []string
		for _, s := range got {
			if s.runDir != got[0].runDir {
				t.Fatalf("the scratch folders are below more than one run directory: %+v", got)
			}
			jobs = append(jobs, s.job)
		}
		line := ""
		for _, l := range strings.Split(out, "\n") {
			if strings.HasPrefix(l, "test scope: kept "+got[0].runDir+": after a run that succeeded, the scratch folder of ") {
				line = l
			}
		}
		for _, j := range jobs {
			if !strings.Contains(line, " "+j+" (") {
				t.Fatalf("the runner's keep line does not name %s: %q\n%s", j, line, out)
			}
		}
		sentinelsStand(t, got, out)
	})
	t.Run("scope app alone, a nested stage leaves nothing", func(t *testing.T) {
		root, state, tmpParent := fixture(t)
		record := filepath.Join(t.TempDir(), "record")
		out, err := runRunner(t, "app", root, state, tmpParent, "pass-clean", record)
		got := scratches(t, record, out)
		if err != nil || len(got) == 0 || filepath.Dir(got[0].runDir) != tmpParent {
			t.Fatalf("want the runner to pass (%v, %+v):\n%s", err, got, out)
		}
		if left := entries(t, tmpParent); len(left) != 0 {
			t.Fatalf("the runner left %v in %s", left, tmpParent)
		}
	})

	for _, only := range []string{"suite", "scope"} {
		for _, kase := range []string{"fail-leave", "pass-leave", "pass-nomarker"} {
			t.Run("gate "+only+", a nested stage leaves a folder ("+kase+")", func(t *testing.T) {
				root, state, tmpParent := fixture(t)
				record := filepath.Join(t.TempDir(), "record")
				out, err := runGate(t, only, root, state, tmpParent, kase, record)
				got := scratches(t, record, out)
				gateRoot := below(t, tmpParent, got[0].tmp)
				if !strings.HasPrefix(filepath.Base(gateRoot), "aiig.") {
					t.Fatalf("the scratch folder %s is not below a gate root in %s", got[0].tmp, tmpParent)
				}
				want := "gate: kept " + gateRoot + ": the " + only + " stage did not end in success, so a folder it handed over may be in it, and it is not removed recursively"
				if err == nil || strings.Contains(out, "GATE_RESULT_PASS") || !hasLine(out, want) {
					t.Fatalf("want the gate to fail with %q (%v):\n%s", want, err, out)
				}
				for _, s := range got {
					if below(t, tmpParent, s.tmp) != gateRoot {
						t.Fatalf("scratch folders below more than one gate root: %+v", got)
					}
				}
				if roots := entries(t, tmpParent); !containsOnlyOneRoot(roots, filepath.Base(gateRoot)) {
					t.Fatalf("want one kept gate root in %s, found %v", tmpParent, roots)
				}
				sentinelsStand(t, got, out)
			})
		}
		t.Run("gate "+only+", a nested stage leaves nothing", func(t *testing.T) {
			root, state, tmpParent := fixture(t)
			record := filepath.Join(t.TempDir(), "record")
			out, err := runGate(t, only, root, state, tmpParent, "pass-clean", record)
			got := scratches(t, record, out)
			if err != nil || !strings.Contains(out, "GATE_RESULT_PASS") || strings.Contains(out, "gate: kept ") || strings.Contains(out, "test scope: kept ") {
				t.Fatalf("want a passing gate that keeps nothing: %v\n%s", err, out)
			}
			if !strings.HasPrefix(filepath.Base(below(t, tmpParent, got[0].tmp)), "aiig.") {
				t.Fatalf("the scratch folder %s was not below a gate root in %s", got[0].tmp, tmpParent)
			}
			for _, name := range entries(t, tmpParent) {
				if strings.HasPrefix(name, "aiig.") {
					t.Fatalf("the gate left its root %s in %s", name, tmpParent)
				}
			}
		})
	}
}

func containsOnlyOneRoot(names []string, root string) bool {
	n := 0
	for _, name := range names {
		if strings.HasPrefix(name, "aiig.") {
			if name != root {
				return false
			}
			n++
		}
	}
	return n == 1
}
