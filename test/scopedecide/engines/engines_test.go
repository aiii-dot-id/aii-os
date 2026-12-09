package engines

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/test/scopedecide/endline"
	"github.com/aiii-dot-id/aii-os/test/scopedecide/opener/openertest"
)

const testRun = "2049:131074"

func writeLogList(t *testing.T, dir, name, runTok, pkg, role string, files []string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	var entries []string
	for _, f := range files {
		raw, _ := os.ReadFile(f)
		entries = append(entries, fmt.Sprintf("%x %s", sha256.Sum256(raw), f))
	}
	sum, err := endline.WriteFile(p, runTok, pkg, role, entries)
	if err != nil {
		t.Fatal(err)
	}
	return endline.Ref(p, sum)
}

func TestEnginesCountsSubtestsAcrossLogsAndLongLines(t *testing.T) {
	openertest.Need(t)
	dir := t.TempDir()
	log1 := filepath.Join(dir, "0.log")
	log1Body := "=== RUN   TestRig\n" +
		"    --- PASS: TestRig/blink-chrome (1.00s)\n" +
		"    --- PASS: TestRig/webkit-playwright (1.00s)\n" +
		"--- PASS: TestRig (2.00s)\n" +
		"        --- PASS: TestSize/390x844/webkit-playwright (1.00s)\n" +
		"        --- SKIP: TestLeft/webkit-playwright/tab_closed (0.00s)\n" +
		"    --- PASS: TestLeft/webkit-playwright (0.50s)\n" +
		"    --- SKIP: TestOther/webkit-playwright (0.00s)\n" +
		"    --- FAIL: TestBroken/webkit-playwright (0.10s)\n" +
		"    --- PASS: TestRepeated/webkit-playwright#01 (0.20s)\n"
	if err := os.WriteFile(log1, []byte(log1Body), 0o644); err != nil {
		t.Fatal(err)
	}
	log2 := filepath.Join(dir, "1.log")
	log2Body := "    " + strings.Repeat("y", 110*1024) + "\n" +
		"    --- PASS: TestSecond/gecko-firefox (0.40s)\n" +
		"    --- PASS: TestEdge/blink-edge#12 (0.30s)\n" +
		"    --- PASS: TestUnknown/custom-engine (0.10s)\n" +
		"--- PASS: TestTopLevelNoEngine (0.10s)\n"
	if err := os.WriteFile(log2, []byte(log2Body), 0o644); err != nil {
		t.Fatal(err)
	}

	list1 := writeLogList(t, dir, "logs1", testRun, "-", "logs", []string{log1})
	var out, errBuf bytes.Buffer
	if rc := Main([]string{"-run", testRun, list1}, &out, &errBuf); rc != 0 {
		t.Fatalf("list1 rc=%d stderr=%q", rc, errBuf.String())
	}
	want1 := "blink-chrome 1, blink-edge 0, gecko-firefox 0, webkit-playwright 4\n"
	if out.String() != want1 {
		t.Fatalf("list1=%q, want %q", out.String(), want1)
	}

	list2 := writeLogList(t, dir, "logs2", testRun, "-", "logs", []string{log1, log2})
	out.Reset()
	errBuf.Reset()
	if rc := Main([]string{"-run", testRun, list2}, &out, &errBuf); rc != 0 {
		t.Fatalf("list2 rc=%d stderr=%q", rc, errBuf.String())
	}
	want2 := "blink-chrome 1, blink-edge 1, gecko-firefox 1, webkit-playwright 4\n"
	if out.String() != want2 {
		t.Fatalf("list2=%q, want %q", out.String(), want2)
	}

	emptyList := writeLogList(t, dir, "empty", testRun, "-", "logs", nil)
	out.Reset()
	errBuf.Reset()
	if rc := Main([]string{"-run", testRun, emptyList}, &out, &errBuf); rc != 0 {
		t.Fatalf("empty rc=%d stderr=%q", rc, errBuf.String())
	}
	want0 := "blink-chrome 0, blink-edge 0, gecko-firefox 0, webkit-playwright 0\n"
	if out.String() != want0 {
		t.Fatalf("empty=%q, want %q", out.String(), want0)
	}
}

