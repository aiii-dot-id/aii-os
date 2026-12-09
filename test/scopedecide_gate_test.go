package test

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestTheGatesScopeDecideLineNamesTheBranchItTook(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test/gate.sh is a POSIX shell script")
	}
	for _, tool := range []string{"sh", "git", "python3"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s", tool)
		}
	}
	helper := os.Getenv("AII_SCOPEDECIDE")
	if helper == "" {
		t.Fatal("AII_SCOPEDECIDE is not set: TestMain builds test/scopedecide for the fixtures")
	}
	raw, err := os.ReadFile(helper)
	if err != nil {
		t.Fatal(err)
	}
	sum := fmt.Sprintf("%x", sha256.Sum256(raw))
	base := t.TempDir()
	root, state, tmpParent := filepath.Join(base, "repo"), filepath.Join(base, "state"), filepath.Join(base, "gtmp")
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

	stageStandIn := "#!/bin/sh\n[ -x \"$AII_SCOPEDECIDE\" ] || { echo \"no program handed: '$AII_SCOPEDECIDE'\"; exit 9; }\n" +
		"got=$( (sha256sum < \"$AII_SCOPEDECIDE\" 2>/dev/null || shasum -a 256 < \"$AII_SCOPEDECIDE\") | cut -d' ' -f1) || exit 9\n" +
		"[ \"$got\" = " + sum + " ] || { echo \"handed $got\"; exit 9; }\n"
	write(t, root, "test/run_race_scope.sh", stageStandIn)
	if err := os.Chmod(filepath.Join(root, "test", "run_race_scope.sh"), 0o755); err != nil {
		t.Fatal(err)
	}

	goStandIn := "#!/bin/sh\n" +
		"if [ \"$1\" = build ] && [ \"$2\" = -o ] && [ \"$4\" = ./test/scopedecide ]; then cp " + shellQuote(helper) + " \"$3\" && chmod 0755 \"$3\"; exit $?; fi\n" +
		"if [ \"$1\" = version ]; then echo 'go version scopedecide-fixture'; fi\nexit 0\n"
	if err := os.WriteFile(filepath.Join(state, "go"), []byte(goStandIn), 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, root, "init", "-q")
	git(t, root, "add", "-A")
	git(t, root, "commit", "-qm", "fixture")

	oddDir := filepath.Join(base, "a b'\"\nc")
	if err := os.Mkdir(oddDir, 0o755); err != nil {
		t.Fatal(err)
	}
	odd := filepath.Join(oddDir, "scopedecide")
	if err := os.WriteFile(odd, raw, 0o755); err != nil {
		t.Fatal(err)
	}
	runtimeDir := filepath.Join(base, "runtime")
	if err := os.Mkdir(runtimeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	run := func(t *testing.T, prebuilt string) string {
		t.Helper()
		evidence := t.TempDir()
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		var env []string
		for _, kv := range os.Environ() {
			if strings.HasPrefix(kv, "AII_PRIVATE_TERMS=") || strings.HasPrefix(kv, "AII_GATE_") || strings.HasPrefix(kv, "GATE_ONLY=") || strings.HasPrefix(kv, "EVIDENCE_DIR=") || strings.HasPrefix(kv, "AII_SCOPEDECIDE=") || strings.HasPrefix(kv, "XDG_RUNTIME_DIR=") {
				continue
			}
			env = append(env, kv)
		}
		if prebuilt != "" {
			env = append(env, "AII_SCOPEDECIDE="+prebuilt)
		}
		env = append(env, "XDG_RUNTIME_DIR="+runtimeDir, "AII_GO="+filepath.Join(state, "go"), "GATE_ONLY=suite", "AII_GATE_LOCK="+filepath.Join(state, "fixture.lock"), "EVIDENCE_DIR="+evidence)
		cmd := gateCommand(t, ctx, root, tmpParent, env)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("the fixture gate (prebuilt %q) failed: %v\n%s", prebuilt, err, out)
		}
		raw, err := os.ReadFile(filepath.Join(evidence, "gate.log"))
		if err != nil {
			t.Fatal(err)
		}
		var lines []string
		for _, line := range strings.Split(string(raw), "\n") {
			if strings.HasPrefix(line, "tool scopedecide ") {
				lines = append(lines, line)
			}
		}
		if len(lines) != 1 {
			t.Fatalf("the sealed gate.log holds %d scopedecide tool lines, want one:\n%s", len(lines), raw)
		}
		return lines[0]
	}
	checkout, prebuilt, oddRun := run(t, ""), run(t, helper), run(t, odd)
	if checkout != "tool scopedecide mode=checkout sha256="+sum {
		t.Errorf("the gate that built the program wrote %q", checkout)
	}
	if prebuilt != "tool scopedecide mode=prebuilt sha256="+sum {
		t.Errorf("the gate given the program wrote %q", prebuilt)
	}
	if oddRun != "tool scopedecide mode=prebuilt sha256="+sum {
		t.Errorf("the gate given the program at %q wrote %q", odd, oddRun)
	}
	if es, err := os.ReadDir(tmpParent); err != nil || len(es) != 0 {
		t.Errorf("the gates left %v in their temporary parent (%v)", es, err)
	}
}
