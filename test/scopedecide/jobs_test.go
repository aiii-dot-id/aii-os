//go:build unix

package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/test/scopedecide/endline"
)

func refsTo(t *testing.T) *strings.Builder {
	t.Helper()
	var b strings.Builder
	refOut = &b
	t.Cleanup(func() { refOut = noRefOut{} })
	return &b
}

func finished(t *testing.T, log, body string, rc int) {
	t.Helper()
	writeFile(t, log, body)
	writeFile(t, log+".rc", fmt.Sprintf("%d %x\n", rc, sha256.Sum256([]byte(body))))
}

func TestShardsJudgesEachShardByItsOwnRecord(t *testing.T) {
	setup := func(t *testing.T) (dir, jobs string, logs [2]string) {

		dir = filepath.Join(t.TempDir(), "build scratch\tx")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		pkgList := filepath.Join(dir, "tests")
		if _, err := endline.WriteFile(pkgList, runToken, "./internal/app", "stay", []string{"TestA", "TestB", "TestC"}); err != nil {
			t.Fatal(err)
		}
		var rows []string
		for i, names := range [][]string{{"TestA", "TestC"}, {"TestB"}} {
			exp := filepath.Join(dir, fmt.Sprintf("%d.tests", i))
			if _, err := endline.WriteFile(exp, runToken, "./internal/app", fmt.Sprintf("shard-%d.tests", i), names); err != nil {
				t.Fatal(err)
			}
			logs[i] = filepath.Join(dir, fmt.Sprintf("%d.log", i))
			var body strings.Builder
			for _, n := range names {
				fmt.Fprintf(&body, "=== RUN   %s\n--- PASS: %s (5.00s)\n", n, n)
			}
			body.WriteString("ok  \tfixture/internal/app\t5.0s\n")
			finished(t, logs[i], body.String(), 0)
			rows = append(rows, strings.Join([]string{fmt.Sprint(100 + i), logs[i], exp, "./internal/app", pkgList, "-"}, "\n"))
		}
		jobs = filepath.Join(dir, "jobs")
		writeFile(t, jobs, strings.Join(rows, "\n")+"\n")
		return dir, jobs, logs
	}
	call2 := func(dir, jobs, started string) (int, string, string) {
		return call(shards, "-run", runToken, "-scope", "app", "-role", "stay", jobs, started, filepath.Join(dir, "scope-logs"))
	}

	t.Run("its sections cannot be written", func(t *testing.T) {
		dir, jobs, _ := setup(t)
		var errb strings.Builder
		if rc := shards([]string{"-run", runToken, "-scope", "app", "-role", "stay", jobs, "2", filepath.Join(dir, "scope-logs")}, failingWriter{}, &errb); rc != 1 ||
			!strings.Contains(errb.String(), "sections could not be written") {
			t.Fatalf("shards with its output refused: %d %q", rc, errb.String())
		}
		if _, err := os.Lstat(filepath.Join(dir, "scope-logs")); err == nil {
			t.Fatal("shards sealed its logs though its sections were not written")
		}
	})
	t.Run("every shard passed", func(t *testing.T) {
		dir, jobs, logs := setup(t)
		refs := refsTo(t)
		rc, out, msg := call2(dir, jobs, "2")
		if rc != 0 || !strings.Contains(out, "ok  \tfixture/internal/app\t5.0s\n=== TIMINGS scope=app shard=0 ===\n--- PASS: TestA (5.00s)\n") {
			t.Fatalf("shards: %d %q %s", rc, out, msg)
		}

		ref := strings.TrimSuffix(refs.String(), "\n")
		if strings.Contains(out, ref) || strings.Count(refs.String(), "\n") != 1 {
			t.Fatalf("shards wrote its ref %q apart from its sections %q", refs.String(), out)
		}
		got, _, err := endline.ReadRef(ref, runToken, "-", "logs")
		if err != nil || len(got) != 2 || !strings.HasSuffix(got[0], " "+logs[0]) || !strings.HasSuffix(got[1], " "+logs[1]) || len(strings.SplitN(got[0], " ", 2)[0]) != 64 {
			t.Fatalf("the sealed logs read %v, %v", got, err)
		}
	})
	for _, c := range []struct {
		name, started string
		change        func(t *testing.T, dir, jobs string, logs [2]string)
		out, msg      string
	}{
		{"a shard that exited nonzero", "2", func(t *testing.T, dir, jobs string, logs [2]string) {
			finished(t, logs[1], "=== RUN   TestB\n--- FAIL: TestB (0.10s)\nFAIL\n", 1)
		}, "=== FAILING SHARD " + "%1 (scope app; go test exited nonzero) ===", ""},
		{"a shard whose log changed after it ended", "2", func(t *testing.T, dir, jobs string, logs [2]string) {
			writeFile(t, logs[1], "=== RUN   TestB\nok  \tfixture/internal/app\t5.0s\nmore\n")
		}, "(scope app; its end is not known)", ""},
		{"a shard with no record", "2", func(t *testing.T, dir, jobs string, logs [2]string) {
			os.Remove(logs[1] + ".rc")
		}, "(scope app; its end is not known)", ""},
		{"a shard that ran another list", "2", func(t *testing.T, dir, jobs string, logs [2]string) {
			finished(t, logs[1], "=== RUN   TestC\nok  \tfixture/internal/app\t5.0s\n", 0)
		}, "(scope app; execution validation exited nonzero)", ""},
		{"a pass with no package result", "2", func(t *testing.T, dir, jobs string, logs [2]string) {
			finished(t, logs[1], "=== RUN   TestB\n--- PASS: TestB (5.00s)\n", 0)
		}, "=== SUSPECT SHARD ", "passing shard produced no package result"},
		{"a row lost", "2", func(t *testing.T, dir, jobs string, logs [2]string) {
			raw, _ := os.ReadFile(jobs)
			writeFile(t, jobs, strings.Join(strings.SplitAfter(string(raw), "\n")[:6], ""))
		}, "", "read back 1 of its 2 shards"},
		{"a row doubled", "2", func(t *testing.T, dir, jobs string, logs [2]string) {
			raw, _ := os.ReadFile(jobs)
			first := strings.Join(strings.SplitAfter(string(raw), "\n")[:6], "")
			writeFile(t, jobs, first+first)
		}, "", "names the log " + "%1" + " twice"},
		{"a row cut short", "2", func(t *testing.T, dir, jobs string, logs [2]string) {
			raw, _ := os.ReadFile(jobs)
			writeFile(t, jobs, string(raw)+"9\na\nb\n")
		}, "", "not rows of 6"},
		{"a file cut inside its last line", "2", func(t *testing.T, dir, jobs string, logs [2]string) {
			raw, _ := os.ReadFile(jobs)
			writeFile(t, jobs, string(raw[:len(raw)-1]))
		}, "", "is cut short"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir, jobs, logs := setup(t)
			c.change(t, dir, jobs, logs)
			rc, out, msg := call2(dir, jobs, c.started)
			want := strings.ReplaceAll(c.out, "%1", logs[1])
			c.msg = strings.ReplaceAll(c.msg, "%1", logs[0])
			if rc != 1 || (want != "" && !strings.Contains(out, want)) || (c.msg != "" && !strings.Contains(msg, c.msg)) {
				t.Fatalf("shards with %s: %d, want 1 printing %q and saying %q:\n%s\n%s", c.name, rc, want, c.msg, out, msg)
			}
			if _, err := os.Lstat(filepath.Join(dir, "scope-logs")); err == nil {
				t.Fatalf("shards with %s sealed the logs", c.name)
			}
		})
	}
	if rc, _, _ := call(shards, "-run", runToken, "-scope", "app", "-role", "other", "j", "1", "o"); rc != 2 {
		t.Fatal("shards with an unknown role: want 2")
	}
}

