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

// The release gate fails closed when AII_PRIVATE_TERMS is unset, missing,
// not a regular file, or unreadable, and refuses a scope run in which
// TestNoPrivateTermInTheTree skipped or did not pass.
func TestGateFailsClosedOnMissingOrUnreadablePrivateTerms(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test/gate.sh is a POSIX shell script")
	}
	for _, tool := range []string{"sh", "git"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s", tool)
		}
	}

	makeFixture := func(t *testing.T, base string) (root, state, evidence, tmpParent string) {
		t.Helper()
		root = filepath.Join(base, "repo")
		state = filepath.Join(base, "state")
		evidence = filepath.Join(base, "evidence")
		tmpParent = filepath.Join(base, "gtmp")
		for _, d := range []string{root, state, evidence, tmpParent} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		// A release gate checks that its temporary root's tool is built from
		// the tree's own source, so the fixture carries it.
		if raw, err := os.ReadFile(filepath.Join("gatetmp", "main.go")); err != nil {
			t.Fatal(err)
		} else {
			write(t, root, "test/gatetmp/main.go", string(raw))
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
		scopeStub := `#!/bin/sh
case "${FIXTURE_VERDICT:-}:$1" in
  conflict:parallel|conflict:reference)
    printf '%s\n' '--- PASS: TestNoPrivateTermInTheTree (0.01s)' '--- FAIL: TestNoPrivateTermInTheTree (0.01s)'
    exit 0 ;;
  wrong:parallel|wrong:reference)
    echo '--- PASS: TestNoPrivateTermInTheTreeOther (0.01s)'
    exit 0 ;;
  child_error:parallel|child_error:reference)
    echo '--- PASS: TestNoPrivateTermInTheTree (0.01s)'
    exit 17 ;;
esac
case "$1" in
  parallel)
    if [ -n "${FIXTURE_ENV_OUT:-}" ]; then
      printf '%s\n' "${AII_PRIVATE_TERMS:-}" > "$FIXTURE_ENV_OUT"
    fi
    case "${FIXTURE_SCOPE_MODE:-pass}" in
      pass)
        printf '=== RUN   TestNoPrivateTermInTheTree\n--- PASS: TestNoPrivateTermInTheTree (0.01s)\nPASS\nok  \tgithub.com/aiii-dot-id/aii-os/test\t0.020s\nrace scope parallel: PASS\n'
        ;;
      skip)
        printf '=== RUN   TestNoPrivateTermInTheTree\n--- SKIP: TestNoPrivateTermInTheTree (0.00s)\nPASS\nok  \tgithub.com/aiii-dot-id/aii-os/test\t0.020s\nSKIPPED github.com/aiii-dot-id/aii-os/test TestNoPrivateTermInTheTree: unreadable\nrace scope parallel: PASS\n'
        ;;
      missing_pass)
        printf '=== RUN   TestOther\n--- PASS: TestOther (0.01s)\nPASS\nok  \tgithub.com/aiii-dot-id/aii-os/test\t0.020s\nrace scope parallel: PASS\n'
        ;;
      empty)
        printf 'race scope parallel: PASS\n'
        ;;
      *) exit 2 ;;
    esac
    ;;
  reference)
    case "${FIXTURE_REF_MODE:-pass}" in
      pass)
        printf '=== RUN   TestNoPrivateTermInTheTree\n--- PASS: TestNoPrivateTermInTheTree (0.01s)\nPASS\nok  \tgithub.com/aiii-dot-id/aii-os/test\t0.020s\nrace scope reference: PASS\n'
        ;;
      skip)
        printf '=== RUN   TestNoPrivateTermInTheTree\n--- SKIP: TestNoPrivateTermInTheTree (0.00s)\nPASS\nok  \tgithub.com/aiii-dot-id/aii-os/test\t0.020s\nSKIPPED github.com/aiii-dot-id/aii-os/test TestNoPrivateTermInTheTree: unreadable\nrace scope reference: PASS\n'
        ;;
      missing_pass)
        printf '=== RUN   TestOther\n--- PASS: TestOther (0.01s)\nPASS\nok  \tgithub.com/aiii-dot-id/aii-os/internal/other\t0.020s\nrace scope reference: PASS\n'
        ;;
      *) exit 2 ;;
    esac
    ;;
  weights)
    echo '# Seconds per top-level test'
    ;;
  *) exit 2 ;;
esac
`
		write(t, root, "test/run_race_scope.sh", scopeStub)
		if err := os.Chmod(filepath.Join(root, "test", "run_race_scope.sh"), 0o755); err != nil {
			t.Fatal(err)
		}
		fakeGo := filepath.Join(state, "go")
		if err := os.WriteFile(fakeGo, []byte("#!/bin/sh\nif [ \"$1\" = version ]; then echo 'go version d244-fixture'; fi\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		git(t, root, "init", "-q")
		git(t, root, "add", "-A")
		git(t, root, "commit", "-qm", "fixture")
		return root, state, evidence, tmpParent
	}

	envWithout := func(extra ...string) []string {
		var env []string
		for _, kv := range os.Environ() {
			if strings.HasPrefix(kv, "AII_PRIVATE_TERMS=") ||
				strings.HasPrefix(kv, "AII_GATE_") ||
				strings.HasPrefix(kv, "GATE_ONLY=") ||
				strings.HasPrefix(kv, "EVIDENCE_DIR=") {
				continue
			}
			env = append(env, kv)
		}
		return append(env, extra...)
	}

	runMode := func(t *testing.T, root, state, evidence, tmpParent, only, mode string, asNobody bool, extraEnv ...string) (string, string, error) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		env := envWithout(
			"AII_GO="+filepath.Join(state, "go"),
			"GATE_ONLY="+only,
			"AII_GATE_LOCK="+filepath.Join(state, "fixture.lock"),
		)
		if mode != "" {
			env = append(env, "AII_GATE_MODE="+mode)
		}
		if evidence != "" {
			env = append(env, "EVIDENCE_DIR="+evidence)
		}
		var prefix []string
		if asNobody {
			prefix = []string{"setpriv", "--reuid=65534", "--regid=65534", "--clear-groups"}
		}
		cmd := gateCommand(t, ctx, root, tmpParent, append(env, extraEnv...), prefix...)
		out, err := cmd.CombinedOutput()
		var gateLog []byte
		if evidence != "" {
			gateLog, _ = os.ReadFile(filepath.Join(evidence, "gate.log"))
		}
		return string(out), string(gateLog), err
	}

	runGate := func(t *testing.T, root, state, evidence, tmpParent, stage string, asNobody bool, extra ...string) (string, string, error) {
		t.Helper()
		return runMode(t, root, state, evidence, tmpParent, stage, "release", asNobody, extra...)
	}

	t.Run("public_scope_can_skip", func(t *testing.T) {
		for _, mode := range []string{"", "public"} {
			root, state, evidence, tmp := makeFixture(t, t.TempDir())
			out, record, err := runMode(t, root, state, evidence, tmp, "scope", mode, false, "FIXTURE_SCOPE_MODE=skip")
			stage, readErr := os.ReadFile(filepath.Join(evidence, "scope.log"))
			if err != nil || readErr != nil || !strings.Contains(string(stage), "--- SKIP: TestNoPrivateTermInTheTree ") || !strings.Contains(record, "mode=public scope=scope ") || !strings.Contains(record, "verdict=PASS") {
				t.Fatalf("public mode %q: %v, %v\n%s\n%s", mode, err, readErr, out, record)
			}
		}
	})
	t.Run("unknown_mode", func(t *testing.T) {
		root, state, evidence, tmp := makeFixture(t, t.TempDir())
		out, _, err := runMode(t, root, state, evidence, tmp, "build", "relase", false)
		if err == nil || !strings.Contains(out, "AII_GATE_MODE must be public or release") {
			t.Fatalf("unknown mode: %v\n%s", err, out)
		}
	})
	t.Run("preflight_before_full_or_partial_stage", func(t *testing.T) {
		for _, stage := range []string{"", "build"} {
			root, state, evidence, tmp := makeFixture(t, t.TempDir())
			out, record, err := runGate(t, root, state, evidence, tmp, stage, false)
			if err == nil || !strings.Contains(record, "precheck=FAIL reason=private_terms_input") || strings.Contains(record, "stage=") {
				t.Fatalf("preflight %q: %v\n%s\n%s", stage, err, out, record)
			}
		}
	})
	t.Run("empty_input", func(t *testing.T) {
		root, state, evidence, tmp := makeFixture(t, t.TempDir())
		path := filepath.Join(state, "empty")
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
		out, record, err := runGate(t, root, state, evidence, tmp, "scope", false, "AII_PRIVATE_TERMS="+path)
		if err == nil || !strings.Contains(out, "is empty") || strings.Contains(record, "stage=") {
			t.Fatalf("empty: %v\n%s\n%s", err, out, record)
		}
	})
	t.Run("build_only", func(t *testing.T) {
		root, state, evidence, tmp := makeFixture(t, t.TempDir())
		path := filepath.Join(state, "terms")
		if err := os.WriteFile(path, []byte("word:fictional-standin-term\n"), 0600); err != nil {
			t.Fatal(err)
		}
		out, record, err := runGate(t, root, state, evidence, tmp, "build", false, "AII_PRIVATE_TERMS="+path)
		head := strings.TrimSpace(git(t, root, "rev-parse", "HEAD"))
		if err != nil || !strings.Contains(record, "commit="+head+" ") || !strings.Contains(record, " mode=release scope=build ") || strings.Contains(record, "stage=scope") || !strings.Contains(record, "verdict=PASS") {
			t.Fatalf("partial: %v\n%s\n%s", err, out, record)
		}
	})
	for _, stage := range []string{"scope", "suite"} {
		for _, retained := range []bool{true, false} {
			name := "temporary"
			if retained {
				name = "retained"
			}
			t.Run(stage+"_"+name, func(t *testing.T) {
				root, state, _, tmp := makeFixture(t, t.TempDir())
				path := filepath.Join(state, "terms")
				if err := os.WriteFile(path, []byte("word:fictional-standin-term\n"), 0600); err != nil {
					t.Fatal(err)
				}
				for _, verdict := range []string{"pass", "conflict", "wrong", "child_error"} {
					evidence := ""
					if retained {
						evidence = t.TempDir()
					}
					out, record, err := runGate(t, root, state, evidence, tmp, stage, false, "AII_PRIVATE_TERMS="+path, "FIXTURE_VERDICT="+verdict)
					if (err == nil) != (verdict == "pass") || !strings.Contains(out, "mode=release scope="+stage) {
						t.Fatalf("%s: %v\n%s\n%s", verdict, err, out, record)
					}
					if retained && verdict == "child_error" && !strings.Contains(record, "exit=17 log="+stage+".log") {
						t.Fatalf("lost child status: %s", record)
					}
				}
			})
		}
		t.Run(stage+"_stale_pass", func(t *testing.T) {
			root, state, evidence, tmp := makeFixture(t, t.TempDir())
			path := filepath.Join(evidence, stage+".log")
			if err := os.WriteFile(path, []byte("--- PASS: TestNoPrivateTermInTheTree (0.01s)\n"), 0600); err != nil {
				t.Fatal(err)
			}
			out, _, err := runGate(t, root, state, evidence, tmp, stage, false)
			if err == nil || !strings.Contains(out, "is not empty") || strings.Contains(out, "GATE_RESULT_PASS") {
				t.Fatalf("stale log: %v\n%s", err, out)
			}
		})
	}

	t.Run("unset_fails_closed", func(t *testing.T) {
		root, state, evidence, tmpParent := makeFixture(t, t.TempDir())
		out, gateLog, err := runGate(t, root, state, evidence, tmpParent, "scope", false)
		if err == nil || !strings.Contains(out, "AII_PRIVATE_TERMS is unset") || !strings.Contains(gateLog, "verdict=FAIL") {
			t.Fatalf("expected unset AII_PRIVATE_TERMS to fail closed: err=%v\nout:\n%s\ngate.log:\n%s", err, out, gateLog)
		}
	})

	t.Run("missing_file_fails_closed", func(t *testing.T) {
		root, state, evidence, tmpParent := makeFixture(t, t.TempDir())
		missing := filepath.Join(state, "does-not-exist.txt")
		out, gateLog, err := runGate(t, root, state, evidence, tmpParent, "scope", false, "AII_PRIVATE_TERMS="+missing)
		if err == nil || !strings.Contains(out, "does not exist") || !strings.Contains(gateLog, "verdict=FAIL") {
			t.Fatalf("expected missing AII_PRIVATE_TERMS file to fail closed: err=%v\nout:\n%s\ngate.log:\n%s", err, out, gateLog)
		}
	})

	t.Run("directory_unreadable_fails_closed", func(t *testing.T) {
		root, state, evidence, tmpParent := makeFixture(t, t.TempDir())
		dirAsFile := filepath.Join(state, "dir-not-file")
		if err := os.MkdirAll(dirAsFile, 0o755); err != nil {
			t.Fatal(err)
		}
		out, gateLog, err := runGate(t, root, state, evidence, tmpParent, "scope", false, "AII_PRIVATE_TERMS="+dirAsFile)
		if err == nil || !strings.Contains(out, "not a regular file") || !strings.Contains(gateLog, "verdict=FAIL") {
			t.Fatalf("expected directory AII_PRIVATE_TERMS to fail closed: err=%v\nout:\n%s\ngate.log:\n%s", err, out, gateLog)
		}
	})

	t.Run("unreadable_mode_000_fails_closed", func(t *testing.T) {
		// Root reads a mode-0000 file, and the fixture is not handed to an
		// unprivileged user to run it: this check does not run as root. Its
		// evidence is the run as an ordinary account.
		if os.Geteuid() == 0 {
			t.Skip("the unreadable-terms check does not run as root: root reads a mode-0000 file, and nothing is handed to an unprivileged user; its evidence is the run as an ordinary account")
		}
		parent := ""
		if runtime.GOOS == "linux" {
			parent = "/var/tmp"
		}
		base, err := os.MkdirTemp(parent, "aii-d244-unreadable-*")
		if err != nil {
			base, err = os.MkdirTemp("", "aii-d244-unreadable-*")
			if err != nil {
				t.Fatal(err)
			}
		}
		t.Cleanup(func() { _ = os.RemoveAll(base) })
		if err := os.Chmod(base, 0o755); err != nil {
			t.Fatal(err)
		}
		root, state, evidence, tmpParent := makeFixture(t, base)
		termsFile := filepath.Join(state, "unreadable.txt")
		if err := os.WriteFile(termsFile, []byte("word:fictional-standin-term\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(termsFile, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(termsFile, 0o600) })

		out, gateLog, err := runGate(t, root, state, evidence, tmpParent, "scope", false,
			"HOME="+state, "AII_PRIVATE_TERMS="+termsFile)
		if err == nil || !strings.Contains(out, "is not readable") || !strings.Contains(gateLog, "verdict=FAIL") {
			t.Fatalf("expected unreadable 000 AII_PRIVATE_TERMS to fail closed: err=%v\nout:\n%s\ngate.log:\n%s", err, out, gateLog)
		}
	})

	t.Run("mid_run_skip_fails_closed", func(t *testing.T) {
		root, state, evidence, tmpParent := makeFixture(t, t.TempDir())
		termsFile := filepath.Join(state, "terms.txt")
		if err := os.WriteFile(termsFile, []byte("word:fictional-standin-term\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		out, gateLog, err := runGate(t, root, state, evidence, tmpParent, "scope", false,
			"AII_PRIVATE_TERMS="+termsFile, "FIXTURE_SCOPE_MODE=skip")
		if err == nil || !strings.Contains(out, "TestNoPrivateTermInTheTree skipped") || !strings.Contains(gateLog, "verdict=FAIL") {
			t.Fatalf("expected skipped TestNoPrivateTermInTheTree to fail closed: err=%v\nout:\n%s\ngate.log:\n%s", err, out, gateLog)
		}
	})

	t.Run("test_pkg_without_pass_fails_closed", func(t *testing.T) {
		root, state, evidence, tmpParent := makeFixture(t, t.TempDir())
		termsFile := filepath.Join(state, "terms.txt")
		if err := os.WriteFile(termsFile, []byte("word:fictional-standin-term\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		out, gateLog, err := runGate(t, root, state, evidence, tmpParent, "scope", false,
			"AII_PRIVATE_TERMS="+termsFile, "FIXTURE_SCOPE_MODE=missing_pass")
		if err == nil || !strings.Contains(out, "TestNoPrivateTermInTheTree did not record PASS") || !strings.Contains(gateLog, "verdict=FAIL") {
			t.Fatalf("expected missing TestNoPrivateTermInTheTree PASS to fail closed: err=%v\nout:\n%s\ngate.log:\n%s", err, out, gateLog)
		}
	})

	t.Run("package_absent_empty_output_fails_closed", func(t *testing.T) {
		root, state, evidence, tmpParent := makeFixture(t, t.TempDir())
		termsFile := filepath.Join(state, "terms.txt")
		if err := os.WriteFile(termsFile, []byte("word:fictional-standin-term\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		out, gateLog, err := runGate(t, root, state, evidence, tmpParent, "scope", false,
			"AII_PRIVATE_TERMS="+termsFile, "FIXTURE_SCOPE_MODE=empty")
		if err == nil || !strings.Contains(out, "TestNoPrivateTermInTheTree did not record PASS") || !strings.Contains(gateLog, "verdict=FAIL") {
			t.Fatalf("expected package-absent scope output to fail closed: err=%v\nout:\n%s\ngate.log:\n%s", err, out, gateLog)
		}
	})

	t.Run("reference_non_retained_missing_pass_fails_closed", func(t *testing.T) {
		root, state, _, tmpParent := makeFixture(t, t.TempDir())
		termsFile := filepath.Join(state, "terms.txt")
		if err := os.WriteFile(termsFile, []byte("word:fictional-standin-term\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		out, _, err := runGate(t, root, state, "", tmpParent, "suite", false,
			"AII_PRIVATE_TERMS="+termsFile, "FIXTURE_REF_MODE=missing_pass")
		if err == nil || !strings.Contains(out, "TestNoPrivateTermInTheTree did not record PASS") || !strings.Contains(out, "GATE_RESULT_FAIL") {
			t.Fatalf("expected non-retained suite without PASS to fail closed: err=%v\nout:\n%s", err, out)
		}
	})

	t.Run("reference_non_retained_skipped_fails_closed", func(t *testing.T) {
		root, state, _, tmpParent := makeFixture(t, t.TempDir())
		termsFile := filepath.Join(state, "terms.txt")
		if err := os.WriteFile(termsFile, []byte("word:fictional-standin-term\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		out, _, err := runGate(t, root, state, "", tmpParent, "suite", false,
			"AII_PRIVATE_TERMS="+termsFile, "FIXTURE_REF_MODE=skip")
		if err == nil || !strings.Contains(out, "TestNoPrivateTermInTheTree skipped") || !strings.Contains(out, "GATE_RESULT_FAIL") {
			t.Fatalf("expected non-retained suite with SKIP to fail closed: err=%v\nout:\n%s", err, out)
		}
	})

	t.Run("reference_non_retained_valid_passes", func(t *testing.T) {
		root, state, _, tmpParent := makeFixture(t, t.TempDir())
		termsFile := filepath.Join(state, "terms.txt")
		if err := os.WriteFile(termsFile, []byte("word:fictional-standin-term\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		out, _, err := runGate(t, root, state, "", tmpParent, "suite", false,
			"AII_PRIVATE_TERMS="+termsFile, "FIXTURE_REF_MODE=pass")
		if err != nil || !strings.Contains(out, "GATE_RESULT_PASS") {
			t.Fatalf("expected non-retained suite with PASS to pass: err=%v\nout:\n%s", err, out)
		}
	})

	t.Run("suite_stage_unset_fails_closed", func(t *testing.T) {
		root, state, evidence, tmpParent := makeFixture(t, t.TempDir())
		out, gateLog, err := runGate(t, root, state, evidence, tmpParent, "suite", false)
		if err == nil || !strings.Contains(out, "AII_PRIVATE_TERMS is unset") || !strings.Contains(gateLog, "verdict=FAIL") {
			t.Fatalf("expected GATE_ONLY=suite with unset AII_PRIVATE_TERMS to fail closed: err=%v\nout:\n%s\ngate.log:\n%s", err, out, gateLog)
		}
	})

	t.Run("valid_relative_path_passes_and_exports_absolute", func(t *testing.T) {
		root, state, evidence, tmpParent := makeFixture(t, t.TempDir())
		termsFile := filepath.Join(state, "terms.txt")
		if err := os.WriteFile(termsFile, []byte("word:fictional-standin-term\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		rel, err := filepath.Rel(root, termsFile)
		if err != nil {
			t.Fatal(err)
		}
		envOut := filepath.Join(state, "exported-terms.txt")
		out, gateLog, err := runGate(t, root, state, evidence, tmpParent, "scope", false,
			"AII_PRIVATE_TERMS="+rel, "FIXTURE_ENV_OUT="+envOut)
		if err != nil || !strings.Contains(out, "GATE_RESULT_PASS") || !strings.Contains(gateLog, "verdict=PASS") {
			t.Fatalf("expected valid AII_PRIVATE_TERMS to pass: err=%v\nout:\n%s\ngate.log:\n%s", err, out, gateLog)
		}
		gotBytes, err := os.ReadFile(envOut)
		if err != nil {
			t.Fatalf("read exported AII_PRIVATE_TERMS: %v", err)
		}
		got := strings.TrimSpace(string(gotBytes))
		if !filepath.IsAbs(got) {
			t.Fatalf("exported AII_PRIVATE_TERMS = %q, want absolute path", got)
		}
		wantReal, err := filepath.EvalSymlinks(termsFile)
		if err != nil {
			t.Fatal(err)
		}
		if got != wantReal {
			t.Fatalf("exported AII_PRIVATE_TERMS = %q, want %q", got, wantReal)
		}
	})
}
