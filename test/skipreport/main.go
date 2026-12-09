// skipreport reads what `go test` printed, as -json events or as -v text,
// and says which tests were skipped and why. Given the list of
// release-critical tests it also refuses a run in which a listed test,
// required on this platform, was skipped or did not run.
//
// A run that exits 0 says its tests passed; it does not say they ran. On
// 2026-10-11 a native run on Windows passed with every test of three
// updater changes skipped, because the rig they share skipped itself
// there. This is what reads the difference.
//
//	go run ./test/skipreport -platform linux|darwin|windows [-critical FILE [-answered REF [-answered-source RUN]]] [-whole] [-no-fail] [-elsewhere REF] (LOG@SHA256... | -run RUN -logs REF)
//
// Every file but the release-critical list is named by its ref, PATH@SHA256
// (sealed.go), and read once, held to that digest (held_unix.go); with
// -elsewhere, -run names the run its lists were sealed for. The skip list is
// printed for every run. With -critical, an entry of FILE
// that names this platform must have run and passed in a package the logs
// cover; with -whole, in the logs at all (a run of every package, where a
// package that never appears is a test that did not run). With -no-fail,
// the run said it passed: a fail event in its logs, a test's or a
// package's, refuses it, as decoded here, where a search for the words
// could miss one. A line shaped as an event, an
// object whatever spaces lead it, that does not decode as one is damaged:
// with -no-fail that refuses the run too, for its events cannot all be
// read. With -elsewhere,
// some top-level tests of the packages the logs cover were given to another
// run (the race scopes give the tests that drive a browser a scope of their
// own, and that scope leaves the rest of their packages to theirs): an entry
// whose test is listed there is that run's to answer for. Every other entry
// is held as before, so one whose test is gone from its package still fails.
//
// A TEST WITH A DEDICATED PHASE IS JUDGED BY THAT PHASE. The
// Windows native run runs the ordinary suite, where the voice qualification
// rightly skips without its inputs, and then the qualification alone, with
// them, into the same log, after the line "NATIVE_DEDICATED <package>
// <Test>". For the tests in dedicatedTests, and those alone, a log that holds
// that line is judged by what follows it: a skip or a missing result there
// fails as any listed test's would, and the ordinary suite's skip is
// reported as answered by the dedicated phase. A log without the line holds
// the test to the ordinary suite, as every other test is: a required test
// that only skipped there fails. A fail event anywhere is counted as before.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"strings"
)

// A test is named by its package's import path and its own name, a
// subtest's with its parents'.
type test struct{ pkg, name string }

// results is what a run did with each test it started, and the packages
// it finished.
type results struct {
	passed   map[test]bool
	skipped  map[test]string // the reason the test gave, "" when it gave none
	packages map[string]bool
	fails    int // fail events: a test's or a package's, -json or -v
	damaged  int // lines shaped as an event that do not decode as one

	// A dedicated test's results before its phase began, held until the
	// logs are read (settle), and the dedicated phases the logs began.
	heldPass map[test]bool
	heldSkip map[test]string
	inPhase  map[string]bool

	// The tests this gate's unprivileged stage ran as nobody and passed
	// (readAnswered), and the release-critical skips they answered (judge).
	answered   map[test]bool
	answeredBy []string
}

func newResults() *results {
	return &results{passed: map[test]bool{}, skipped: map[test]string{}, packages: map[string]bool{},
		heldPass: map[test]bool{}, heldSkip: map[test]string{}, inPhase: map[string]bool{}}
}

// dedicatedTests are the tests a native run runs again on their own, after
// the ordinary suite, as "<package> <Test>" in the critical list's form.
var dedicatedTests = []string{"internal/pluginhost TestWindowsVoiceQualification"}

// dedicatedOf is the dedicated test t belongs to (itself or a parent), if any.
func dedicatedOf(t test) (string, bool) {
	top, _, _ := strings.Cut(t.name, "/")
	for _, d := range dedicatedTests {
		pkg, name, _ := strings.Cut(d, " ")
		if top == name && (t.pkg == pkg || strings.HasSuffix(t.pkg, "/"+pkg)) {
			return d, true
		}
	}
	return "", false
}

