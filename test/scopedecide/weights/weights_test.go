package weights

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/test/scopedecide/opener/openertest"
)

const sampleScopeLog = `=== SCOPE sample (ok) log /nowhere/sample.log ===
ok  	fixture/sample	40.000s
=== TIMINGS scope=sample shard=0 ===
test preparation package=sample helpers=1 elapsed=9.000s exit=0
--- PASS: TestAlpha (30.04s)
--- PASS: TestBravo (4.00s)
--- SKIP: TestCharlie (5.00s)
ok  	fixture/sample	20.000s
=== TIMINGS scope=sample shard=1 ===
--- PASS: TestDelta (4.06s)
--- PASS: Example (12.50s)
race scope sample: PASS (2 exact-once shards)
=== END SCOPE sample ===
=== SCOPE rest (ok) log /nowhere/rest.log ===
--- PASS: TestEcho (99.00s)
ok  	fixture/other	99.100s
race scope rest: PASS
=== END SCOPE rest ===
`

const sampleBrowserLog = `=== BROWSER TIMINGS package=fixture/internal/sample shard=0 ===
--- PASS: TestPage (9.00s)
--- PASS: TestQuick (1.00s)
=== BROWSER TIMINGS package=fixture/internal/sample shard=1 ===
--- PASS: TestOtherPage (6.50s)
race scope browser: engine subtests passed: blink-chrome 2, blink-edge 0, gecko-firefox 2, webkit-playwright 2
race scope browser: PASS (3 tests in 1 packages, 2 processes, one test at a time in each)
`

func nonCommentLines(s string) []string {
	var out []string
	for _, ln := range strings.Split(strings.TrimSuffix(s, "\n"), "\n") {
		if ln != "" && !strings.HasPrefix(ln, "#") {
			out = append(out, ln)
		}
	}
	return out
}

