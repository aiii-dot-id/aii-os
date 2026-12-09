package test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestNativeSuiteKeepsTheExitOfEachListing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("native-suite.sh runs under POSIX sh; Windows runs it through Git's sh in native-run.sh")
	}
	for _, tool := range []string{"sh", "xargs", "awk", "paste", "head"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s", tool)
		}
	}
	realGo := os.Getenv("AII_GO")
	if realGo == "" {
		var err error
		if realGo, err = exec.LookPath("go"); err != nil {
			t.Skip("no go")
		}
	}
	suite, err := os.ReadFile("native-suite.sh")
	if err != nil {
		t.Fatal(err)
	}

	mod := t.TempDir()
	for name, body := range map[string]string{
		"go.mod":               "module example.com/nativelisting\n\ngo 1.24\n",
		"test/native-suite.sh": string(suite),
		"heavy/heavy_test.go":  "package heavy\n\nimport \"testing\"\n\nfunc TestHeavyOne(t *testing.T)   {}\nfunc TestHeavyTwo(t *testing.T)   {}\nfunc TestHeavyThree(t *testing.T) {}\n",
		"other/other_test.go":  "package other\n\nimport \"testing\"\n\nfunc TestOtherRuns(t *testing.T) {}\n",
	} {
		path := filepath.Join(mod, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	bin := t.TempDir()
	shim := fmt.Sprintf(`#!/bin/sh
case "$1 $2" in
"test -list") if [ -n "${CUT_TEST_LIST:-}" ]; then %[1]q "$@" | head -n 1; exit 1; fi ;;
"list ./...") if [ -n "${CUT_PACKAGE_LIST:-}" ]; then %[1]q "$@" | head -n 1; exit 1; fi ;;
esac
# Told to, the last part of the queue (the other package, run whole) runs, cuts the queue back to its first part
# and fails: the plan was dispatched whole, and what is read back of it afterwards is short.
case "$*" in *" -json example.com/nativelisting/other") if [ -n "${LOSE_QUEUE:-}" ]; then %[1]q "$@"; for q in "$TMPDIR"/tmp.*/queue; do head -n 1 "$q" > "$q.cut" && mv "$q.cut" "$q"; done; exit 1; fi ;; esac
exec %[1]q "$@"
`, realGo)
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte(shim), 0o755); err != nil {
		t.Fatal(err)
	}

	readers := map[string]string{
		"grep": `case "$*" in *list.out*) if [ -n "${CUT_GREP:-}" ]; then %[1]q "$@" | head -n 1; exit 2; fi ;; esac`,
		"awk":  `case "$*" in *'(NR-1)%n==k'*) if [ -n "${FAIL_AWK:-}" ]; then exit 2; fi ;; esac`,
		"cat":  `case "$*" in */packages) if [ -n "${FAIL_CAT:-}" ]; then exit 1; fi ;; */p1.json) if [ -n "${FAIL_PART_CAT:-}" ]; then exit 1; fi ;; esac`,

		"xargs": `if [ -n "${FAIL_XARGS:-}" ]; then %[1]q "$@"; exit 1; fi`,
	}
	for name, cut := range readers {
		real, err := exec.LookPath(name)
		if err != nil {
			t.Skipf("no %s", name)
		}
		body := "#!/bin/sh\n" + strings.ReplaceAll(cut, "%[1]q", fmt.Sprintf("%q", real)) + "\nexec " + fmt.Sprintf("%q", real) + " \"$@\"\n"
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	run := func(t *testing.T, cut string) (int, map[string]string, []byte) {
		t.Helper()
		cmd := exec.Command("sh", "test/native-suite.sh", "2m")
		cmd.Dir = mod
		cmd.Env = append(os.Environ(),
			"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
			"GOTOOLCHAIN=local", "GOFLAGS=-buildvcs=false",
			"AII_NATIVE_HEAVY=./heavy", "AII_NATIVE_SHARDS=3", "AII_NATIVE_JOBS=2",
			"TMPDIR="+t.TempDir(), cut+"=1")
		out, err := cmd.CombinedOutput()
		code := 0
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		} else if err != nil {
			t.Fatalf("exec native-suite.sh: %v\n%s", err, out)
		}
		ends := map[string]string{}
		sc := bufio.NewScanner(bytes.NewReader(out))
		sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for sc.Scan() {
			var ev struct{ Action, Test string }
			if json.Unmarshal(sc.Bytes(), &ev) == nil && ev.Test != "" && (ev.Action == "pass" || ev.Action == "fail" || ev.Action == "skip") {
				ends[ev.Test] = ev.Action
			}
		}
		return code, ends, out
	}

	t.Run("a heavy package whose listing failed runs whole", func(t *testing.T) {
		code, ends, out := run(t, "CUT_TEST_LIST")
		for _, name := range []string{"TestHeavyOne", "TestHeavyTwo", "TestHeavyThree", "TestOtherRuns"} {
			if ends[name] != "pass" {
				t.Errorf("%s did not pass in the run (it ended %q): a listing cut short left it unrun", name, ends[name])
			}
		}
		if code != 0 {
			t.Errorf("native-suite.sh exit=%d, want 0: every test ran and passed\n%s", code, out)
		}
	})
	t.Run("a heavy package whose listing could not be read whole runs whole", func(t *testing.T) {
		code, ends, out := run(t, "CUT_GREP")
		for _, name := range []string{"TestHeavyOne", "TestHeavyTwo", "TestHeavyThree", "TestOtherRuns"} {
			if ends[name] != "pass" {
				t.Errorf("%s did not pass in the run (it ended %q): a read cut short left it unrun", name, ends[name])
			}
		}
		if code != 0 {
			t.Errorf("native-suite.sh exit=%d, want 0: every test ran and passed\n%s", code, out)
		}
	})
	t.Run("a part that could not be dealt stops the suite", func(t *testing.T) {
		code, _, out := run(t, "FAIL_AWK")
		if code != 2 || !strings.Contains(string(out), "could not be dealt into parts") {
			t.Fatalf("native-suite.sh exit=%d, want 2 saying a part could not be dealt\n%s", code, out)
		}
	})
	t.Run("a package list that could not be read stops the suite", func(t *testing.T) {
		code, _, out := run(t, "FAIL_CAT")
		if code != 2 || !strings.Contains(string(out), "list of packages could not be read") {
			t.Fatalf("native-suite.sh exit=%d, want 2 saying the package list could not be read\n%s", code, out)
		}
	})

	t.Run("a part whose output could not be read fails the suite", func(t *testing.T) {
		code, _, out := run(t, "FAIL_PART_CAT")
		if code != 2 || !strings.Contains(string(out), "could not be read") {
			t.Fatalf("native-suite.sh exit=%d, want 2 saying a part's output could not be read\n%s", code, out)
		}
	})
	t.Run("a queue whose dispatch failed fails the suite", func(t *testing.T) {
		code, _, out := run(t, "FAIL_XARGS")
		if code != 2 || !strings.Contains(string(out), "queue") {
			t.Fatalf("native-suite.sh exit=%d, want 2 saying the queue's dispatch failed\n%s", code, out)
		}
	})

	t.Run("a plan read back short after its dispatch fails the suite", func(t *testing.T) {
		code, ends, out := run(t, "LOSE_QUEUE")
		if code == 0 {
			t.Errorf("native-suite.sh exit=0, want non-zero: a part that failed was lost from the collection\n%s", out)
		}
		if ends["TestOtherRuns"] == "" {
			t.Errorf("the last part dispatched was not collected: its test is not in the output\n%s", out)
		}
	})
	t.Run("a package listing that failed stops the suite", func(t *testing.T) {
		code, _, out := run(t, "CUT_PACKAGE_LIST")
		if code != 2 {
			t.Fatalf("native-suite.sh exit=%d, want 2: the packages to run are not known\n%s", code, out)
		}
		if !strings.Contains(string(out), "go list ./... did not end 0") {
			t.Errorf("the stop does not say why:\n%s", out)
		}
	})
}
