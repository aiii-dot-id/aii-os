//go:build unix

package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/aiii-dot-id/aii-os/test/scopedecide/endline"
	"github.com/aiii-dot-id/aii-os/test/scopedecide/engines"
	"github.com/aiii-dot-id/aii-os/test/scopedecide/execution"
	"github.com/aiii-dot-id/aii-os/test/scopedecide/opener"
	"github.com/aiii-dot-id/aii-os/test/scopedecide/plan"
	"github.com/aiii-dot-id/aii-os/test/scopedecide/weights"
)

const selfScopeLog = `=== SCOPE sample (ok) log /nowhere/sample.log ===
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

const selfBrowserLog = `=== BROWSER TIMINGS package=fixture/internal/sample shard=0 ===
--- PASS: TestPage (9.00s)
--- PASS: TestQuick (1.00s)
=== BROWSER TIMINGS package=fixture/internal/sample shard=1 ===
--- PASS: TestOtherPage (6.50s)
race scope browser: engine subtests passed: blink-chrome 2, blink-edge 0, gecko-firefox 2, webkit-playwright 2
race scope browser: PASS (3 tests in 1 packages, 2 processes, one test at a time in each)
`

const selfEnginesLog = `=== RUN   TestRig
    --- PASS: TestRig/blink-chrome (1.00s)
    --- PASS: TestRig/webkit-playwright (1.00s)
--- PASS: TestRig (2.00s)
        --- PASS: TestSize/390x844/webkit-playwright (1.00s)
        --- SKIP: TestLeft/webkit-playwright/tab_closed (0.00s)
    --- PASS: TestLeft/webkit-playwright (0.50s)
    --- SKIP: TestOther/webkit-playwright (0.00s)
    --- FAIL: TestBroken/webkit-playwright (0.10s)
    --- PASS: TestRepeated/webkit-playwright#01 (0.20s)