func TestEnginesRefusesBadEndlineMissingLogsAndWriteErrors(t *testing.T) {
	dir := t.TempDir()
	okLog := filepath.Join(dir, "ok.log")
	if err := os.WriteFile(okLog, []byte("    --- PASS: TestX/blink-chrome (0.10s)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	goodList := writeLogList(t, dir, "good", testRun, "-", "logs", []string{okLog})
	wrongPkg := writeLogList(t, dir, "wrongpkg", testRun, "./internal/app", "logs", []string{okLog})
	wrongRole := writeLogList(t, dir, "wrongrole", testRun, "-", "shard-0.tests", []string{okLog})
	missingTarget := writeLogList(t, dir, "missing", testRun, "-", "logs", []string{filepath.Join(dir, "gone.log")})
	dirTarget := writeLogList(t, dir, "dirtarget", testRun, "-", "logs", []string{dir})

	cases := []struct {
		name   string
		args   []string
		want   string
		opener bool
	}{
		{"bad usage", []string{"-run", testRun}, "usage:", false},
		{"wrong run token", []string{"-run", "2049:999", goodList}, "names run", true},
		{"wrong package", []string{"-run", testRun, wrongPkg}, "names package", true},
		{"wrong role", []string{"-run", testRun, wrongRole}, "names role", true},
		{"missing log file", []string{"-run", testRun, missingTarget}, "cannot read browser log", true},
		{"directory as log", []string{"-run", testRun, dirTarget}, "it is a folder, not a regular file", true},
		{"an empty ref", []string{"-run", testRun, ""}, "the ref is empty", false},
		{"a path, not a ref", []string{"-run", testRun, strings.TrimSuffix(goodList, goodList[strings.LastIndex(goodList, "@"):])}, "is not a ref", false},
		{"a ref with a short digest", []string{"-run", testRun, goodList[:len(goodList)-1]}, "64 lowercase hex", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.opener {
				openertest.Need(t)
			}
			var out, errBuf bytes.Buffer
			if rc := Main(tc.args, &out, &errBuf); rc == 0 || out.Len() != 0 || !strings.Contains(errBuf.String(), tc.want) {
				t.Fatalf("rc=%d stdout=%q stderr=%q; want non-zero, empty stdout, stderr containing %q", rc, out.String(), errBuf.String(), tc.want)
			}
		})
	}

	t.Run("a fault before the counts and a failing writer", func(t *testing.T) {
		openertest.Need(t)
		faultBeforeEmit = func() error { return errors.New("injected engines fault") }
		t.Cleanup(func() { faultBeforeEmit = nil })
		var out, errBuf bytes.Buffer
		if rc := Main([]string{"-run", testRun, goodList}, &out, &errBuf); rc == 0 || !strings.Contains(errBuf.String(), "injected engines fault") {
			t.Fatalf("fault hook rc=%d stderr=%q", rc, errBuf.String())
		}
		faultBeforeEmit = nil

		errBuf.Reset()
		if rc := Main([]string{"-run", testRun, goodList}, failingWriter{}, &errBuf); rc == 0 || !strings.Contains(errBuf.String(), "writing engine counts") {
			t.Fatalf("failing writer rc=%d stderr=%q", rc, errBuf.String())
		}
	})
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }

func TestEnginesRefusesALogChangedAfterItsListWasSealed(t *testing.T) {
	openertest.Need(t)
	dir := t.TempDir()
	log := filepath.Join(dir, "a b.log")
	if err := os.WriteFile(log, []byte("    --- PASS: TestX/webkit-playwright (0.10s)\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	list := writeLogList(t, dir, "logs", testRun, "-", "logs", []string{log})
	var out, errBuf bytes.Buffer
	if rc := Main([]string{"-run", testRun, list}, &out, &errBuf); rc != 0 || out.String() != "blink-chrome 0, blink-edge 0, gecko-firefox 0, webkit-playwright 1\n" {
		t.Fatalf("the untouched log: rc=%d %q %q", rc, out.String(), errBuf.String())
	}
	if err := os.WriteFile(log, []byte("    --- PASS: TestX/webkit-playwright (0.10s)\n    --- PASS: TestY/webkit-playwright (0.10s)\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errBuf.Reset()
	if rc := Main([]string{"-run", testRun, list}, &out, &errBuf); rc == 0 || out.Len() != 0 || !strings.Contains(errBuf.String(), "cannot read browser log "+log+" as its job left it") || !strings.Contains(errBuf.String(), "its digest is") {
		t.Fatalf("a log changed after its list was sealed: rc=%d %q %q", rc, out.String(), errBuf.String())
	}
	badPath := filepath.Join(dir, "bad")
	sum, err := endline.WriteFile(badPath, testRun, "-", "logs", []string{log})
	if err != nil {
		t.Fatal(err)
	}
	bad := endline.Ref(badPath, sum)
	out.Reset()
	errBuf.Reset()
	if rc := Main([]string{"-run", testRun, bad}, &out, &errBuf); rc == 0 || !strings.Contains(errBuf.String(), "is not a log's digest and its path") {
		t.Fatalf("an entry with no digest: rc=%d %q", rc, errBuf.String())
	}
}

func TestEnginesRefusesAListResealedAfterItsRefWasPrinted(t *testing.T) {
	openertest.Need(t)
	dir := t.TempDir()
	one, two := filepath.Join(dir, "0.log"), filepath.Join(dir, "1.log")
	for _, p := range []string{one, two} {
		if err := os.WriteFile(p, []byte("    --- PASS: TestX/webkit-playwright (0.10s)\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ref := writeLogList(t, dir, "logs", testRun, "-", "logs", []string{one})
	if err := os.Remove(filepath.Join(dir, "logs")); err != nil {
		t.Fatal(err)
	}
	writeLogList(t, dir, "logs", testRun, "-", "logs", []string{two})
	var out, errBuf bytes.Buffer
	if rc := Main([]string{"-run", testRun, ref}, &out, &errBuf); rc == 0 || out.Len() != 0 || !strings.Contains(errBuf.String(), "its digest is") {
		t.Fatalf("a list resealed after its ref was printed: rc=%d %q %q", rc, out.String(), errBuf.String())
	}
}