func TestShardsNoSkipsRefusesASkipOrATestNotPassed(t *testing.T) {
	setup := func(t *testing.T, body string) (dir, jobs, log string) {
		dir = t.TempDir()
		pkgList := filepath.Join(dir, "tests")
		if _, err := endline.WriteFile(pkgList, runToken, "./test/acceptance", "stay", []string{"TestA", "TestB"}); err != nil {
			t.Fatal(err)
		}
		exp := filepath.Join(dir, "0.tests")
		if _, err := endline.WriteFile(exp, runToken, "./test/acceptance", "shard-0.tests", []string{"TestA", "TestB"}); err != nil {
			t.Fatal(err)
		}
		log = filepath.Join(dir, "0.log")
		finished(t, log, body, 0)
		jobs = filepath.Join(dir, "jobs")
		writeFile(t, jobs, strings.Join([]string{"100", log, exp, "./test/acceptance", pkgList, "-"}, "\n")+"\n")
		return dir, jobs, log
	}
	judgeAs := func(dir, jobs string, flags ...string) (int, string, string) {
		args := append([]string{"-run", runToken, "-scope", "acceptance", "-role", "stay"}, flags...)
		return call(shards, append(args, jobs, "1", filepath.Join(dir, "scope-logs"))...)
	}
	judge := func(dir, jobs string, noSkips bool) (int, string, string) {
		args := []string{"-run", runToken, "-scope", "acceptance", "-role", "stay"}
		if noSkips {
			args = append(args, "-no-skips", "-import", "fixture/test/acceptance")
		}
		return call(shards, append(args, jobs, "1", filepath.Join(dir, "scope-logs"))...)
	}

	evIn := func(pkg, action, test, output string) string {
		e := map[string]any{"Time": "2026-11-29T22:00:00Z", "Action": action, "Package": pkg}
		if test != "" {
			e["Test"] = test
		}
		if output != "" {
			e["Output"] = output
		}
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		return string(b) + "\n"
	}
	ev := func(action, test, output string) string { return evIn("fixture/test/acceptance", action, test, output) }

	term := func(action string, elapsed float64) string {
		b, err := json.Marshal(map[string]any{"Time": "2026-11-29T22:00:00Z", "Action": action, "Package": "fixture/test/acceptance", "Elapsed": elapsed})
		if err != nil {
			t.Fatal(err)
		}
		return string(b) + "\n"
	}
	passedIn := func(pkg, name string, said ...string) string {
		s := evIn(pkg, "run", name, "") + evIn(pkg, "output", name, "=== RUN   "+name+"\n")
		for _, line := range said {
			s += evIn(pkg, "output", name, line)
		}
		return s + evIn(pkg, "output", name, "--- PASS: "+name+" (0.01s)\n") + evIn(pkg, "pass", name, "")
	}
	passed := func(name string, said ...string) string { return passedIn("fixture/test/acceptance", name, said...) }
	pkgOK := ev("output", "", "PASS\n") + ev("output", "", "ok  \tfixture/test/acceptance\t0.1s\n") + term("pass", 0.1)
	start := ev("start", "", "")

	lookalike := []string{"    a_test.go:9: two lines\n", "        --- SKIP: TestA/fake (0.00s)\n"}
	nestedSkip := ev("run", "TestB", "") + ev("output", "TestB", "=== RUN   TestB\n") + ev("run", "TestB/one", "") +
		ev("output", "TestB/one", "=== RUN   TestB/one\n") + ev("output", "TestB/one", "--- SKIP: TestB/one (0.00s)\n") +
		ev("skip", "TestB/one", "") + ev("output", "TestB", "--- PASS: TestB (0.01s)\n") + ev("pass", "TestB", "")

	otherResult := ev("output", "", "ok  \tfixture/test/other\t9.9s\n")
	for _, c := range []struct{ name, body string }{
		{"every test passed", start + passed("TestA") + passed("TestB") + pkgOK},
		{"a passing test's text that reads as a skip record", start + passed("TestA", lookalike...) + passed("TestB") + pkgOK},
		{"another package's result line in the output", start + passed("TestA") + passed("TestB") + otherResult + pkgOK},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir, jobs, _ := setup(t, c.body)
			refsTo(t)
			rc, out, msg := judge(dir, jobs, true)
			if rc != 0 || !strings.Contains(out, "ok  \tfixture/test/acceptance\t0.100s\n") || strings.Contains(out, "fixture/test/other") {
				t.Fatalf("shards -no-skips with %s: %d, want 0 showing the event's result line alone:\n%s\n%s", c.name, rc, out, msg)
			}
			if _, err := os.Lstat(filepath.Join(dir, "scope-logs")); err != nil {
				t.Fatalf("shards -no-skips with %s passed but sealed no logs: %v", c.name, err)
			}
		})
	}
	topSkip := ev("run", "TestB", "") + ev("output", "TestB", "=== RUN   TestB\n") + ev("output", "TestB", "--- SKIP: TestB (0.00s)\n") + ev("skip", "TestB", "")
	allPassed := start + passed("TestA") + passed("TestB") + pkgOK
	for _, c := range []struct{ name, body, why, names string }{
		{"a top-level test skipped", start + passed("TestA") + topSkip + pkgOK, "a test skipped in a scope that allows none", "skipped: TestB"},
		{"a subtest skipped", start + passed("TestA") + nestedSkip + pkgOK, "a test skipped in a scope that allows none", "skipped: TestB/one"},
		{"a real skip beside a test's text that reads as one", start + passed("TestA", lookalike...) + nestedSkip + pkgOK, "a test skipped in a scope that allows none", "skipped: TestB/one"},
		{"a test that ran with no pass", start + passed("TestA") + ev("run", "TestB", "") + ev("output", "TestB", "=== RUN   TestB\n") + pkgOK, "the top-level tests passed are not the assigned tests", "passed: TestA"},
		{"a log cut inside its last event", allPassed[:len(allPassed)-8], "its log is not go test -json output of its package", "is not a test event"},
		{"a line that is not an event", start + passed("TestA") + "--- PASS: TestB (0.01s)\n" + passed("TestB") + pkgOK, "its log is not go test -json output of its package", "is not a test event"},
		{"no package terminal, beside a result line", start + passed("TestA") + passed("TestB") + ev("output", "", "PASS\n") + ev("output", "", "ok  \tfixture/test/acceptance\t0.1s\n"), "the log does not end its package with a pass", "package terminal events: [], want one pass"},
		{"the package's terminal a fail", start + passed("TestA") + passed("TestB") + ev("output", "", "ok  \tfixture/test/acceptance\t0.1s\n") + ev("fail", "", ""), "the log does not end its package with a pass", "package terminal events: [fail fixture/test/acceptance]"},
		{"another package's terminal", start + passed("TestA") + passed("TestB") + ev("output", "", "ok  \tfixture/test/acceptance\t0.1s\n") + evIn("fixture/test/other", "pass", "", ""), "its log is not go test -json output of its package", `is an event of package "fixture/test/other", not of fixture/test/acceptance`},
		{"another package's tests beside this package's terminal", start + passedIn("fixture/test/other", "TestA") + passedIn("fixture/test/other", "TestB") + pkgOK, "its log is not go test -json output of its package", `line 2 of the log is an event of package "fixture/test/other", not of fixture/test/acceptance`},
		{"the same ending under another import path", start + passedIn("other.example/test/acceptance", "TestA") + passedIn("other.example/test/acceptance", "TestB") + pkgOK, "its log is not go test -json output of its package", `line 2 of the log is an event of package "other.example/test/acceptance", not of fixture/test/acceptance`},
		{"two terminals", allPassed + ev("pass", "", ""), "the log does not end its package with a pass", "package terminal events: [pass fixture/test/acceptance; pass fixture/test/acceptance]"},
		{"a text log", "=== RUN   TestA\n--- PASS: TestA (0.01s)\n=== RUN   TestB\n--- PASS: TestB (0.01s)\nok  \tfixture/test/acceptance\t0.1s\n", "its log is not go test -json output of its package", "line 1 of the log is not a test event"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir, jobs, log := setup(t, c.body)
			refsTo(t)
			rc, out, msg := judge(dir, jobs, true)
			want := "=== FAILING SHARD " + log + " (scope acceptance; " + c.why + ") ==="
			if rc != 1 || !strings.Contains(out, want) || !strings.Contains(out, c.names) {
				t.Fatalf("shards -no-skips with %s: %d, want 1 printing %q and %q:\n%s\n%s", c.name, rc, want, c.names, out, msg)
			}
			if _, err := os.Lstat(filepath.Join(dir, "scope-logs")); err == nil {
				t.Fatalf("shards -no-skips with %s sealed the logs", c.name)
			}
		})
	}

	t.Run("an import path that is not the row's package", func(t *testing.T) {
		dir, jobs, log := setup(t, allPassed)
		refsTo(t)
		rc, out, msg := judgeAs(dir, jobs, "-no-skips", "-import", "fixture/test/other")
		want := "=== FAILING SHARD " + log + " (scope acceptance; the import path given is not the package this shard ran) ==="
		if rc != 1 || !strings.Contains(out, want) {
			t.Fatalf("shards -no-skips -import of another package: %d, want 1 printing %q:\n%s\n%s", rc, want, out, msg)
		}
	})
	for _, flags := range [][]string{{"-no-skips"}, {"-import", "fixture/test/acceptance"}} {
		t.Run("the switch "+flags[0]+" alone", func(t *testing.T) {
			dir, jobs, _ := setup(t, allPassed)
			if rc, _, _ := judgeAs(dir, jobs, flags...); rc != 2 {
				t.Fatalf("shards %v: %d, want the usage refusal, 2", flags, rc)
			}
		})
	}
	t.Run("a skip without the switch", func(t *testing.T) {
		dir, jobs, _ := setup(t, "=== RUN   TestA\n--- PASS: TestA (0.01s)\n=== RUN   TestB\n    b_test.go:9: not here\n--- SKIP: TestB (0.00s)\nok  \tfixture/test/acceptance\t0.1s\n")
		refsTo(t)
		if rc, out, msg := judge(dir, jobs, false); rc != 0 {
			t.Fatalf("shards without -no-skips refused a skip, which is the skip report's: %d\n%s\n%s", rc, out, msg)
		}
	})
}