// record takes one test's pass or skip: a dedicated test's, before its
// phase began, is held.
func (r *results) record(t test, skip bool, why string) {
	if d, ok := dedicatedOf(t); ok && !r.inPhase[d] {
		if skip {
			r.heldSkip[t] = why
		} else {
			r.heldPass[t] = true
		}
		return
	}
	if skip {
		r.skipped[t] = why
	} else {
		r.passed[t] = true
	}
}

// settle ends the reading: a dedicated test whose phase never began is held
// to the ordinary suite after all; one whose phase began is judged by it, and
// its ordinary-suite skips are returned to be said as answered there.
func (r *results) settle() []string {
	var answered []string
	for t, why := range r.heldSkip {
		if d, _ := dedicatedOf(t); r.inPhase[d] {
			answered = append(answered, fmt.Sprintf("SKIPPED IN THE ORDINARY SUITE %s %s: %s; judged by its dedicated phase", t.pkg, t.name, orNoReason(why)))
			continue
		}
		r.skipped[t] = why
	}
	for t := range r.heldPass {
		if d, _ := dedicatedOf(t); !r.inPhase[d] {
			r.passed[t] = true
		}
	}
	r.heldPass, r.heldSkip = map[test]bool{}, map[test]string{}
	sort.Strings(answered)
	return answered
}

// event is the part of a `go test -json` line this reads.
type event struct {
	Action, Package, Test, Output string
}

