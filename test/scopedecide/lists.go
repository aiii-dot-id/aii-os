//go:build unix

package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aiii-dot-id/aii-os/test/scopedecide/endline"
	"github.com/aiii-dot-id/aii-os/test/scopedecide/opener"
	"github.com/aiii-dot-id/aii-os/test/scopedecide/shardlist"
)

var shardedPackages = shardlist.Packages()

var testName = regexp.MustCompile(`^(Test|Example|Fuzz)`)

var listWaitDelay = 10 * time.Second

func jobRC(path string) (int, string, error) {
	f, err := opener.Read(path, opener.Record(opener.JobRecord))
	if err != nil {
		return 0, "", fmt.Errorf("its exit status %s cannot be read: %w", path, err)
	}

	rc, sum, _ := strings.Cut(strings.TrimSuffix(string(f.Bytes()), "\n"), " ")
	n, err := strconv.Atoi(rc)
	if err != nil {
		return 0, "", fmt.Errorf("its exit status %s cannot be read: %w", path, err)
	}
	return n, sum, nil
}

type listFlags struct {
	run, pkg, role, dir string
	args                []string
}

func parseList(name string, args []string, want int, stderr io.Writer) (listFlags, bool) {
	var f listFlags
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&f.run, "run", "", "the run token")
	fs.StringVar(&f.pkg, "pkg", "", "the package the lists are of")
	fs.StringVar(&f.role, "role", "", "the role of the list read")
	fs.StringVar(&f.dir, "dir", "", "the package's folder, as the browser scope names it")
	if err := fs.Parse(args); err != nil || f.run == "" || (want >= 0 && fs.NArg() != want) {
		usage(stderr)
		return f, false
	}
	f.args = fs.Args()
	return f, true
}

func discover(args []string, stdout, stderr io.Writer) int {
	f, ok := parseList("discover", args, 3, stderr)
	if !ok || f.pkg == "" {
		return 2
	}
	raw, rcFile, out := f.args[0], f.args[1], f.args[2]

	var body []byte
	rc, sum, err := jobRC(rcFile)
	if err == nil {
		var listing opener.File
		if listing, err = opener.Read(raw, opener.Digest(sum)); err != nil {
			err = fmt.Errorf("its listing %s is not what the job left: %w", raw, err)
		} else if body = listing.Bytes(); rc != 0 {
			stderr.Write(body)
			err = fmt.Errorf("its listing exited %d", rc)
		}
	}
	if err != nil {
		say(stderr, "could not discover tests for %s: %v", f.pkg, err)
		return 1
	}
	var names []string
	for _, line := range strings.Split(strings.TrimSuffix(string(body), "\n"), "\n") {
		if testName.MatchString(line) {
			names = append(names, line)
		}
	}
	listSum, err := endline.WriteFile(out, f.run, f.pkg, "discovered", names)
	if err != nil {
		say(stderr, "could not write the test list of %s: %v", f.pkg, err)
		return 1
	}
	return printRef(stdout, endline.Ref(out, listSum), stderr)
}

func printRef(stdout io.Writer, ref string, stderr io.Writer) int {
	return answer(stdout, "ref "+ref, ref+"\n", stderr)
}

func split(args []string, stdout, stderr io.Writer) int {
	f, ok := parseList("split", args, 3, stderr)
	if !ok || f.pkg == "" {
		return 2
	}
	listed, _, err := endline.ReadRef(f.args[0], f.run, f.pkg, "discovered")
	if err != nil {
		say(stderr, "could not separate the tests of %s that drive a browser: %v", f.pkg, err)
		return 1
	}
	browser, _, err := endline.ReadRef(f.args[1], f.run, f.pkg, "browser")
	if err != nil {
		say(stderr, "could not separate the tests of %s that drive a browser: %v", f.pkg, err)
		return 1
	}
	moved := map[string]bool{}
	for _, n := range browser {
		if !slices.Contains(listed, n) {
			say(stderr, "could not separate the tests of %s that drive a browser: %s is not among its tests", f.pkg, n)
			return 1
		}
		moved[n] = true
	}
	var stay []string
	for _, n := range listed {
		if !moved[n] {
			stay = append(stay, n)
		}
	}
	if _, err := endline.WriteFile(f.args[2], f.run, f.pkg, "stay", stay); err != nil {
		say(stderr, "could not separate the tests of %s that drive a browser: %v", f.pkg, err)
		return 1
	}
	return answer(stdout, "count of moved tests", fmt.Sprintln(len(browser)), stderr)
}