func TestScopesWritesEachChildAsItIsRead(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "app.log"), filepath.Join(dir, "rest.log")
	finished(t, a, "race scope app: PASS\n", 0)
	finished(t, b, "race scope rest: PASS\n", 0)
	jobs := filepath.Join(dir, "scopes")
	writeFile(t, jobs, "1\napp\n"+a+"\n2\nrest\n"+b+"\n")
	w := &oneWrite{}
	var errb strings.Builder
	if rc := scopes([]string{jobs, "2", dir, "app", "rest"}, w, &errb); rc != 1 || !strings.Contains(errb.String(), "scope rest's sections could not be written") {
		t.Fatalf("scopes with its second section refused: %d %q", rc, errb.String())
	}
	if want := "=== SCOPE app (ok) log " + a + " ===\nrace scope app: PASS\n=== END SCOPE app ===\n"; w.got != want {
		t.Fatalf("scopes delivered %q before the refusal, want the first child's section alone, %q", w.got, want)
	}
}

type oneWrite struct {
	got string
	n   int
}

func (w *oneWrite) Write(p []byte) (int, error) {
	if w.n++; w.n > 1 {
		return 0, errors.New("the scope log takes no more")
	}
	w.got += string(p)
	return len(p), nil
}

func TestScopesJudgesEachChildByItsOwnRecord(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "build scratch")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	a, b := filepath.Join(dir, "app.log"), filepath.Join(dir, "rest.log")
	finished(t, a, "race scope app: PASS\n", 0)
	finished(t, b, "race scope rest: PASS\n", 0)
	jobs := filepath.Join(dir, "scopes")
	row := func(pid, scope, log string) string { return pid + "\n" + scope + "\n" + log + "\n" }
	writeFile(t, jobs, row("1", "app", a)+row("2", "rest", b))
	rc, out, msg := call(scopes, jobs, "2", dir, "app", "rest")
	if rc != 0 || out != "=== SCOPE app (ok) log "+a+" ===\nrace scope app: PASS\n=== END SCOPE app ===\n=== SCOPE rest (ok) log "+b+" ===\nrace scope rest: PASS\n=== END SCOPE rest ===\n" {
		t.Fatalf("scopes: %d %q %s", rc, out, msg)
	}
	if rc, _, msg := call(scopes, jobs, "3", dir, "app", "rest", "browser"); rc != 1 || !strings.Contains(msg, "read back 2 of the 3 scopes started") {
		t.Fatalf("scopes with a row lost: %d %q", rc, msg)
	}
	finished(t, b, "race scope rest: FAIL\n", 1)
	if rc, out, _ := call(scopes, jobs, "2", dir, "app", "rest"); rc != 1 || !strings.Contains(out, "=== SCOPE rest (FAILED) log "+b+" ===\nrace scope rest: FAIL\n") {
		t.Fatalf("scopes with one failed: %d %q", rc, out)
	}

	for name, rows := range map[string]string{
		"the passing row twice":           row("1", "app", a) + row("1", "app", a),
		"two scopes naming the one log":   row("1", "app", a) + row("2", "rest", a),
		"the rows in another order":       row("2", "rest", b) + row("1", "app", a),
		"a row naming a log of no launch": row("1", "app", a) + row("2", "rest", filepath.Join(dir, "other.log")),
	} {
		writeFile(t, jobs, rows)
		if rc, out, msg := call(scopes, jobs, "2", dir, "app", "rest"); rc != 1 || !strings.Contains(msg, "as it was started") {
			t.Errorf("scopes with %s: %d, want 1 refusing the row:\n%s\n%s", name, rc, out, msg)
		}
	}
	writeFile(t, jobs, row("1", "app", a)+row("2", "rest", b))
	os.Remove(b + ".rc")
	if rc, out, _ := call(scopes, jobs, "2", dir, "app", "rest"); rc != 1 || !strings.Contains(out, "=== SCOPE rest (FAILED)") || !strings.Contains(out, "cannot be read") {
		t.Fatalf("scopes with a record missing: %d %q", rc, out)
	}
	if rc, _, _ := call(scopes, jobs, "2", dir, "app"); rc != 2 {
		t.Fatal("scopes with fewer scopes named than started: want 2")
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("the scope log takes no more") }