// read takes one log, the bytes a reader of held_unix.go returned. A line that is a -json event is read as one; every
// other line is read as -v text, where a test's lines come before the
// result line of the package they belong to.
func (r *results) read(in io.Reader) error {
	said := map[test]string{} // the last thing a test logged, by -json
	var open test             // -v: the test whose output is being printed
	textSaid := map[string]string{}
	var pendingPass, pendingSkip []string // -v: results waiting for their package's line
	pendingWhy := map[string]string{}

	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 1<<20), 1<<26)
	for sc.Scan() {
		line := sc.Text()
		if d, ok := strings.CutPrefix(strings.TrimRight(line, "\r"), "NATIVE_DEDICATED "); ok {
			for _, known := range dedicatedTests {
				if d == known {
					r.inPhase[d] = true
					// What the test said in the ordinary suite is not why the
					// dedicated phase skipped it.
					for t := range said {
						if k, ok := dedicatedOf(t); ok && k == d {
							delete(said, t)
						}
					}
				}
			}
			continue
		}
		if strings.HasPrefix(strings.TrimLeft(line, " \t\r"), "{") {
			var e event
			if json.Unmarshal([]byte(line), &e) != nil || e.Action == "" {
				r.damaged++
			} else {
				t := test{e.Package, e.Test}
				if e.Action == "fail" {
					r.fails++
				}
				switch {
				case e.Test == "":
					if e.Action == "pass" || e.Action == "fail" || e.Action == "skip" {
						r.packages[e.Package] = true
					}
				case e.Action == "output":
					if why, ok := logLine(e.Output); ok {
						said[t] = why
					}
				case e.Action == "pass":
					r.record(t, false, "")
				case e.Action == "skip":
					r.record(t, true, said[t])
				}
				continue
			}
		}
		fields := strings.Fields(line)
		switch {
		case len(fields) >= 3 && strings.HasPrefix(line, "=== ") && (fields[1] == "RUN" || fields[1] == "CONT" || fields[1] == "NAME"):
			open = test{name: fields[2]}
		case len(fields) >= 3 && fields[0] == "---" && fields[1] == "PASS:":
			pendingPass = append(pendingPass, fields[2])
		case len(fields) >= 3 && fields[0] == "---" && fields[1] == "FAIL:":
			r.fails++
		case len(fields) >= 3 && fields[0] == "---" && fields[1] == "SKIP:":
			pendingSkip = append(pendingSkip, fields[2])
			pendingWhy[fields[2]] = textSaid[fields[2]]
		case len(fields) >= 2 && (strings.HasPrefix(line, "ok ") || strings.HasPrefix(line, "FAIL\t")) && strings.Contains(fields[1], "/"):
			pkg := fields[1]
			if strings.HasPrefix(line, "FAIL\t") {
				r.fails++
			}
			r.packages[pkg] = true
			for _, name := range pendingPass {
				r.record(test{pkg, name}, false, "")
			}
			for _, name := range pendingSkip {
				r.record(test{pkg, name}, true, pendingWhy[name])
			}
			pendingPass, pendingSkip = nil, nil
			pendingWhy, textSaid = map[string]string{}, map[string]string{}
			open = test{}
		default:
			if why, ok := logLine(line); ok && open.name != "" {
				textSaid[open.name] = why
			}
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	if len(pendingPass)+len(pendingSkip) > 0 {
		return fmt.Errorf("%d test results are followed by no package result: the log is cut short", len(pendingPass)+len(pendingSkip))
	}
	return nil
}

// logLine is the text of a line a test logged ("    file_test.go:12:
// why"), without its indent and its place in the source.
func logLine(s string) (string, bool) {
	t := strings.TrimSpace(s)
	if !strings.HasPrefix(s, "    ") || strings.HasPrefix(t, "---") || strings.HasPrefix(t, "===") {
		return "", false
	}
	if i := strings.Index(t, ".go:"); i >= 0 {
		if j := strings.Index(t[i:], ": "); j >= 0 {
			return t[i+j+2:], true
		}
	}
	return t, true
}

// A critical entry is one line of the list: a package, a test in it, and
// the platforms on which a release needs that test to have run.
type critical struct {
	pkg, name string
	platforms []string
}

var platforms = []string{"linux", "darwin", "windows"}

// parseCritical reads RAW, the list at PATH (readCritical). Its reader
// reads a regular file alone: a named pipe would hold the
// report, and any other source that ends at once would take every
// release-critical check away as an empty list.
func parseCritical(raw []byte, path string) ([]critical, error) {
	var list []critical
	seen := map[test]bool{}
	for n, line := range strings.Split(string(raw), "\n") {
		if i := strings.Index(line, "#"); i >= 0 {
			line = line[:i]
		}
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		if len(f) < 3 {
			return nil, fmt.Errorf("%s:%d: want a package, a test and at least one platform", path, n+1)
		}
		for _, p := range f[2:] {
			if !contains(platforms, p) {
				return nil, fmt.Errorf("%s:%d: %q is not a platform (%s)", path, n+1, p, strings.Join(platforms, ", "))
			}
		}
		if seen[test{f[0], f[1]}] {
			return nil, fmt.Errorf("%s:%d: %s %s is listed twice", path, n+1, f[0], f[1])
		}
		seen[test{f[0], f[1]}] = true
		list = append(list, critical{f[0], f[1], f[2:]})
	}
	return list, nil
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// in finds the package a list entry names among those a run finished: the
// list says "internal/updates", a run says the whole import path.
func (r *results) in(short string) (string, bool) {
	for pkg := range r.packages {
		if pkg == short || strings.HasSuffix(pkg, "/"+short) {
			return pkg, true
		}
	}
	return "", false
}

// The lines of the unprivileged stage's record (sealed.go, parseAnswered).
var (
	unprivilegedPass  = regexp.MustCompile(`^unprivileged: PASS \./(\S+) (\S+)$`)
	unprivilegedClose = regexp.MustCompile(`^unprivileged: PASS [0-9]+ top-level tests / [0-9]+ required entries across [0-9]+ packages, 0 skipped$`)
)

// rootSkip is the one reason such a skip may give: ranUnprivileged's, in
// internal/updates/unprivileged_test.go. A skip for any other reason is not
// answered, whatever the record holds.
const rootSkip = "this test does not run as root: root cannot observe what it checks, and nothing is handed to an unprivileged user; its evidence is the run as an ordinary account"

// judge is every listed test this platform needs that the run did not
// run and pass, one line each, naming which of the two it was, leaving out
// those whose top-level test was given elsewhere.
func judge(r *results, list []critical, platform string, whole bool, elsewhere map[test]bool) []string {
	var wrong []string
	for _, c := range list {
		if !contains(c.platforms, platform) {
			continue
		}
		if top, _, _ := strings.Cut(c.name, "/"); elsewhere[test{c.pkg, top}] {
			continue
		}
		pkg, ran := r.in(c.pkg)
		switch t := (test{pkg, c.name}); {
		case !ran && whole:
			wrong = append(wrong, fmt.Sprintf("RELEASE_CRITICAL_MISSING %s %s: its package did not run", c.pkg, c.name))
		case !ran:
		case hasSkip(r, t) && platform == "linux" && r.skipped[t] == rootSkip && r.answered[test{c.pkg, c.name}]:
			r.answeredBy = append(r.answeredBy, fmt.Sprintf("RELEASE_CRITICAL_ANSWERED %s %s: skipped here (%s); passed as nobody in this gate's unprivileged stage", c.pkg, c.name, orNoReason(r.skipped[t])))
		case hasSkip(r, t):
			wrong = append(wrong, fmt.Sprintf("RELEASE_CRITICAL_SKIPPED %s %s: %s", c.pkg, c.name, orNoReason(r.skipped[t])))
		case !r.passed[t]:
			wrong = append(wrong, fmt.Sprintf("RELEASE_CRITICAL_MISSING %s %s: the package ran and this test did not", c.pkg, c.name))
		}
	}
	return wrong
}

func hasSkip(r *results, t test) bool { _, ok := r.skipped[t]; return ok }

func orNoReason(s string) string {
	if s == "" {
		return "(the test gave no reason)"
	}
	return s
}

// refusedLine is said alone on standard output whenever the program exits 2,
// having refused what it was given (an unreadable or changed log, a ref or a
// list it cannot hold, a usage it does not take): a caller that runs it
// through go run, which relays 2 and 1 alike as 1, tells a refusal from a
// judged failure by this line.
const refusedLine = "SKIPREPORT_REFUSED"

// refused says refusedLine and exits 2. Every refusal's own words are on
// standard error before it.
func refused() {
	fmt.Println(refusedLine)
	os.Exit(2)
}

func main() {
	platform := flag.String("platform", "", "the platform the run was made on: "+strings.Join(platforms, ", "))
	list := flag.String("critical", "", "the list of release-critical tests")
	whole := flag.Bool("whole", false, "the logs are a run of every package")
	given := flag.String("elsewhere", "", "the ref of the manifest of the lists of top-level tests given to another run, one list a package, sealed for -run")
	noFail := flag.Bool("no-fail", false, "the run said it passed: a fail event in the logs refuses it")
	record := flag.String("answered", "", "the ref of the record of this gate's unprivileged stage (linux): a release-critical skip there is answered only by that stage's PASS of the same test")
	source := flag.String("answered-source", "", "with -answered, a native lane's run (commit, archive, invocation): the record answers only when its one binding line names it")
	run := flag.String("run", "", "with -logs or -elsewhere, the run token their lists were sealed for")
	logsList := flag.String("logs", "", "the ref of the sealed list of the logs a race scope checked, in place of LOG@SHA256...")
	flag.Parse()
	// A ref flag given is read, whatever its value: an empty ref is refused
	// by its reader, never taken for a flag left out (the page, 9.2).
	set := map[string]bool{}
	flag.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if !contains(platforms, *platform) || (flag.NArg() == 0) == !set["logs"] || (set["logs"] || set["elsewhere"]) != (*run != "") ||
		(*whole && set["elsewhere"]) || ((set["answered"] || set["elsewhere"]) && *list == "") || (set["answered-source"] && !set["answered"]) {
		fmt.Fprintln(os.Stderr, "usage: skipreport -platform linux|darwin|windows [-critical FILE [-answered REF [-answered-source RUN]] [-elsewhere REF]] [-whole] [-no-fail] (LOG@SHA256... | -logs REF) [-run RUN]")
		refused()
	}
	r := newResults()
	if set["logs"] {
		// Each entry is "SHA256 PATH": the log is read once, held to the
		// digest its job's record gave it, and only those bytes are read
		// so a log changed after its list was sealed is
		// refused before anything is reported.
		entries, err := readLogs(*logsList, *run)
		if err != nil {
			fmt.Fprintln(os.Stderr, "skipreport:", err)
			refused()
		}
		for _, entry := range entries {
			raw, path, err := readLogEntry(entry)
			if err == nil {
				err = r.read(bytes.NewReader(raw))
			}
			if err != nil {
				fmt.Fprintf(os.Stderr, "skipreport: %s: %v\n", path, err)
				refused()
			}
		}
	}
	// Each LOG is a ref, LOG@SHA256, read once and held to its digest
	// (test/native-run.sh, the opener page, section 9.8).
	for _, ref := range flag.Args() {
		raw, path, err := readLogRef(ref)
		if err == nil {
			err = r.read(bytes.NewReader(raw))
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "skipreport: %s: %v\n", path, err)
			refused()
		}
	}
	answered := r.settle()
	var lines []string
	for t, why := range r.skipped {
		lines = append(lines, fmt.Sprintf("SKIPPED %s %s: %s", t.pkg, t.name, orNoReason(why)))
	}
	sort.Strings(lines)
	fmt.Printf("skipped on %s: %d of the tests that ran in %d packages\n", *platform, len(lines), len(r.packages))
	for _, l := range lines {
		fmt.Println(l)
	}
	for _, l := range answered {
		fmt.Println(l)
	}
	failed := *noFail && (r.fails > 0 || r.damaged > 0)
	// judged says, on a line of its own, that the judgement was made and what it
	// counted, and ends the program with code when it is not 0: a caller tells
	// a judged failure from a report that never judged by this line.
	judged := func(code int) {
		// A judgement whose line could not be written was not given: no
		// caller may take its exit for one.
		if _, err := fmt.Printf("SKIPREPORT_JUDGED fails=%d damaged=%d\n", r.fails, r.damaged); err != nil {
			fmt.Fprintln(os.Stderr, "skipreport: the judgement could not be written:", err)
			os.Exit(2)
		}
		if code != 0 {
			os.Exit(code)
		}
	}
	if *noFail {
		fmt.Printf("fail events: %d; damaged events: %d\n", r.fails, r.damaged)
	}
	if *noFail && r.fails > 0 {
		fmt.Printf("the run said it passed, and its logs hold %d fail event(s)\n", r.fails)
	}
	if *noFail && r.damaged > 0 {
		fmt.Printf("the run said it passed, and its logs hold %d line(s) shaped as events that do not decode, so its events cannot all be read\n", r.damaged)
	}
	if *list == "" {
		if failed {
			judged(1)
		}
		judged(0)
		return
	}
	entries, err := readCritical(*list)
	if err != nil {
		fmt.Fprintln(os.Stderr, "skipreport:", err)
		refused()
	}
	var elsewhere map[test]bool
	if set["elsewhere"] {
		if elsewhere, err = readElsewhere(*given, *run); err != nil {
			fmt.Fprintln(os.Stderr, "skipreport:", err)
			refused()
		}
	}
	if set["answered"] {
		var bound *string
		if set["answered-source"] {
			bound = source
		}
		if r.answered, err = readAnswered(*record, bound); err != nil {
			fmt.Fprintln(os.Stderr, "skipreport:", err)
			refused()
		}
	}
	wrong := judge(r, entries, *platform, *whole, elsewhere)
	for _, a := range r.answeredBy {
		fmt.Println(a)
	}
	for _, w := range wrong {
		fmt.Println(w)
	}
	if len(wrong) > 0 {
		fmt.Printf("release-critical tests: %d did not run and pass on %s\n", len(wrong), *platform)
		judged(1)
	}
	if n := len(r.answeredBy); n > 0 {
		fmt.Printf("release-critical tests: every one required on %s ran and passed, %d of them as nobody in this gate's unprivileged stage\n", *platform, n)
	} else {
		fmt.Printf("release-critical tests: every one required on %s ran and passed\n", *platform)
	}
	if failed {
		judged(1)
	}
	judged(0)
}