func answer(stdout io.Writer, what, text string, stderr io.Writer) int {
	if text == "" {
		return 0
	}
	n, err := io.WriteString(stdout, text)
	if err == nil && n < len(text) {
		err = io.ErrShortWrite
	}
	if err != nil {
		say(stderr, "the %s could not be written: %v", what, err)
		return 1
	}
	return 0
}

func lines(names []string) string {
	var b strings.Builder
	for _, n := range names {
		b.WriteString(n)
		b.WriteByte('\n')
	}
	return b.String()
}

func appendAssigned(path, prefix string, names []string) error {
	fh, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	for _, n := range names {
		if _, err := fmt.Fprintf(fh, "%s %s\n", prefix, n); err != nil {
			fh.Close()
			return err
		}
	}
	return fh.Close()
}

func browserPick(args []string, stdout, stderr io.Writer) int {
	f, ok := parseList("browser-pick", args, 3, stderr)
	if !ok || f.pkg == "" || f.dir == "" {
		return 2
	}
	listedRef, tests, assigned := f.args[0], f.args[1], f.args[2]
	listed, _, err := endline.ReadRef(listedRef, f.run, f.pkg, "discovered")
	if err != nil {
		say(stderr, "could not read the browser tests of %s: %v", f.pkg, err)
		return 1
	}
	selected, rc := selection(f, listed, tests, stderr)
	if rc != 0 {
		return rc
	}
	return pickAnswer(f.dir, selected, assigned, stdout, stderr)
}

func selection(f listFlags, listed []string, tests string, stderr io.Writer) ([]string, int) {
	if !slices.Contains(shardedPackages, f.pkg) {
		if _, err := endline.WriteFile(tests, f.run, f.pkg, "browser", listed); err != nil {
			say(stderr, "could not take the tests of %s whole: %v", f.pkg, err)
			return nil, 1
		}
		return listed, 0
	}
	selected, _, err := endline.ReadRef(tests, f.run, f.pkg, "browser")
	if err != nil {
		say(stderr, "could not read which tests of %s drive a browser: %v", f.pkg, err)
		return nil, 1
	}
	for _, n := range selected {
		if !slices.Contains(listed, n) {
			say(stderr, "could not read which tests of %s drive a browser: %s is not among its tests", f.pkg, n)
			return nil, 1
		}
	}
	return selected, 0
}

func pickAnswer(dir string, tests []string, assigned string, stdout, stderr io.Writer) int {
	if len(tests) == 0 {
		return answer(stdout, "browser selection", "none\n", stderr)
	}
	if err := appendAssigned(assigned, dir, tests); err != nil {
		say(stderr, "could not record the browser tests of %s: %v", dir, err)
		return 1
	}
	return answer(stdout, "count of browser tests", fmt.Sprintln(len(tests)), stderr)
}