`

var selfTests = []string{"TestAlpha", "TestBravo", "TestCharlie", "TestDelta", "TestEcho", "TestFoxtrot", "Example", "FuzzHotel"}

func selfTest(args []string, stdout, stderr io.Writer) int {
	if len(args) != 2 {
		usage(stderr)
		return 2
	}
	if err := selfChecks(args[0], args[1]); err != nil {
		say(stderr, "self-test: %v", err)
		return 1
	}
	return answer(stdout, "self-test's PASS line", "race scope self-test: PASS (exact plan and execution accepted; duplicate and omission rejected; weights read from a passing log only; engine subtests counted)\n", stderr)
}

func mainOf(main func([]string, io.Writer, io.Writer) int, args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	rc := main(args, &out, &errb)
	return rc, out.String(), errb.String()
}

func refused(what string, rc int, msg, want string) error {
	if rc == 0 {
		return fmt.Errorf("%s was accepted", what)
	}
	if !strings.Contains(msg, want) {
		return fmt.Errorf("%s was refused for another reason: %q, not %q", what, strings.TrimSpace(msg), want)
	}
	return nil
}

type selfFixtures struct {
	dir, run string
}

func (c *selfFixtures) at(name string) string { return filepath.Join(c.dir, "self-"+name) }

func (c *selfFixtures) write(name, body string) (string, error) {
	p := c.at(name)
	return p, os.WriteFile(p, []byte(body), 0o600)
}

func (c *selfFixtures) sealed(name string, names ...string) (string, string, error) {
	p := c.at(name)
	rc, out, msg := mainOf(seal, append([]string{"-run", c.run, "-pkg", "sample", "-role", "self", p}, names...)...)
	if rc != 0 {
		return "", "", fmt.Errorf("the fixture %s could not be sealed: %s", name, msg)
	}
	return p, strings.TrimSuffix(out, "\n"), nil
}

func (c *selfFixtures) planned(tests, dir, count, weights string) ([]string, error) {
	rc, out, msg := mainOf(plan.Main, "-run", c.run, "-role", "self", tests, dir, count, weights, "sample")
	if rc != 0 {
		return nil, fmt.Errorf("the plan %s was rejected: %s", dir, msg)
	}
	refs, err := endline.ReadManifest(strings.TrimSuffix(out, "\n"), c.run, "sample", "plan")
	if err != nil {
		return nil, fmt.Errorf("the plan %s's manifest could not be read: %w", dir, err)
	}
	files := make([]string, len(refs))
	for i, r := range refs {
		f, err := endline.OpenRef(r)
		if err != nil {
			return nil, fmt.Errorf("the plan %s could not be read back by its manifest: %w", dir, err)
		}
		files[i] = string(f.Bytes())
	}
	return files, nil
}

func selfChecks(dir, run string) error {
	c := &selfFixtures{dir: dir, run: run}
	tests, testsRef, err := c.sealed("tests", selfTests...)
	if err != nil {
		return err
	}
	for _, check := range []func(string) error{c.dealtChecks, c.refusalChecks} {
		if err := check(tests); err != nil {
			return err
		}
	}
	exact, err := c.executionChecks(testsRef)
	if err != nil {
		return err
	}
	scope, err := c.weightChecks(tests, exact)
	if err != nil {
		return err
	}
	if err := c.browserWeightChecks(scope); err != nil {
		return err
	}
	return c.engineChecks()
}

func (c *selfFixtures) dealtChecks(tests string) error {
	if _, err := c.planned(tests, c.at("plan"), "4", c.at("no-weights")); err != nil {
		return fmt.Errorf("valid exact-once plan was rejected: %w", err)
	}

	w, err := c.write("weights", "sample TestAlpha 30\nsample TestBravo 20\nsample TestCharlie 20\nother TestDelta 99\n")
	if err != nil {
		return err
	}
	files, err := c.planned(tests, c.at("weighted"), "4", w)
	if err != nil {
		return fmt.Errorf("valid weighted plan was rejected: %w", err)
	}
	if len(files) != 8 || files[1] != "^(TestAlpha)$\n" {
		return fmt.Errorf("the heaviest test did not get a shard to itself: %q", files)
	}
	holding := map[string]int{}
	for i := 0; i < 4; i++ {
		for _, line := range strings.Split(files[2*i], "\n") {
			switch line {
			case "TestAlpha", "TestBravo", "TestCharlie":
				holding[line]++
				holding[fmt.Sprintf("shard %d", i)]++
			}
		}
	}
	for _, heavy := range []string{"TestAlpha", "TestBravo", "TestCharlie"} {
		if holding[heavy] != 1 {
			return fmt.Errorf("%s is not on exactly one shard", heavy)
		}
	}
	for i := 0; i < 4; i++ {
		if holding[fmt.Sprintf("shard %d", i)] > 1 {
			return fmt.Errorf("two of the three heaviest tests share a shard")
		}
	}
	if !strings.Contains(files[6], "TestDelta\n") {
		return fmt.Errorf("a listing for another package moved a test")
	}
	return nil
}

func (c *selfFixtures) refusalChecks(tests string) error {

	twice, _, err := c.sealed("tests-twice", "TestAlpha", "TestBravo", "TestAlpha", "TestCharlie")
	if err != nil {
		return err
	}
	rc, _, msg := mainOf(plan.Main, "-run", c.run, "-role", "self", twice, c.at("plan-twice"), "2", c.at("no-weights"), "sample")
	if err := refused("duplicate assignment", rc, msg, "duplicate test assignment: TestAlpha"); err != nil {
		return err
	}
	held := c.at("plan-held")
	if err := os.Mkdir(held, 0o700); err != nil {
		return err
	}

	const planted = "planted, not plan's\n"
	if err := os.WriteFile(filepath.Join(held, "1.tests"), []byte(planted), 0o600); err != nil {
		return err
	}
	rc, _, msg = mainOf(plan.Main, "-run", c.run, "-role", "self", tests, held, "4", c.at("no-weights"), "sample")
	if err := refused("a plan written over a shard already there", rc, msg, "write shard 1 tests: open "+filepath.Join(held, "1.tests")+": file exists"); err != nil {
		return err
	}

	if _, err := opener.Read(filepath.Join(held, "1.tests"), opener.Digest(fmt.Sprintf("%x", sha256.Sum256([]byte(planted))))); err != nil {
		return fmt.Errorf("the shard already there was changed by the refused plan: %w", err)
	}
	return nil
}

func (c *selfFixtures) executionChecks(tests string) (string, error) {

	var log strings.Builder
	for _, n := range selfTests {
		fmt.Fprintf(&log, "=== RUN   %s\n", n)
	}
	log.WriteString("=== RUN   TestAlpha/subtest\n")

	exact, err := c.write("execution.log", log.String())
	if err != nil {
		return "", err
	}
	if rc, _, msg := mainOf(execution.Main, "-run", c.run, "-pkg", "sample", "-role", "self", "-sha", fmt.Sprintf("%x", sha256.Sum256([]byte(log.String()))), tests, exact, c.at("execution-exact")); rc != 0 {
		return "", fmt.Errorf("exact execution evidence was rejected: %s", msg)
	}
	omittedLog := strings.SplitN(log.String(), "\n", 2)[1]
	omitted, err := c.write("execution-omitted.log", omittedLog)
	if err != nil {
		return "", err
	}
	rc, _, msg := mainOf(execution.Main, "-run", c.run, "-pkg", "sample", "-role", "self", "-sha", fmt.Sprintf("%x", sha256.Sum256([]byte(omittedLog))), tests, omitted, c.at("execution-omitted"))
	if err := refused("omitted execution", rc, msg, "executed top-level tests differ from assigned tests"); err != nil {
		return "", err
	}
	return exact, nil
}

func (c *selfFixtures) weightChecks(tests, exact string) (string, error) {

	scope, err := c.write("scope.log", selfScopeLog)
	if err != nil {
		return "", err
	}
	rc, made, msg := mainOf(weights.Main, scope)
	if rc != 0 {
		return "", fmt.Errorf("a passing scope log yielded no weights: %s", msg)
	}
	if got := strings.Join(uncommented(made), ";"); got != "sample TestAlpha 30.0;sample Example 12.5;sample TestDelta 4.1" {
		return "", fmt.Errorf("weights read from a scope log are wrong: %s", got)
	}
	if !strings.Contains(made, "\n#   <package basename> <TestName> <seconds>\n") {
		return "", fmt.Errorf("the weights were printed without the file's heading")
	}
	madeFile, err := c.write("made-weights", made)
	if err != nil {
		return "", err
	}
	files, err := c.planned(tests, c.at("reweighted"), "4", madeFile)
	if err != nil {
		return "", fmt.Errorf("weights read from a scope log dealt an invalid plan: %w", err)
	}
	if files[1] != "^(TestAlpha)$\n" {
		return "", fmt.Errorf("weights read from a scope log did not put the heaviest test first: %q", files[1])
	}
	failedScope, err := c.write("scope-failed.log", strings.Replace(selfScopeLog, "race scope sample: PASS (2 exact-once shards)\n", "", 1))
	if err != nil {
		return "", err
	}
	rc, _, msg = mainOf(weights.Main, failedScope)
	if err := refused("weights from a scope that did not pass", rc, msg, "scope sample did not pass in "+failedScope); err != nil {
		return "", err
	}
	rc, _, msg = mainOf(weights.Main, exact)
	if err := refused("weights from a log with no timings", rc, msg, exact+" holds no timings"); err != nil {
		return "", err
	}
	return scope, nil
}

func (c *selfFixtures) browserWeightChecks(scope string) error {

	browser, err := c.write("browser.log", selfBrowserLog)
	if err != nil {
		return err
	}
	rc, made, msg := mainOf(weights.Main, scope, browser)
	if rc != 0 {
		return fmt.Errorf("a passing scope log and a passing browser log yielded no weights: %s", msg)
	}
	got := uncommented(made)
	sort.Strings(got)
	if strings.Join(got, ";") != "sample Example 12.5;sample TestAlpha 30.0;sample TestDelta 4.1;sample TestOtherPage 6.5;sample TestPage 9.0" {
		return fmt.Errorf("weights read from a scope log and a browser log are wrong: %s", strings.Join(got, ";"))
	}
	partialLog := strings.Replace(selfBrowserLog, "race scope browser: PASS (3 tests in 1 packages, 2 processes, one test at a time in each)\n", "", 1)
	partial, err := c.write("browser-partial.log", partialLog)
	if err != nil {
		return err
	}
	mixed, err := c.write("mixed.log", selfScopeLog+partialLog)
	if err != nil {
		return err
	}
	empty, err := c.write("browser-empty.log", "")
	if err != nil {
		return err
	}
	cut, err := c.write("browser-cut.log", "race scope browser: engine subtests passed: blink-chrome 2, blink-edge 0, gecko-firefox 2, webkit-playwright 2\n")
	if err != nil {
		return err
	}
	for _, c := range []struct {
		what string
		logs []string
		want string
	}{
		{"a passing scope log vouching for a browser log that did not pass", []string{scope, partial}, "scope browser (sample) did not pass in " + partial},
		{"a sharded scope's PASS vouching for the browser timings in the same log", []string{mixed}, "scope browser (sample) did not pass in " + mixed},
		{"an earlier browser log's PASS vouching for a later one that did not pass", []string{browser, partial}, "scope browser (sample) did not pass in " + partial},
		{"weights beside an empty browser log", []string{scope, empty}, empty + " holds no timings"},
		{"weights beside a browser log cut before its first timings", []string{scope, cut}, cut + " holds no timings"},
	} {
		rc, _, msg := mainOf(weights.Main, c.logs...)
		if err := refused(c.what, rc, msg, c.want); err != nil {
			return err
		}
	}
	return nil
}

func (c *selfFixtures) engineChecks() error {

	enginesLog, err := c.write("engines.log", selfEnginesLog)
	if err != nil {
		return err
	}
	rc, list, msg := mainOf(seal, "-run", c.run, "-pkg", "-", "-role", "logs", c.at("engine-logs"), fmt.Sprintf("%x %s", sha256.Sum256([]byte(selfEnginesLog)), enginesLog))
	if rc != 0 {
		return fmt.Errorf("the engine logs could not be sealed: %s", msg)
	}
	rc, counted, msg := mainOf(engines.Main, "-run", c.run, strings.TrimSuffix(list, "\n"))
	if rc != 0 {
		return fmt.Errorf("the engine subtests could not be counted: %s", msg)
	}
	if strings.TrimSpace(counted) != "blink-chrome 1, blink-edge 0, gecko-firefox 0, webkit-playwright 4" {
		return fmt.Errorf("engine subtests were miscounted: %s", strings.TrimSpace(counted))
	}
	return nil
}

func uncommented(made string) []string {
	var out []string
	for _, l := range strings.Split(strings.TrimSuffix(made, "\n"), "\n") {
		if l != "" && !strings.HasPrefix(l, "#") {
			out = append(out, l)
		}
	}
	return out
}
