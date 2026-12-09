package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/test/scopedecide/endline"
)

func TestTheLogsListReadsAsEndlineWritesIt(t *testing.T) {
	const run = "2049:131074"
	dir := t.TempDir()
	logs := []string{filepath.Join(dir, "a b", "0.log"), filepath.Join(dir, "1.log")}
	raw, err := endline.Format(run, "-", "logs", logs)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := parseLogs(raw, run); err != nil || strings.Join(got, "\n") != strings.Join(logs, "\n") {
		t.Fatalf("a list endline wrote reads %q, %v", got, err)
	}
	other := func(r, pkg, role string) []byte {
		b, err := endline.Format(r, pkg, role, logs)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	empty, err := endline.Format(run, "-", "logs", nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string][]byte{
		"another run":     other("1:1", "-", "logs"),
		"a package":       other(run, "./internal/app", "logs"),
		"another role":    other(run, "-", "finder"),
		"cut short":       raw[:len(raw)-5],
		"a name lost":     append([]byte(logs[1]+"\n"), raw[len(logs[0])+1+len(logs[1])+1:]...),
		"no closing line": []byte(strings.Join(logs, "\n") + "\n"),
		"no log":          empty,
		"nothing":         nil,
	} {
		if _, err := parseLogs(c, run); err == nil {
			t.Errorf("a list with %s was read", name)
		}
		if name == "no log" {
			continue
		}
		if _, err := endline.Parse(c, run, "-", "logs"); err == nil {
			t.Errorf("endline read a list with %s, which skipreport refuses: the two disagree", name)
		}
	}
}

func TestSkipreportReadsTheLogsItIsGivenAsASealedList(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture builds this program with a POSIX path layout")
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "skipreport")
	if out, err := exec.Command(goBin, "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	log := filepath.Join(dir, "0.log")
	if err := os.WriteFile(log, []byte("=== RUN   TestA\n--- SKIP: TestA (0.00s)\n    a_test.go:1: not here\nok  \tfixture/a\t0.1s\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	const run = "2049:131074"
	raw, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	list := filepath.Join(dir, "logs")
	listSum, err := endline.WriteFile(list, run, "-", "logs", []string{fmt.Sprintf("%x %s", sha256.Sum256(raw), log)})
	if err != nil {
		t.Fatal(err)
	}
	listRef, logRef := endline.Ref(list, listSum), fmt.Sprintf("%s@%x", log, sha256.Sum256(raw))
	code := func(args ...string) (int, string) {
		out, err := exec.Command(bin, args...).CombinedOutput()
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode(), string(out)
		} else if err != nil {
			t.Fatal(err)
		}
		return 0, string(out)
	}
	if rc, out := code("-platform", "linux", "-run", run, "-logs", listRef); rc != 0 || !strings.Contains(out, "skipped on linux: 1 of the tests") {
		t.Fatalf("skipreport -logs: %d\n%s", rc, out)
	}
	if rc, out := code("-platform", "linux", logRef); rc != 0 || !strings.Contains(out, "skipped on linux: 1 of the tests") {
		t.Fatalf("skipreport LOG@SHA256: %d\n%s", rc, out)
	}
	plain := filepath.Join(dir, "plain")
	plainSum, err := endline.WriteFile(plain, run, "-", "logs", []string{log})
	if err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string][]string{
		"an entry with no digest": {"-platform", "linux", "-run", run, "-logs", endline.Ref(plain, plainSum)},
		"a list of another run":   {"-platform", "linux", "-run", "1:1", "-logs", listRef},
		"a list that is gone":     {"-platform", "linux", "-run", run, "-logs", endline.Ref(filepath.Join(dir, "gone"), listSum)},
		"a list by its path":      {"-platform", "linux", "-run", run, "-logs", list},
		"an empty ref":            {"-platform", "linux", "-run", run, "-logs", ""},
		"a LOG by its path":       {"-platform", "linux", log},
		"-logs and a LOG":         {"-platform", "linux", "-run", run, "-logs", listRef, logRef},
		"-logs without -run":      {"-platform", "linux", "-logs", listRef},
		"-run without -logs":      {"-platform", "linux", "-run", run, logRef},
	} {
		if rc, out := code(args...); rc != 2 {
			t.Errorf("skipreport with %s: %d, want 2\n%s", name, rc, out)
		}
	}

	if err := os.WriteFile(log, append(raw, []byte("--- SKIP: TestB (0.00s)\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	if rc, out := code("-platform", "linux", "-run", run, "-logs", listRef); rc != 2 || !strings.Contains(out, "is not what its job left") || strings.Contains(out, "skipped on") {
		t.Fatalf("skipreport over a log changed after its list was sealed: %d\n%s", rc, out)
	}
}

func TestARefIsReadAsEndlineReadsIt(t *testing.T) {
	sum := strings.Repeat("ab", 32)
	for _, ref := range []string{
		"/a/b@" + sum, "/a@b/c@" + sum, "rel@" + sum, "", "@" + sum, "/a/b", "/a/b@", "/a/b@" + strings.ToUpper(sum),
		"/a/b@" + sum[:63], "/a/b@" + sum + "0", "/a\nb@" + sum, "/a\rb@" + sum, "/a/b@" + sum + "\n",
	} {
		p, s, err := splitRef(ref)
		ep, es, eerr := endline.SplitRef(ref)
		if (err == nil) != (eerr == nil) || p != ep || s != es {
			t.Errorf("%q: here %q %q %v, endline %q %q %v", ref, p, s, err, ep, es, eerr)
		}
	}
}

func TestAFinishedJudgementIsSaidOnItsOwnLine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture builds this program with a POSIX path layout")
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "skipreport")
	if out, err := exec.Command(goBin, "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	for _, tc := range []struct {
		name, log string
		exit      int
		line      string
	}{
		{"a run that passed", "=== RUN   TestA\n--- PASS: TestA (0.00s)\nok  \tfixture/a\t0.1s\n", 0, "SKIPREPORT_JUDGED fails=0 damaged=0"},

		{"a run that said it passed with a fail in it", "=== RUN   TestA\n--- FAIL: TestA (0.00s)\nFAIL\tfixture/a\t0.1s\n", 1, "SKIPREPORT_JUDGED fails=2 damaged=0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log := filepath.Join(t.TempDir(), "0.log")
			if err := os.WriteFile(log, []byte(tc.log), 0o600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(bin, "-platform", "linux", "-no-fail", fmt.Sprintf("%s@%x", log, sha256.Sum256([]byte(tc.log))))
			var stdout strings.Builder
			cmd.Stdout = &stdout
			err := cmd.Run()
			code := 0
			if ee, ok := err.(*exec.ExitError); ok {
				code = ee.ExitCode()
			} else if err != nil {
				t.Fatal(err)
			}
			if code != tc.exit {
				t.Fatalf("exit %d, want %d:\n%s", code, tc.exit, stdout.String())
			}
			n := 0
			for _, l := range strings.Split(stdout.String(), "\n") {
				if strings.HasPrefix(l, "SKIPREPORT_JUDGED ") {
					n++
					if l != tc.line {
						t.Errorf("the judgement says %q, want %q", l, tc.line)
					}
				}
			}
			if n != 1 {
				t.Errorf("%d judgement lines, want 1:\n%s", n, stdout.String())
			}
		})
	}
}

func TestARefusedLogIsSaidOnItsOwnLine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture builds this program with a POSIX path layout")
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "skipreport")
	if out, err := exec.Command(goBin, "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	log := filepath.Join(dir, "0.log")
	if err := os.WriteFile(log, []byte("=== RUN   TestA\n--- PASS: TestA (0.00s)\nok  \tfixture/a\t0.1s\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, ref string }{
		{"a digest that is not the log's", log + "@" + strings.Repeat("0", 64)},
		{"no digest", log + "@"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command(bin, "-platform", "linux", tc.ref)
			var stdout strings.Builder
			cmd.Stdout = &stdout
			err := cmd.Run()
			ee, ok := err.(*exec.ExitError)
			if !ok || ee.ExitCode() != 2 {
				t.Fatalf("exit %v, want 2 refusing the ref", err)
			}
			said := false
			for _, l := range strings.Split(stdout.String(), "\n") {
				said = said || l == "SKIPREPORT_REFUSED"
			}
			if !said {
				t.Errorf("the refusal is not said on a line of its own on standard output:\n%s", stdout.String())
			}
		})
	}
}

func TestAJudgementThatCannotBeSaidDoesNotEndZero(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("/dev/full is a Linux device")
	}
	full, err := os.OpenFile("/dev/full", os.O_WRONLY, 0)
	if err != nil {
		t.Skipf("no /dev/full: %v", err)
	}
	defer full.Close()
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "skipreport")
	if out, err := exec.Command(goBin, "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	body := "=== RUN   TestA\n--- PASS: TestA (0.00s)\nok  \tfixture/a\t0.1s\n"
	log := filepath.Join(dir, "0.log")
	if err := os.WriteFile(log, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "-platform", "linux", "-no-fail", fmt.Sprintf("%s@%x", log, sha256.Sum256([]byte(body))))
	cmd.Stdout = full
	err = cmd.Run()
	if err == nil {
		t.Fatal("exit 0 though nothing it said could be written")
	}
	if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 2 {
		t.Errorf("exit %v, want 2 for a judgement it could not say", err)
	}
}