func elsewhere(args []string, stdout, stderr io.Writer) int {
	mode := ""
	if len(args) > 0 && (args[0] == "-moved" || args[0] == "-left") {
		mode, args = args[0], args[1:]
	}
	f, ok := parseList("elsewhere", args, 5, stderr)
	if !ok || mode == "" || f.pkg == "" || f.role != "" || f.dir != "" {
		usage(stderr)
		return 2
	}
	soFar, listedRef, selectedRef, list, out := f.args[0], f.args[1], f.args[2], f.args[3], f.args[4]
	refused := func(err error) int {
		say(stderr, "could not list the tests of %s that run elsewhere: %v", f.pkg, err)
		return 1
	}
	lists, err := endline.ReadManifest(soFar, f.run, "-", "elsewhere")
	if err != nil {
		return refused(err)
	}
	listed, _, err := endline.ReadRef(listedRef, f.run, f.pkg, "discovered")
	if err != nil {
		return refused(err)
	}
	selected, _, err := endline.ReadRef(selectedRef, f.run, f.pkg, "browser")
	if err != nil {
		return refused(err)
	}
	for _, n := range selected {
		if !slices.Contains(listed, n) {
			return refused(fmt.Errorf("%s is not among its tests", n))
		}
	}
	given := selected
	if mode == "-left" {
		given = nil
		for _, n := range listed {
			if !slices.Contains(selected, n) {
				given = append(given, n)
			}
		}
	}
	sum, err := endline.WriteFile(list, f.run, f.pkg, "elsewhere", given)
	if err != nil {
		return refused(err)
	}
	ref, err := endline.WriteManifest(out, f.run, "-", "elsewhere", append(lists, endline.Ref(list, sum)))
	if err != nil {
		return refused(err)
	}
	return printRef(stdout, ref, stderr)
}

func finder(args []string, stdout, stderr io.Writer) int {
	consumed := len(args) > 0 && args[0] == "-consumed"
	if consumed {
		args = args[1:]
	}
	f, ok := parseList("finder", args, -1, stderr)
	if !ok || len(f.args) < 1 || (!consumed && len(f.args) != 1) {
		usage(stderr)
		return 2
	}
	rows, err := finderRows(f.args[0], f.run)
	if err != nil {
		say(stderr, "could not read which packages' tests reach the browser finder: %v", err)
		return 1
	}
	if consumed {
		if went := f.args[1:]; !slices.Equal(went, rows) {
			say(stderr, "the browser scope read %d of the %d packages whose tests reach the finder, not each once in its order", len(went), len(rows))
			return 1
		}
		return 0
	}
	return answer(stdout, "finder rows", lines(rows), stderr)
}

func finderRows(ref, run string) ([]string, error) {
	rows, _, err := endline.ReadRef(ref, run, "-", "finder")
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if fs := strings.Fields(r); len(fs) != 2 || r != fs[0]+" "+fs[1] {
			return nil, fmt.Errorf("%q is not an import path and a folder", r)
		}
	}
	return rows, nil
}

func packagesCall(args []string, stdout, stderr io.Writer) int {
	switch len(args) {
	case 0:
		return answer(stdout, "sharded packages", lines(shardedPackages), stderr)
	case 1:
		for _, p := range shardedPackages {
			if filepath.Base(p) == args[0] {
				return answer(stdout, "package of scope "+args[0], p+"\n", stderr)
			}
		}
		say(stderr, "unknown scope: %s (use all, parallel, a sharded package basename, rest, acceptance, browser, self-test, or weights SCOPE_LOG)", args[0])
		return 1
	}
	usage(stderr)
	return 2
}

func rest(args []string, stdout, stderr io.Writer) int {
	var goBin string
	if len(args) >= 2 && args[0] == "-go" {
		goBin, args = args[1], args[2:]
	}
	f, ok := parseList("rest", args, 1, stderr)
	if !ok || goBin == "" {
		usage(stderr)
		return 2
	}
	list := func(what string, patterns ...string) ([]string, bool) {
		var out, errb strings.Builder
		cmd := exec.Command(goBin, append([]string{"list"}, patterns...)...)
		cmd.Stdout, cmd.Stderr = &out, &errb

		cmd.WaitDelay = listWaitDelay
		if err := cmd.Run(); errors.Is(err, exec.ErrWaitDelay) {
			stderr.Write([]byte(errb.String()))
			say(stderr, "could not list %s: go list's output stayed open %v after it exited", what, listWaitDelay)
			return nil, false
		} else if err != nil {
			stderr.Write([]byte(errb.String()))
			say(stderr, "could not list %s: go list exited %s", what, exitOf(err))
			return nil, false
		}
		var got []string
		for _, l := range strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n") {
			if l != "" {
				got = append(got, l)
			}
		}
		return got, true
	}
	all, ok := list("repository packages", "./...")
	if !ok {
		return 1
	}

	var slow []string
	for _, p := range shardedPackages {
		got, ok := list(p, p)
		if !ok {
			return 1
		}
		if len(got) != 1 {
			say(stderr, "could not resolve %s: go list named %d packages", p, len(got))
			return 1
		}
		slow = append(slow, got[0])
	}

	rows, err := finderRows(f.args[0], f.run)
	if err != nil {
		say(stderr, "could not read which packages' tests reach the browser finder: %v", err)
		return 1
	}
	for _, r := range rows {
		imp, _, _ := strings.Cut(r, " ")
		slow = append(slow, imp)
	}
	var left []string
	for _, p := range all {
		if !slices.Contains(slow, p) {
			left = append(left, p)
		}
	}
	if len(left) == 0 {
		say(stderr, "remaining-package scope is empty")
		return 1
	}

	return answer(stdout, "remaining packages", lines(left), stderr)
}

