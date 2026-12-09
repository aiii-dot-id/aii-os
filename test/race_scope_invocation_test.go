package test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestTheRunnerFindsItsCheckoutFromEitherSpelling(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the race scope runner requires a POSIX shell")
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	root := repoRoot(t)
	goBin := os.Getenv("AII_GO")
	if goBin == "" {
		p, err := exec.LookPath("go")
		if err != nil {
			t.Fatal(err)
		}
		goBin = p
	}
	for _, c := range []struct {
		name, dir string
		argv      []string
	}{
		{"bash test/run_race_scope.sh", root, []string{"bash", "test/run_race_scope.sh"}},
		{"bash ./run_race_scope.sh", filepath.Join(root, "test"), []string{"bash", "./run_race_scope.sh"}},
		{"the file executed", root, []string{filepath.Join(root, "test", "run_race_scope.sh")}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var env []string
			for _, kv := range os.Environ() {
				if !strings.HasPrefix(kv, "TMPDIR=") && !strings.HasPrefix(kv, "AII_SCOPEDECIDE=") && !strings.HasPrefix(kv, "AII_GO=") {
					env = append(env, kv)
				}
			}
			tmp := t.TempDir()
			cmd := exec.Command(c.argv[0], append(c.argv[1:], "self-test")...)
			cmd.Dir = c.dir
			cmd.Env = append(env, "TMPDIR="+tmp, "AII_GO="+goBin)
			out, err := cmd.CombinedOutput()
			if err != nil || !strings.Contains(string(out), "race scope self-test: PASS") {
				t.Fatalf("%s from %s: %v\n%s", c.name, c.dir, err, out)
			}
			if es, err := os.ReadDir(tmp); err != nil || len(es) != 0 {
				t.Fatalf("the run left %v in its TMPDIR (%v)", es, err)
			}
		})
	}
}