func TestWeightsScopeBrowserThresholdAndLastLogWins(t *testing.T) {
	openertest.Need(t)
	dir := t.TempDir()
	scopeFile := filepath.Join(dir, "scope.log")
	browserFile := filepath.Join(dir, "browser.log")
	laterFile := filepath.Join(dir, "later.log")
	concatPassFile := filepath.Join(dir, "concat-pass.log")
	if err := os.WriteFile(scopeFile, []byte(sampleScopeLog), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(browserFile, []byte(sampleBrowserLog), 0o644); err != nil {
		t.Fatal(err)
	}
	laterLog := "=== TIMINGS scope=sample shard=0 ===\n--- PASS: TestAlpha (15.20s)\n--- PASS: TestDelta (3.50s)\nrace scope sample: PASS (1 exact-once shards)\n"
	if err := os.WriteFile(laterFile, []byte(laterLog), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(concatPassFile, []byte(sampleScopeLog+laterLog), 0o644); err != nil {
		t.Fatal(err)
	}

	var out, errBuf bytes.Buffer
	if rc := Main([]string{scopeFile}, &out, &errBuf); rc != 0 {
		t.Fatalf("scope rc=%d stderr=%q", rc, errBuf.String())
	}
	if !strings.Contains(out.String(), "#   <package basename> <TestName> <seconds>\n") {
		t.Fatalf("missing header in output: %q", out.String())
	}
	got := strings.Join(nonCommentLines(out.String()), ";")
	want := "sample TestAlpha 30.0;sample Example 12.5;sample TestDelta 4.1"
	if got != want {
		t.Fatalf("scope weights=%q, want %q", got, want)
	}

	out.Reset()
	errBuf.Reset()
	if rc := Main([]string{scopeFile, browserFile}, &out, &errBuf); rc != 0 {
		t.Fatalf("scope+browser rc=%d stderr=%q", rc, errBuf.String())
	}
	got = strings.Join(nonCommentLines(out.String()), ";")
	want = "sample TestAlpha 30.0;sample Example 12.5;sample TestPage 9.0;sample TestOtherPage 6.5;sample TestDelta 4.1"
	if got != want {
		t.Fatalf("scope+browser weights=%q, want %q", got, want)
	}

	out.Reset()
	errBuf.Reset()
	if rc := Main([]string{scopeFile, laterFile}, &out, &errBuf); rc != 0 {
		t.Fatalf("last-log-wins rc=%d stderr=%q", rc, errBuf.String())
	}
	got = strings.Join(nonCommentLines(out.String()), ";")
	want = "sample TestAlpha 15.2;sample Example 12.5"
	if got != want {
		t.Fatalf("last-log-wins weights=%q, want %q", got, want)
	}

	out.Reset()
	errBuf.Reset()
	if rc := Main([]string{concatPassFile}, &out, &errBuf); rc != 0 {
		t.Fatalf("concat-pass rc=%d stderr=%q", rc, errBuf.String())
	}
	got = strings.Join(nonCommentLines(out.String()), ";")
	if got != want {
		t.Fatalf("concat-pass weights=%q, want %q", got, want)
	}
}

func TestWeightsRefusesPartialEmptyUnpassedReopenedAndWriteFailure(t *testing.T) {
	dir := t.TempDir()
	scopeFile := filepath.Join(dir, "scope.log")
	browserFile := filepath.Join(dir, "browser.log")
	failedScope := filepath.Join(dir, "failed-scope.log")
	partialBrowser := filepath.Join(dir, "partial-browser.log")
	mixed := filepath.Join(dir, "mixed.log")
	reopenedScope := filepath.Join(dir, "reopened-scope.log")
	reopenedBrowser := filepath.Join(dir, "reopened-browser.log")
	passBeforeBlock := filepath.Join(dir, "pass-before-block.log")
	empty := filepath.Join(dir, "empty.log")
	noTimings := filepath.Join(dir, "notimings.log")

	partScopeBody := strings.ReplaceAll(sampleScopeLog, "race scope sample: PASS (2 exact-once shards)\n", "")
	partBrowserBody := strings.ReplaceAll(sampleBrowserLog, "race scope browser: PASS (3 tests in 1 packages, 2 processes, one test at a time in each)\n", "")

	files := map[string]string{
		scopeFile:       sampleScopeLog,
		browserFile:     sampleBrowserLog,
		failedScope:     partScopeBody,
		partialBrowser:  partBrowserBody,
		mixed:           sampleScopeLog + partBrowserBody,
		reopenedScope:   sampleScopeLog + "=== TIMINGS scope=sample shard=0 ===\n--- PASS: TestLate (25.00s)\n",
		reopenedBrowser: sampleBrowserLog + "=== BROWSER TIMINGS package=fixture/internal/sample shard=0 ===\n--- PASS: TestLatePage (25.00s)\n",
		passBeforeBlock: "race scope sample: PASS (1 exact-once shards)\n=== TIMINGS scope=sample shard=0 ===\n--- PASS: TestLate (25.00s)\n",
		empty:           "",
		noTimings:       "race scope browser: engine subtests passed: blink-chrome 2\n",
	}
	for p, body := range files {
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	cases := []struct {
		name   string
		args   []string
		want   string
		opener bool
	}{
		{"no args", nil, "usage:", false},
		{"failed scope", []string{failedScope}, "did not pass", true},
		{"scope beside partial browser", []string{scopeFile, partialBrowser}, "did not pass", true},
		{"mixed scope PASS and partial browser", []string{mixed}, "did not pass", true},
		{"passing browser beside partial browser", []string{browserFile, partialBrowser}, "did not pass", true},
		{"reopened sharded scope without second PASS", []string{reopenedScope}, "scope sample did not pass", true},
		{"reopened browser scope without second PASS", []string{reopenedBrowser}, "scope browser (sample) did not pass", true},
		{"PASS preceding unclosed timing block", []string{passBeforeBlock}, "scope sample did not pass", true},
		{"passing scope beside empty log", []string{scopeFile, empty}, "holds no timings", true},
		{"passing scope beside cut log", []string{scopeFile, noTimings}, "holds no timings", true},
		{"missing file", []string{filepath.Join(dir, "gone.log")}, "cannot read scope log", false},
		{"directory", []string{dir}, "not a regular file", true},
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

	t.Run("a fault before the weights and a failing writer", func(t *testing.T) {
		openertest.Need(t)
		faultBeforeEmit = func() error { return errors.New("injected emit fault") }
		t.Cleanup(func() { faultBeforeEmit = nil })
		var out, errBuf bytes.Buffer
		if rc := Main([]string{scopeFile}, &out, &errBuf); rc == 0 || !strings.Contains(errBuf.String(), "injected emit fault") {
			t.Fatalf("fault hook rc=%d stderr=%q", rc, errBuf.String())
		}
		faultBeforeEmit = nil

		errBuf.Reset()
		if rc := Main([]string{scopeFile}, failingWriter{}, &errBuf); rc == 0 || !strings.Contains(errBuf.String(), "writing weights output") {
			t.Fatalf("failing writer rc=%d stderr=%q", rc, errBuf.String())
		}
	})
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }
