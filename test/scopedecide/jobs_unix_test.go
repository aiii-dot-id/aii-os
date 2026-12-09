//go:build unix

package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/test/scopedecide/endline"
)

func fifoLog(t *testing.T, log string) {
	t.Helper()
	if err := syscall.Mkfifo(log, 0o600); err != nil {
		t.Fatal(err)
	}
	writeFile(t, log+".rc", "0 "+strings.Repeat("0", 64)+"\n")
}

func withinDeadline(t *testing.T, what string, f func() (int, string, string)) (int, string, string) {
	t.Helper()
	type answer struct {
		rc       int
		out, msg string
	}
	done := make(chan answer, 1)
	go func() {
		rc, out, msg := f()
		done <- answer{rc, out, msg}
	}()
	select {
	case a := <-done:
		return a.rc, a.out, a.msg
	case <-time.After(2 * time.Second):
		t.Fatalf("%s did not end within 2 seconds", what)
	}
	return 0, "", ""
}

func TestShardsRefusesANamedPipeAtAShardLogWithinItsDeadline(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "0.log")
	fifoLog(t, log)
	jobs := writeFile(t, filepath.Join(dir, "jobs"), strings.Join([]string{"100", log, filepath.Join(dir, "0.tests"), "./internal/app", filepath.Join(dir, "tests"), "-"}, "\n")+"\n")
	rc, out, msg := withinDeadline(t, "shards over a named pipe", func() (int, string, string) {
		return call(shards, "-run", runToken, "-scope", "app", "-role", "stay", jobs, "1", filepath.Join(dir, "scope-logs"))
	})
	if rc != 1 || !strings.Contains(out, "=== FAILING SHARD "+log+" (scope app; its end is not known) ===") || !strings.Contains(out, "a named pipe, not a regular file") {
		t.Fatalf("shards over a named pipe: %d %q %s", rc, out, msg)
	}
}

func TestScopesRefusesANamedPipeAtAScopeLogWithinItsDeadline(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "app.log")
	fifoLog(t, log)
	jobs := writeFile(t, filepath.Join(dir, "scopes"), "1\napp\n"+log+"\n")
	rc, out, msg := withinDeadline(t, "scopes over a named pipe", func() (int, string, string) {
		return call(scopes, jobs, "1", dir, "app")
	})
	if rc != 1 || !strings.Contains(out, "=== SCOPE app (FAILED) log "+log+" ===") || !strings.Contains(out, "a named pipe, not a regular file") {
		t.Fatalf("scopes over a named pipe: %d %q %s", rc, out, msg)
	}
}

func TestJobJudgesRestByItsOwnRecord(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "run dir")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(dir, "rest.log")
	body := "=== RUN   TestA\ntest preparation package=x helpers=1\n    --- PASS: TestA/sub (0.00s)\n--- PASS: TestA (0.10s)\n" +
		"--- SKIP: TestB (0.00s)\n--- FAIL: TestC (0.00s)\nPASS\nok\nokay\nok  \tfixture/x\t0.1s\n?   \tfixture/y\t[no test files]\nok  \tfixture/z\t0.2s"
	kept := "test preparation package=x helpers=1\n--- PASS: TestA (0.10s)\n--- SKIP: TestB (0.00s)\nok  \tfixture/x\t0.1s\n?   \tfixture/y\t[no test files]\nok  \tfixture/z\t0.2s\n"
	finished(t, log, body, 0)
	out := filepath.Join(dir, "rest-logs")
	refs := refsTo(t)
	if rc, printed, msg := call(job, "-run", runToken, log, out); rc != 0 || printed != kept {
		t.Fatalf("job of a passing rest: %d %q %s", rc, printed, msg)
	}
	if got, _, err := endline.ReadRef(strings.TrimSuffix(refs.String(), "\n"), runToken, "-", "logs"); err != nil || len(got) != 1 || got[0] != fmt.Sprintf("%x %s", sha256.Sum256([]byte(body)), log) {
		t.Fatalf("the sealed rest-logs read %q, %v", got, err)
	}
	for _, c := range []struct {
		name   string
		change func(t *testing.T)
		says   []string
	}{
		{"its log changed after its record", func(t *testing.T) { writeFile(t, log, body+"\nmore\n") },
			[]string{"=== FAILING SCOPE rest (its end is not known) ===\ntest scope: its log " + log + " is not what the job left", "its digest is"}},
		{"a job that exited nonzero", func(t *testing.T) { finished(t, log, "--- FAIL: TestC (0.00s)\nFAIL\n", 1) },
			[]string{"=== FAILING SCOPE rest (go test exited nonzero) ===\n--- FAIL: TestC (0.00s)\nFAIL\n=== END FAILING SCOPE rest ===\n"}},
		{"no record", func(t *testing.T) { os.Remove(log + ".rc") }, []string{"(its end is not known)", "cannot be read"}},
		{"a named pipe at its log", func(t *testing.T) { os.Remove(log); fifoLog(t, log) }, []string{"(its end is not known)", "a named pipe, not a regular file"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			finished(t, log, body, 0)
			c.change(t)
			o := filepath.Join(t.TempDir(), "rest-logs")
			rc, printed, msg := withinDeadline(t, "job", func() (int, string, string) { return call(job, "-run", runToken, log, o) })
			for _, s := range c.says {
				if rc != 1 || !strings.Contains(printed, s) {
					t.Fatalf("job with %s: %d, want 1 printing %q:\n%s\n%s", c.name, rc, s, printed, msg)
				}
			}
			if _, err := os.Lstat(o); err == nil {
				t.Fatalf("job with %s sealed the log", c.name)
			}
		})
	}
	if rc, _, _ := call(job, "-run", runToken, log); rc != 2 {
		t.Fatal("job with no OUT: want 2")
	}
	if rc, _, _ := call(job, log, out); rc != 2 {
		t.Fatal("job with no -run: want 2")
	}
}