func importPath(args []string, stdout, stderr io.Writer) int {
	if len(args) < 5 || args[0] != "-go" || args[1] == "" || args[2] != "-tags" || args[3] == "" || args[4] == "" {
		usage(stderr)
		return 2
	}
	goBin, tags, pkg, build := args[1], args[3], args[4], args[5:]
	var out, errb strings.Builder
	cmd := exec.Command(goBin, append(append(append([]string{"list"}, build...), "-tags", tags, "-f", "{{.ImportPath}}"), pkg)...)
	cmd.Stdout, cmd.Stderr = &out, &errb
	cmd.WaitDelay = listWaitDelay
	if err := cmd.Run(); errors.Is(err, exec.ErrWaitDelay) {
		stderr.Write([]byte(errb.String()))
		say(stderr, "could not resolve %s under -tags %s: go list's output stayed open %v after it exited", pkg, tags, listWaitDelay)
		return 1
	} else if err != nil {
		stderr.Write([]byte(errb.String()))
		say(stderr, "could not resolve %s under -tags %s: go list exited %s", pkg, tags, exitOf(err))
		return 1
	}
	got := strings.TrimSuffix(out.String(), "\n")
	if got == "" || strings.ContainsAny(got, " \t\n\r") || !namesPackage(got, pkg) {
		say(stderr, "could not resolve %s under -tags %s: go list answered %q, not one import path of it", pkg, tags, out.String())
		return 1
	}
	return answer(stdout, "import path of "+pkg, got+"\n", stderr)
}

func exitOf(err error) string {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return strconv.Itoa(ee.ExitCode())
	}
	return err.Error()
}

func moduleCall(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		usage(stderr)
		return 2
	}
	own, err := inOwnRepository(args[0])
	if err != nil {
		say(stderr, "cannot read %s: %v", filepath.Join(args[0], "go.mod"), err)
		return 1
	}
	return answer(stdout, "module answer", map[bool]string{true: "own", false: "fixture"}[own]+"\n", stderr)
}

func inOwnRepository(root string) (bool, error) {
	mod, err := opener.Read(filepath.Join(root, "go.mod"), opener.Tree())
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, line := range strings.Split(string(mod.Bytes()), "\n") {
		if f := strings.Fields(line); len(f) >= 2 && f[0] == "module" {
			return f[1] == "github.com/aiii-dot-id/aii-os", nil
		}
	}
	return false, nil
}

