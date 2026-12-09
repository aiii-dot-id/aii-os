package test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestTheGatesToolLineNamesTheBranchItTook(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test/gate.sh is a POSIX shell script")
	}
	for _, tool := range []string{"sh", "git", "python3"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s", tool)
		}
	}
	helper := os.Getenv("AII_GATETMP")
	if helper == "" {
		t.Fatal("AII_GATETMP is not set: TestMain builds test/gatetmp for the fixture gates")
	}

	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root, state, tmpParent, named := filepath.Join(base, "repo"), filepath.Join(base, "state"), filepath.Join(base, "gtmp"), filepath.Join(base, "named")
	for _, d := range []string{root, state, tmpParent, named} {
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
	write(t, root, "test/run_wall.sh", "#!/bin/sh\nexit 0\n")
	if err := os.Chmod(filepath.Join(root, "test", "run_wall.sh"), 0o755); err != nil {
		t.Fatal(err)
	}

	goStandIn := "#!/bin/sh\n" +
		"if [ \"$1\" = run ] && [ \"$2\" = ./test/gatetmp ]; then shift 2; exec " + shellQuote(helper) + " \"$@\"; fi\n" +
		"if [ \"$1\" = version ]; then echo 'go version mode-fixture'; fi\nexit 0\n"
	if err := os.WriteFile(filepath.Join(state, "go"), []byte(goStandIn), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(helper, filepath.Join(named, "none")); err != nil {
		t.Fatal(err)
	}
	git(t, root, "init", "-q")
	git(t, root, "add", "-A")
	git(t, root, "commit", "-qm", "fixture")

	raw, err := os.ReadFile(helper)
	if err != nil {
		t.Fatal(err)
	}
	oddDir := filepath.Join(base, "a b'\"\nc")
	if err := os.Mkdir(oddDir, 0o755); err != nil {
		t.Fatal(err)
	}
	odd := filepath.Join(oddDir, "gatetmp")
	if err := os.WriteFile(odd, raw, 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(t *testing.T, override string) map[string]string {
		t.Helper()
		evidence := t.TempDir()
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		var env []string
		for _, kv := range os.Environ() {
			if strings.HasPrefix(kv, "AII_PRIVATE_TERMS=") || strings.HasPrefix(kv, "AII_GATE_") || strings.HasPrefix(kv, "GATE_ONLY=") || strings.HasPrefix(kv, "EVIDENCE_DIR=") || strings.HasPrefix(kv, "AII_GATETMP=") || strings.HasPrefix(kv, "PATH=") {
				continue
			}
			env = append(env, kv)
		}
		if override != "" {
			env = append(env, "AII_GATETMP="+override)
		}
		env = append(env, "PATH="+os.Getenv("PATH"), "AII_GO="+filepath.Join(state, "go"), "GATE_ONLY=wall", "AII_GATE_LOCK="+filepath.Join(state, "fixture.lock"), "EVIDENCE_DIR="+evidence)
		cmd := gateCommand(t, ctx, root, tmpParent, env)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("the fixture gate (override %q) failed: %v\n%s", override, err, out)
		}
		log, err := os.ReadFile(filepath.Join(evidence, "gate.log"))
		if err != nil {
			t.Fatal(err)
		}
		var lines []string
		for _, line := range strings.Split(string(log), "\n") {
			if strings.HasPrefix(line, "tool gatetmp") {
				lines = append(lines, line)
			}
		}
		if len(lines) != 1 {
			t.Fatalf("the sealed gate.log holds %d gatetmp tool lines, want one:\n%s", len(lines), log)
		}
		fields, err := parseToolLine(lines[0], "gatetmp")
		if err != nil {
			t.Fatalf("the sealed line %q: %v", lines[0], err)
		}
		return fields
	}
	exeOf := func(t *testing.T, f map[string]string) string {
		t.Helper()
		exe, err := wallUnpct(f["exe"])
		if err != nil {
			t.Fatalf("the exe field %q does not read back: %v", f["exe"], err)
		}
		return exe
	}
	checkout, none, oddRun := run(t, ""), run(t, filepath.Join(named, "none")), run(t, odd)
	if checkout["mode"] != "checkout" || exeOf(t, checkout) != filepath.Join(state, "go")+" run ./test/gatetmp" {
		t.Errorf("the gate run from the checkout wrote %v, want mode=checkout and the go run it made", checkout)
	}
	if none["mode"] != "prebuilt" || exeOf(t, none) != filepath.Join(named, "none") {
		t.Errorf("the gate run with AII_GATETMP=%s wrote %v, want mode=prebuilt and that exe", filepath.Join(named, "none"), none)
	}
	if oddRun["mode"] != "prebuilt" || exeOf(t, oddRun) != odd {
		t.Errorf("the gate run with the helper at %q wrote %v", odd, oddRun)
	}
	if checkout["mode"] == none["mode"] {
		t.Fatalf("the two sealed lines name the same branch: %v %v", checkout, none)
	}

	for _, bad := range []string{
		"tool gatetmp mode=checkout mode=prebuilt exe=x sha256=y source=z path=p",
		"tool gatetmp exe=x mode=checkout sha256=y source=z path=p",
		"tool gatetmp mode=checkout exe=x sha256=y sha256=y source=z path=p",
	} {
		if _, err := parseToolLine(bad, "gatetmp"); err == nil {
			t.Errorf("the reader took %q", bad)
		}
	}
}

func parseToolLine(line, name string) (map[string]string, error) {
	f := strings.Split(line, " ")
	if len(f) < 3 || f[0] != "tool" || f[1] != name || !strings.HasPrefix(f[2], "mode=") {
		return nil, fmt.Errorf("not a tool line of %s with its mode first", name)
	}
	out := map[string]string{}
	for _, kv := range f[2:] {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			return nil, fmt.Errorf("the field %q is not a key and a value", kv)
		}
		if _, seen := out[k]; seen {
			return nil, fmt.Errorf("the field %s is doubled", k)
		}
		out[k] = v
	}
	return out, nil
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
