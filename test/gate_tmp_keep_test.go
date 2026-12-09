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

func TestTheGateKeepsItsTemporaryRootUntilAHandingStageSucceeds(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test/gate.sh is a POSIX shell script")
	}
	for _, tool := range []string{"sh", "git", "python3"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s", tool)
		}
	}
	const leaves = "#!/bin/sh\nmkdir \"$TMPDIR/handed-home\" && echo x > \"$TMPDIR/handed-home/sentinel\" || exit 9\n"
	fixture := func(t *testing.T, wall string) (root, state, tmpParent string) {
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
		write(t, root, "test/run_wall.sh", wall)
		if err := os.Chmod(filepath.Join(root, "test", "run_wall.sh"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(state, "go"), []byte("#!/bin/sh\nif [ \"$1\" = version ]; then echo 'go version keep-fixture'; fi\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		git(t, root, "init", "-q")
		git(t, root, "add", "-A")
		git(t, root, "commit", "-qm", "fixture")
		return root, state, tmpParent
	}
	run := func(t *testing.T, root, state, tmpParent, evidence string) (string, error) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		var env []string
		for _, kv := range os.Environ() {
			if strings.HasPrefix(kv, "AII_PRIVATE_TERMS=") || strings.HasPrefix(kv, "AII_GATE_") || strings.HasPrefix(kv, "GATE_ONLY=") || strings.HasPrefix(kv, "EVIDENCE_DIR=") {
				continue
			}
			env = append(env, kv)
		}
		env = append(env, "AII_GO="+filepath.Join(state, "go"), "GATE_ONLY=wall", "AII_GATE_LOCK="+filepath.Join(state, "fixture.lock"))
		if evidence != "" {
			env = append(env, "EVIDENCE_DIR="+evidence)
		}
		cmd := gateCommand(t, ctx, root, tmpParent, env)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	gateRoots := func(t *testing.T, tmpParent string) []string {
		t.Helper()
		entries, err := os.ReadDir(tmpParent)
		if err != nil {
			t.Fatal(err)
		}
		var roots []string
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), "aiig.") {
				roots = append(roots, filepath.Join(tmpParent, e.Name()))
			}
		}
		return roots
	}
	for _, withEvidence := range []bool{false, true} {
		path := "without evidence"
		if withEvidence {
			path = "with evidence"
		}
		evidenceDir := func(t *testing.T) string {
			if withEvidence {
				return t.TempDir()
			}
			return ""
		}
		t.Run("a stage that leaves a folder and fails keeps the root, "+path, func(t *testing.T) {
			root, state, tmpParent := fixture(t, leaves+"exit 1\n")
			out, err := run(t, root, state, tmpParent, evidenceDir(t))
			kept := gateRoots(t, tmpParent)
			if err == nil || len(kept) != 1 || !strings.Contains(out, "gate: kept "+kept[0]+": the wall stage did not end in success") {
				t.Fatalf("want a failed gate that keeps and names its one temporary root (%v, roots %v):\n%s", err, kept, out)
			}
			if _, err := os.Lstat(filepath.Join(kept[0], "handed-home", "sentinel")); err != nil {
				t.Fatalf("the kept root no longer holds the stage's folder: %v", err)
			}
		})
		t.Run("a stage that succeeds lets the root go, "+path, func(t *testing.T) {
			root, state, tmpParent := fixture(t, "#!/bin/sh\nexit 0\n")
			out, err := run(t, root, state, tmpParent, evidenceDir(t))
			if err != nil || !strings.Contains(out, "GATE_RESULT_PASS") || strings.Contains(out, "gate: kept ") {
				t.Fatalf("want a passing gate: %v\n%s", err, out)
			}
			if roots := gateRoots(t, tmpParent); len(roots) != 0 {
				t.Fatalf("the gate left %v", roots)
			}
		})
	}

	t.Run("a gate interrupted during the stage keeps the root", func(t *testing.T) {
		root, state, tmpParent := fixture(t, leaves+"kill -TERM \"$PPID\"\nsleep 2\nexit 0\n")
		out, err := run(t, root, state, tmpParent, "")
		kept := gateRoots(t, tmpParent)
		if err == nil || len(kept) != 1 {
			t.Fatalf("want a gate that did not succeed and one kept root (%v, roots %v):\n%s", err, kept, out)
		}
		want := "gate: kept " + kept[0] + ": the wall stage did not end in success, so a folder it handed over may be in it, and it is not removed recursively"
		found := false
		for _, line := range strings.Split(out, "\n") {
			found = found || line == want
		}
		if !found {
			t.Fatalf("the interrupted gate did not name its kept root in %q:\n%s", want, out)
		}
		if _, err := os.Lstat(filepath.Join(kept[0], "handed-home", "sentinel")); err != nil {
			t.Fatalf("the kept root no longer holds the stage's folder: %v", err)
		}
		if strings.Contains(out, "GATE_RESULT_PASS") {
			t.Fatalf("an interrupted gate passed:\n%s", out)
		}
	})
}