func need(args []string, stdout, stderr io.Writer) int {
	if len(args) < 2 || len(args) > 3 {
		usage(stderr)
		return 2
	}
	root, what := args[0], args[1]
	var path, missing string
	switch what {
	case "browserscope":
		path = filepath.Join(root, "test", "browserscope")
		missing = "test/browserscope is missing from the repository, so the tests that drive a browser cannot be found"
		if len(args) == 3 {
			missing = "test/browserscope is missing from the repository, so the tests of " + args[2] + " that drive a browser cannot be found"
		}
	case "release_critical":
		path = filepath.Join(root, "test", "release_critical.txt")
		missing = "test/release_critical.txt is missing from the repository, so what a release needs cannot be checked"
	case "acceptance":
		path = filepath.Join(root, "test", "acceptance")
		missing = "test/acceptance is missing from the repository, so the acceptance-tagged tests cannot be run"
	default:
		usage(stderr)
		return 2
	}

	if what == "browserscope" || what == "acceptance" {
		fi, err := os.Stat(path)
		if err == nil && fi.IsDir() {
			return 0
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			say(stderr, "cannot read %s: %v", path, err)
			return 1
		}
	} else if _, err := opener.Read(path, opener.Tree()); err == nil {
		return 0
	} else if !errors.Is(err, fs.ErrNotExist) {
		say(stderr, "cannot read %s: %v", path, err)
		return 1
	}
	own, rerr := inOwnRepository(root)
	if rerr != nil {
		say(stderr, "cannot read %s: %v", filepath.Join(root, "go.mod"), rerr)
		return 1
	}
	if own {
		say(stderr, "%s", missing)
		return 1
	}
	return 3
}

func seal(args []string, stdout, stderr io.Writer) int {
	ref, rc := sealed(args, stderr)
	if rc != 0 {
		return rc
	}
	return printRef(stdout, ref, stderr)
}

func sealed(args []string, stderr io.Writer) (string, int) {
	distinct, count := false, -1
	for len(args) > 0 {
		if args[0] == "-distinct" {
			distinct, args = true, args[1:]
			continue
		}
		if args[0] == "-count" && len(args) > 1 {
			n, err := strconv.Atoi(args[1])
			if err != nil || n < 0 || strconv.Itoa(n) != args[1] {
				usage(stderr)
				return "", 2
			}
			count, args = n, args[2:]
			continue
		}
		break
	}
	f, ok := parseList("seal", args, -1, stderr)
	if !ok || f.pkg == "" || f.role == "" || len(f.args) == 0 {
		usage(stderr)
		return "", 2
	}
	if count >= 0 && len(f.args)-1 != count {
		say(stderr, "the list %s would name %d, not %d", f.args[0], len(f.args)-1, count)
		return "", 1
	}
	if distinct && twice(f.args[1:]) != "" {
		say(stderr, "the list %s would name %s twice", f.args[0], twice(f.args[1:]))
		return "", 1
	}
	sum, err := endline.WriteFile(f.args[0], f.run, f.pkg, f.role, f.args[1:])
	if err != nil {
		say(stderr, "the list %s cannot be written: %v", f.args[0], err)
		return "", 1
	}
	return endline.Ref(f.args[0], sum), 0
}

func twice(names []string) string {
	seen := map[string]bool{}
	for _, n := range names {
		if seen[n] {
			return n
		}
		seen[n] = true
	}
	return ""
}

func produced(args []string, stdout, stderr io.Writer) int {
	f, ok := parseList("produced", args, 2, stderr)
	if !ok || f.pkg == "" || f.role == "" || f.dir != "" {
		usage(stderr)
		return 2
	}
	log, out := f.args[0], f.args[1]
	rc, body, err := jobLog(log)
	if err == nil && rc != 0 {
		err = fmt.Errorf("its producer exited %d", rc)
	}
	var sum string
	if err == nil {
		sum, err = trailer(body, out)
	}
	ref := endline.Ref(out, sum)
	if err == nil {
		_, _, err = endline.ReadRef(ref, f.run, f.pkg, f.role)
	}
	if err != nil {
		say(stderr, "could not take %s from its producer's log %s: %v", out, log, err)
		return 1
	}
	return printRef(stdout, ref, stderr)
}

func trailer(body []byte, out string) (string, error) {
	if len(body) == 0 || body[len(body)-1] != '\n' {
		return "", errors.New("the log does not end with a line naming its output")
	}
	text := string(body[:len(body)-1])
	last := text[strings.LastIndexByte(text, '\n')+1:]
	sum, ok := strings.CutPrefix(last, out+" ")
	if !ok || len(sum) != 64 || strings.Trim(sum, "0123456789abcdef") != "" {
		return "", fmt.Errorf("the log's last line %q is not %s and its digest", last, out)
	}
	return sum, nil
}
