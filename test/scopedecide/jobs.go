//go:build unix

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/aiii-dot-id/aii-os/test/scopedecide/endline"
	"github.com/aiii-dot-id/aii-os/test/scopedecide/execution"
	"github.com/aiii-dot-id/aii-os/test/scopedecide/opener"
)

type judged struct {
	rc   int
	seal func() int
}

func shownThen(stdout io.Writer, what string, sec *strings.Builder, j judged, stderr io.Writer) int {
	if rc := answer(stdout, what, sec.String(), stderr); rc != 0 {
		return rc
	}
	if j.rc != 0 || j.seal == nil {
		return j.rc
	}
	return j.seal()
}

func jobLog(log string) (rc int, body []byte, err error) {
	rc, sum, err := jobRC(log + ".rc")
	if err != nil {
		return 0, nil, err
	}
	f, err := opener.Read(log, opener.Digest(sum))
	if err != nil {
		return 0, nil, fmt.Errorf("its log %s is not what the job left: %w", log, err)
	}
	return rc, f.Bytes(), nil
}

var (
	packageResult = regexp.MustCompile(`(?m)^ok[ \t].*$`)
	kept          = regexp.MustCompile(`^(test preparation |--- (PASS|SKIP): )`)
)

type shardRow struct{ pid, log, expected, pkg, pkgList, label string }