func TestTheJudgingCallsFailWhenTheirLinesCannotBeWritten(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "rest.log")
	finished(t, log, "--- PASS: TestA (0.10s)\nok  \tfixture/x\t0.1s\n", 0)
	out := filepath.Join(dir, "rest-logs")
	var errb strings.Builder
	if rc := job([]string{"-run", runToken, log, out}, failingWriter{}, &errb); rc != 1 || !strings.Contains(errb.String(), "summaries could not be written") {
		t.Fatalf("job with its output refused: %d %q", rc, errb.String())
	}
	if _, err := os.Lstat(out); err == nil {
		t.Fatal("job sealed its list though its summaries were not written")
	}
	refs := refsTo(t)
	if rc, _, msg := call(job, "-run", runToken, log, out); rc != 0 || !strings.HasPrefix(refs.String(), out+"@") {
		t.Fatalf("the same job with its output taken: %d %s %q", rc, msg, refs.String())
	}
	a := filepath.Join(dir, "app.log")
	finished(t, a, "race scope app: PASS\n", 0)
	jobs := filepath.Join(dir, "scopes")
	writeFile(t, jobs, "1\napp\n"+a+"\n")
	errb.Reset()
	if rc := scopes([]string{jobs, "1", dir, "app"}, failingWriter{}, &errb); rc != 1 || !strings.Contains(errb.String(), "sections could not be written") {
		t.Fatalf("scopes with its output refused: %d %q", rc, errb.String())
	}
}

func TestTheJudgingCallsFailWithNoDescriptorForTheirRef(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "rest.log")
	finished(t, log, "--- PASS: TestA (0.10s)\nok  \tfixture/x\t0.1s\n", 0)
	if rc, _, msg := call(job, "-run", runToken, log, filepath.Join(dir, "rest-logs")); rc != 1 || !strings.Contains(msg, "no descriptor was opened for the ref") {
		t.Fatalf("job with no descriptor for its ref: %d %q", rc, msg)
	}
}