func jobRows(path string, width int) ([][]string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, nil
	}
	if raw[len(raw)-1] != '\n' {
		return nil, fmt.Errorf("%s does not end with a newline: it is cut short", path)
	}
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	if len(lines)%width != 0 {
		return nil, fmt.Errorf("%s holds %d lines, not rows of %d", path, len(lines), width)
	}
	var rows [][]string
	for i := 0; i < len(lines); i += width {
		row := lines[i : i+width]
		for _, f := range row {
			if f == "" {
				return nil, fmt.Errorf("%s holds a row with an empty field: %q", path, row)
			}
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func sameNames(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

func shards(args []string, stdout, stderr io.Writer) int {
	var sec strings.Builder
	j, scope := judgeShards(args, &sec, stderr)
	return shownThen(stdout, "scope "+scope+"'s sections", &sec, j, stderr)
}

func judgeShards(args []string, sec *strings.Builder, stderr io.Writer) (judged, string) {
	fs := flag.NewFlagSet("shards", flag.ContinueOnError)
	fs.SetOutput(stderr)
	run := fs.String("run", "", "the run token")
	scope := fs.String("scope", "", "the scope's name")
	role := fs.String("role", "", "the role of each package's list: stay or browser")
	noSkips := fs.Bool("no-skips", false, "the logs are go test -json output, and every test must run and pass: a skip, or a test not passed, fails its shard")
	importPath := fs.String("import", "", "with -no-skips, and only with it: the canonical import path, as go list prints it, of the package the shards ran; every event must name exactly it")
	if err := fs.Parse(args); err != nil || *run == "" || *scope == "" || (*role != "stay" && *role != "browser") || fs.NArg() != 3 ||
		*noSkips != (*importPath != "") {
		usage(stderr)
		return judged{rc: 2}, *scope
	}
	jobsFile, startedWord, out := fs.Arg(0), fs.Arg(1), fs.Arg(2)
	started, err := strconv.Atoi(startedWord)
	if err != nil || started < 0 || strconv.Itoa(started) != startedWord {
		usage(stderr)
		return judged{rc: 2}, *scope
	}
	browser := *role == "browser"
	read, err := jobRows(jobsFile, 6)
	if err != nil {
		say(stderr, "could not read the shards of %s: %v", *scope, err)
		return judged{rc: 1}, *scope
	}
	var rows []shardRow
	seen := map[string]bool{}
	for _, f := range read {
		r := shardRow{f[0], f[1], f[2], f[3], f[4], f[5]}
		for _, p := range []string{"log " + r.log, "list " + r.expected} {
			if seen[p] {
				say(stderr, "the scope %s's job file names the %s twice", *scope, p)
				return judged{rc: 1}, *scope
			}
			seen[p] = true
		}
		rows = append(rows, r)
	}
	if len(rows) != started {
		if browser {
			say(stderr, "the browser scope read back %d of the %d shards it started", len(rows), started)
		} else {
			say(stderr, "the scope %s read back %d of its %d shards", *scope, len(rows), started)
		}
		return judged{rc: 1}, *scope
	}
	failed := false
	ran := make([][]string, len(rows))
	entries := make([]string, len(rows))
	for i, r := range rows {
		shard := strings.TrimSuffix(filepath.Base(r.log), ".log")
		begin := func(kind, why string) {
			if browser {
				fmt.Fprintf(sec, "=== %s BROWSER PACKAGE %s %s (%s) ===\n", kind, r.label, r.log, why)
			} else {
				fmt.Fprintf(sec, "=== %s SHARD %s (scope %s; %s) ===\n", kind, r.log, *scope, why)
			}
		}
		end := func(kind string) {
			if browser {
				fmt.Fprintf(sec, "=== END %s BROWSER PACKAGE %s ===\n", kind, r.label)
			} else {
				fmt.Fprintf(sec, "=== END %s SHARD %s ===\n", kind, r.log)
			}
		}
		rc, body, err := jobLog(r.log)
		if err != nil {
			failed = true
			begin("FAILING", "its end is not known")
			fmt.Fprintf(sec, "test scope: %v\n", err)
			end("FAILING")
			continue
		}
		if rc != 0 {
			failed = true
			begin("FAILING", "go test exited nonzero")
			sec.Write(body)
			end("FAILING")
			continue
		}
		raw := body
		var evs testEvents
		if *noSkips {
			var why, detail string
			if evs, body, why, detail = readEvents(raw, *importPath, r.pkg); why != "" {
				failed = true
				begin("FAILING", why)
				sec.Write(raw)
				fmt.Fprintf(sec, "test scope: %s\n", detail)
				end("FAILING")
				continue
			}
			ran[i] = evs.runs
		} else {
			ran[i] = execution.TopLevelRuns(body)
		}
		entries[i] = fmt.Sprintf("%x %s", sha256.Sum256(raw), r.log)
		assigned, err := endline.ReadFile(r.expected, *run, r.pkg, "shard-"+filepath.Base(r.expected))
		if err == nil && !sameNames(assigned, ran[i]) {
			err = errors.New("executed top-level tests differ from assigned tests")
		}
		if err != nil {
			failed = true
			begin("FAILING", "execution validation exited nonzero")
			sec.Write(body)
			fmt.Fprintf(sec, "execution: %v\n", err)
			end("FAILING")
			continue
		}
		if *noSkips {
			if why, names := notAllPassed(evs, assigned); why != "" {
				failed = true
				begin("FAILING", why)
				sec.Write(body)
				fmt.Fprintf(sec, "test scope: %s\n", names)
				end("FAILING")
				continue
			}
		}
		results := packageResult.FindAll(body, -1)
		if *noSkips {

			t := evs.terminals[0]
			results = [][]byte{[]byte(fmt.Sprintf("ok  \t%s\t%.3fs", t.pkg, t.elapsed))}
		} else if len(results) == 0 {
			failed = true
			if !browser {
				say(stderr, "passing shard produced no package result")
			}
			begin("SUSPECT", "exit 0 but no package result")
			sec.Write(body)
			end("SUSPECT")
			continue
		}
		for _, res := range results {
			fmt.Fprintf(sec, "%s\n", res)
		}
		if browser {
			fmt.Fprintf(sec, "=== BROWSER TIMINGS package=%s shard=%s ===\n", r.label, shard)
		} else {
			fmt.Fprintf(sec, "=== TIMINGS scope=%s shard=%s ===\n", *scope, shard)
		}
		for _, line := range strings.Split(strings.TrimSuffix(string(body), "\n"), "\n") {
			if kept.MatchString(line) {
				fmt.Fprintln(sec, line)
			}
		}
	}
	if failed {
		return judged{rc: 1}, *scope
	}

	var order []string
	byList := map[string][]int{}
	for i, r := range rows {
		if _, ok := byList[r.pkgList]; !ok {
			order = append(order, r.pkgList)
		}
		byList[r.pkgList] = append(byList[r.pkgList], i)
	}
	for _, list := range order {
		idx := byList[list]
		first := rows[idx[0]]
		if seamOn("shards-no-package-check") {
			continue
		}
		var across []string
		for _, i := range idx {
			across = append(across, ran[i]...)
		}
		want, err := endline.ReadFile(list, *run, first.pkg, *role)
		if err == nil && !sameNames(want, across) {
			err = errors.New("executed top-level tests differ from assigned tests")
		}
		if err != nil {
			fmt.Fprintf(stderr, "execution: %v\n", err)
			if browser {
				say(stderr, "the browser shards of %s did not run its tests, each once", first.label)
			} else {
				say(stderr, "the shards of %s did not run its tests, each once", *scope)
			}
			return judged{rc: 1}, *scope
		}
	}
	return judged{seal: func() int {
		ref, rc := sealed(append([]string{"-distinct", "-count", strconv.Itoa(started), "-run", *run, "-pkg", "-", "-role", "logs", out}, entries...), stderr)
		if rc != 0 {
			say(stderr, "the scope %s checked the logs of %d packages, which are not one for each of the %d shards it started", *scope, len(order), started)
			return 1
		}
		return printRef(refOut, ref, stderr)
	}}, *scope
}

func scopes(args []string, stdout, stderr io.Writer) int {
	if len(args) < 3 {
		usage(stderr)
		return 2
	}
	started, err := strconv.Atoi(args[1])
	if err != nil || started < 0 || strconv.Itoa(started) != args[1] || len(args)-3 != started {
		usage(stderr)
		return 2
	}
	runDir, launched := args[2], args[3:]
	rows, err := jobRows(args[0], 3)
	if err != nil {
		say(stderr, "could not read the scopes started: %v", err)
		return 1
	}
	status, read := 0, 0
	for _, f := range rows {
		read++
		child, log := f[1], f[2]
		if read > started || child != launched[read-1] || log != runDir+"/"+launched[read-1]+".log" {
			want := "no scope"
			if read <= started {
				want = launched[read-1] + " with its log " + runDir + "/" + launched[read-1] + ".log"
			}
			say(stderr, "the scope row %d names %s with its log %s, not %s as it was started", read, child, log, want)
			return 1
		}
		rc, body, err := jobLog(log)
		verdict := "ok"
		if err != nil || rc != 0 {
			status, verdict = 1, "FAILED"
		}

		var sec strings.Builder
		fmt.Fprintf(&sec, "=== SCOPE %s (%s) log %s ===\n", child, verdict, log)
		if err != nil {
			fmt.Fprintf(&sec, "test scope: %v\n", err)
		} else {
			sec.Write(body)
		}
		fmt.Fprintf(&sec, "=== END SCOPE %s ===\n", child)
		if w := answer(stdout, "scope "+child+"'s sections", sec.String(), stderr); w != 0 {
			return w
		}
	}
	if read != started {
		say(stderr, "read back %d of the %d scopes started", read, started)
		return 1
	}
	return status
}

var restKept = regexp.MustCompile(`^(test preparation |--- (PASS|SKIP): |(ok|\?)[[:space:]])`)

func job(args []string, stdout, stderr io.Writer) int {
	var sec strings.Builder
	j, scope := judgeJob(args, &sec, stderr)
	return shownThen(stdout, "scope "+scope+"'s summaries", &sec, j, stderr)
}

func judgeJob(args []string, sec *strings.Builder, stderr io.Writer) (judged, string) {
	f, ok := parseList("job", args, 2, stderr)
	if !ok {
		return judged{rc: 2}, ""
	}
	if f.pkg != "" || f.role != "" || f.dir != "" {
		usage(stderr)
		return judged{rc: 2}, ""
	}
	log, out := f.args[0], f.args[1]
	scope := strings.TrimSuffix(filepath.Base(log), ".log")
	failing := func(why string, body func()) (judged, string) {
		fmt.Fprintf(sec, "=== FAILING SCOPE %s (%s) ===\n", scope, why)
		body()
		fmt.Fprintf(sec, "=== END FAILING SCOPE %s ===\n", scope)
		return judged{rc: 1}, scope
	}
	rc, body, err := jobLog(log)
	if err != nil {
		return failing("its end is not known", func() { fmt.Fprintf(sec, "test scope: %v\n", err) })
	}
	if rc != 0 {
		return failing("go test exited nonzero", func() { sec.Write(body) })
	}
	for _, line := range strings.Split(strings.TrimSuffix(string(body), "\n"), "\n") {
		if restKept.MatchString(line) {
			fmt.Fprintln(sec, line)
		}
	}
	entry := fmt.Sprintf("%x %s", sha256.Sum256(body), log)
	return judged{seal: func() int {
		ref, rc := sealed([]string{"-run", f.run, "-pkg", "-", "-role", "logs", out, entry}, stderr)
		if rc != 0 {
			say(stderr, "the scope %s's log could not be listed for its skip report", scope)
			return 1
		}
		return printRef(refOut, ref, stderr)
	}}, scope
}

type testEvents struct {
	runs, passed, skipped []string
	terminals             []terminal
}

type terminal struct {
	action, pkg string
	elapsed     float64
}

func namesPackage(importPath, pkg string) bool {
	return importPath == pkg || strings.HasSuffix(importPath, "/"+strings.TrimPrefix(pkg, "./"))
}

func readEvents(raw []byte, importPath, pkg string) (testEvents, []byte, string, string) {
	if !namesPackage(importPath, pkg) {
		return testEvents{}, nil, "the import path given is not the package this shard ran", "-import " + importPath + ", the shard ran " + pkg
	}
	evs, body, err := decodeTestJSON(raw, importPath)
	if err != nil {
		return testEvents{}, nil, "its log is not go test -json output of its package", err.Error()
	}
	return evs, body, "", ""
}

func decodeTestJSON(raw []byte, importPath string) (testEvents, []byte, error) {
	var evs testEvents
	var text bytes.Buffer
	for n, line := range bytes.Split(bytes.TrimSuffix(raw, []byte("\n")), []byte("\n")) {
		var ev struct {
			Action  string  `json:"Action"`
			Package string  `json:"Package"`
			Test    string  `json:"Test"`
			Output  string  `json:"Output"`
			Elapsed float64 `json:"Elapsed"`
		}
		if err := json.Unmarshal(line, &ev); err != nil || ev.Action == "" {
			return testEvents{}, nil, fmt.Errorf("line %d of the log is not a test event", n+1)
		}
		if ev.Package != importPath {
			return testEvents{}, nil, fmt.Errorf("line %d of the log is an event of package %q, not of %s", n+1, ev.Package, importPath)
		}
		text.WriteString(ev.Output)
		top := ev.Test != "" && !strings.Contains(ev.Test, "/")
		if ev.Test == "" && (ev.Action == "pass" || ev.Action == "fail" || ev.Action == "skip") {
			evs.terminals = append(evs.terminals, terminal{ev.Action, ev.Package, ev.Elapsed})
		}
		switch ev.Action {
		case "run":
			if top {
				evs.runs = append(evs.runs, ev.Test)
			}
		case "pass":
			if top {
				evs.passed = append(evs.passed, ev.Test)
			}
		case "skip":
			name := ev.Test
			if name == "" {
				name = "the package"
			}
			evs.skipped = append(evs.skipped, name)
		}
	}
	return evs, text.Bytes(), nil
}

func notAllPassed(evs testEvents, assigned []string) (why, names string) {
	if len(evs.skipped) > 0 {
		return "a test skipped in a scope that allows none", "skipped: " + strings.Join(evs.skipped, ", ")
	}
	if !sameNames(assigned, evs.passed) {
		return "the top-level tests passed are not the assigned tests", "passed: " + strings.Join(evs.passed, ", ")
	}
	var seen []string
	for _, t := range evs.terminals {
		seen = append(seen, t.action+" "+t.pkg)
	}
	if len(evs.terminals) != 1 || evs.terminals[0].action != "pass" {
		return "the log does not end its package with a pass", "package terminal events: [" + strings.Join(seen, "; ") + "], want one pass"
	}
	return "", ""
}
