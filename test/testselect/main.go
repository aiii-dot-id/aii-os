package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

type listPkg struct {
	ImportPath   string
	Dir          string
	TestGoFiles  []string
	XTestGoFiles []string
	Error        *struct{ Err string }
}

type testEvent struct {
	Action string `json:"Action"`
	Test   string `json:"Test"`
	Output string `json:"Output"`
}

type reconcileResult struct {
	Passed  []string
	Skipped []string
	Failed  []string
	Missing []string
}

func main() {
	goBin := flag.String("go", "go", "go toolchain binary")
	mode := flag.String("mode", "", "operation mode: guards, wall-list, reconcile")
	listFile := flag.String("list-file", "", "file holding unprivileged -test.list output (wall-list)")
	pkg := flag.String("pkg", "", "package path to cross-check (wall-list)")
	prefix := flag.String("prefix", "", "test name prefix (wall-list)")
	expected := flag.String("expected", "", "file listing expected top-level tests (reconcile)")
	exitCode := flag.Int("exit", 0, "observed test exit code (reconcile)")
	flag.Parse()

	var err error
	switch *mode {
	case "guards":
		patterns := flag.Args()
		if len(patterns) == 0 {
			patterns = []string{"./..."}
		}
		err = runGuards(*goBin, patterns)
	case "wall-list":
		err = runWallList(*goBin, *listFile, *pkg, *prefix)
	case "reconcile":
		err = runReconcile(*goBin, *expected, *exitCode, os.Stdin)
	default:
		err = fmt.Errorf("unknown -mode %q (want guards, wall-list, or reconcile)", *mode)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "testselect:", err)
		os.Exit(1)
	}
}

func isValidTestName(name string) bool {
	if !strings.HasPrefix(name, "Test") {
		return false
	}
	if len(name) == len("Test") {
		return true
	}
	r, _ := utf8.DecodeRuneInString(name[len("Test"):])
	return !unicode.IsLower(r)
}

func isTopLevelTestingFunc(fn *ast.FuncDecl) bool {
	if fn.Recv != nil || !isValidTestName(fn.Name.Name) {
		return false
	}
	if fn.Type.Results != nil && len(fn.Type.Results.List) > 0 {
		return false
	}
	if fn.Type.Params == nil || len(fn.Type.Params.List) != 1 {
		return false
	}
	param := fn.Type.Params.List[0]
	if len(param.Names) > 1 {
		return false
	}
	star, ok := param.Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	if ident, ok := star.X.(*ast.Ident); ok && ident.Name == "T" {
		return true
	}
	sel, ok := star.X.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "T"
}

func goListPkgs(goBin string, patterns []string) ([]listPkg, error) {
	args := append([]string{"list", "-json"}, patterns...)
	cmd := exec.Command(goBin, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("go list %v: %v\n%s", patterns, err, strings.TrimSpace(stderr.String()))
	}
	var pkgs []listPkg
	dec := json.NewDecoder(&stdout)
	for {
		var p listPkg
		if err := dec.Decode(&p); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, fmt.Errorf("decode go list json: %w", err)
		}
		if p.Error != nil {
			return nil, fmt.Errorf("package %s: %s", p.ImportPath, p.Error.Err)
		}
		pkgs = append(pkgs, p)
	}
	return pkgs, nil
}

func parseTestFiles(dir string, files []string, marker, prefix string) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, name := range files {
		path := filepath.Join(dir, name)
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", path, err)
		}
		markerLines := map[int]bool{}
		if marker != "" {
			for _, cg := range file.Comments {
				for _, c := range cg.List {
					if strings.TrimSpace(c.Text) == marker {
						markerLines[fset.Position(c.Slash).Line] = true
					}
				}
			}
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			line := fset.Position(fn.Type.Func).Line
			if marker != "" {
				if !markerLines[line-1] {
					continue
				}
				if !isTopLevelTestingFunc(fn) {
					return nil, fmt.Errorf("%s:%d: %s marks non-test declaration %s", path, line, marker, fn.Name.Name)
				}
			} else if !isTopLevelTestingFunc(fn) {
				continue
			}
			if prefix != "" && !strings.HasPrefix(fn.Name.Name, prefix) {
				continue
			}
			if !seen[fn.Name.Name] {
				seen[fn.Name.Name] = true
				out = append(out, fn.Name.Name)
			}
		}
	}
	sort.Strings(out)
	return out, nil
}

func parseTestListOutput(raw []byte, prefix string) ([]string, error) {
	seen := map[string]bool{}
	var names []string
	sc := bufio.NewScanner(bytes.NewReader(raw))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "ok ") || strings.HasPrefix(line, "ok\t") || strings.HasPrefix(line, "? ") || strings.HasPrefix(line, "?\t") {
			continue
		}
		if strings.ContainsAny(line, " \t") {
			continue
		}
		if isValidTestName(line) && (prefix == "" || strings.HasPrefix(line, prefix)) && !seen[line] {
			seen[line] = true
			names = append(names, line)
		}
	}
	sort.Strings(names)
	return names, sc.Err()
}

func listCompiledTests(cmdName string, args ...string) ([]string, error) {
	cmd := exec.Command(cmdName, args...)
	raw, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("%s %v: %v\n%s", cmdName, args, err, strings.TrimSpace(string(raw)))
	}
	return parseTestListOutput(raw, "")
}

func verifySetSubset(want, have []string, context string) error {
	haveSet := map[string]bool{}
	for _, n := range have {
		haveSet[n] = true
	}
	var missing []string
	for _, n := range want {
		if !haveSet[n] {
			missing = append(missing, n)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("%s: declared test(s) absent from active test list: %s", context, strings.Join(missing, ", "))
	}
	return nil
}

func reconcileJSON(expected []string, jsonStream []byte) (reconcileResult, []string, error) {
	if len(expected) == 0 {
		return reconcileResult{}, nil, errors.New("no expected test names provided")
	}
	passed := map[string]bool{}
	skipped := map[string]bool{}
	failed := map[string]bool{}
	var outputs []string

	sc := bufio.NewScanner(bytes.NewReader(jsonStream))
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		if line[0] != '{' {
			outputs = append(outputs, string(line))
			continue
		}
		var ev testEvent
		if err := json.Unmarshal(line, &ev); err != nil {
			return reconcileResult{}, outputs, fmt.Errorf("malformed test json %q: %w", string(line), err)
		}
		if ev.Output != "" {
			outputs = append(outputs, strings.TrimRight(ev.Output, "\r\n"))
		}
		if ev.Test == "" || strings.Contains(ev.Test, "/") {
			continue
		}
		switch ev.Action {
		case "pass":
			passed[ev.Test] = true
		case "skip":
			skipped[ev.Test] = true
		case "fail":
			failed[ev.Test] = true
		}
	}
	if err := sc.Err(); err != nil {
		return reconcileResult{}, outputs, err
	}

	var res reconcileResult
	for _, name := range expected {
		switch {
		case failed[name]:
			res.Failed = append(res.Failed, name)
		case skipped[name]:
			res.Skipped = append(res.Skipped, name)
		case passed[name]:
			res.Passed = append(res.Passed, name)
		default:
			res.Missing = append(res.Missing, name)
		}
	}
	return res, outputs, nil
}

func relPkgDir(wd, dir string) string {
	rel, err := filepath.Rel(wd, dir)
	if err != nil {
		return dir
	}
	rel = filepath.ToSlash(rel)
	if rel == "." {
		return "."
	}
	return "./" + rel
}

func runGuards(goBin string, patterns []string) error {
	wd, err := os.Getwd()
	if err != nil {
		return err
	}
	pkgs, err := goListPkgs(goBin, patterns)
	if err != nil {
		return err
	}
	type target struct {
		rel   string
		names []string
	}
	var targets []target
	for _, p := range pkgs {
		files := append(append([]string(nil), p.TestGoFiles...), p.XTestGoFiles...)
		if len(files) == 0 {
			continue
		}
		names, err := parseTestFiles(p.Dir, files, "// guard:tree", "")
		if err != nil {
			return err
		}
		if len(names) > 0 {
			targets = append(targets, target{rel: relPkgDir(wd, p.Dir), names: names})
		}
	}
	sort.Slice(targets, func(i, j int) bool { return targets[i].rel < targets[j].rel })
	if len(targets) == 0 {
		return errors.New("guards: no test in the active build carries // guard:tree — the runner would prove nothing")
	}

	failedAny := false
	for _, tg := range targets {
		pkgArg := tg.rel
		if pkgArg != "." {
			pkgArg = tg.rel + "/"
		}
		listed, err := listCompiledTests(goBin, "test", "-list", ".*", pkgArg)
		if err != nil {
			fmt.Printf("guards: FAIL %s\n%v\n", tg.rel, err)
			failedAny = true
			continue
		}
		if err := verifySetSubset(tg.names, listed, tg.rel); err != nil {
			fmt.Printf("guards: FAIL %s\n%v\n", tg.rel, err)
			failedAny = true
			continue
		}
		regex := "^(" + strings.Join(tg.names, "|") + ")$"
		cmd := exec.Command(goBin, "test", "-count=1", "-v", "-json", "-run", regex, pkgArg)
		out, runErr := cmd.CombinedOutput()
		res, lines, parseErr := reconcileJSON(tg.names, out)
		if runErr == nil && parseErr == nil && len(res.Failed) == 0 && len(res.Skipped) == 0 && len(res.Missing) == 0 {
			fmt.Printf("guards: ok   %s (%s)\n", tg.rel, strings.Join(tg.names, " "))
			continue
		}
		fmt.Printf("guards: FAIL %s\n", tg.rel)
		if parseErr != nil {
			fmt.Printf("  reconcile error: %v\n", parseErr)
		}
		if len(res.Failed) > 0 {
			fmt.Printf("  FAILED: %s\n", strings.Join(res.Failed, ", "))
		}
		if len(res.Skipped) > 0 {
			fmt.Printf("  SKIPPED: %s\n", strings.Join(res.Skipped, ", "))
		}
		if len(res.Missing) > 0 {
			fmt.Printf("  MISSING: %s\n", strings.Join(res.Missing, ", "))
		}
		if runErr != nil {
			fmt.Printf("  go test error: %v\n", runErr)
		}
		start := max(0, len(lines)-25)
		for _, l := range lines[start:] {
			fmt.Println(" ", l)
		}
		failedAny = true
	}
	if failedAny {
		return errors.New("one or more marked tree guards failed reconciliation")
	}
	return nil
}

const (
	testingFrameMarker  byte = 0x16
	testingEscapeMarker byte = 0x1b
)

func extractFramedLines(raw []byte) ([]byte, int) {
	var buf bytes.Buffer
	framed := 0
	emit := func(seg []byte) {
		if len(seg) == 0 || seg[0] != testingFrameMarker {
			return
		}
		buf.Write(seg)
		if seg[len(seg)-1] != '\n' {
			buf.WriteByte('\n')
		}
		framed++
	}
	for len(raw) > 0 {
		idx := bytes.IndexByte(raw, '\n')
		var line []byte
		if idx < 0 {
			line = raw
			raw = nil
		} else {
			line = raw[:idx+1]
			raw = raw[idx+1:]
		}
		start := 0
		escaped := false
		for i, c := range line {
			if c == '\n' {
				break
			}
			if escaped {
				escaped = false
				continue
			}
			if c == testingEscapeMarker {
				escaped = true
				continue
			}
			if c == testingFrameMarker && i > start {
				emit(line[start:i])
				start = i
			}
		}
		emit(line[start:])
	}
	return buf.Bytes(), framed
}

func runWallList(goBin, listFile, pkg, prefix string) error {
	if listFile == "" || pkg == "" || prefix == "" {
		return errors.New("wall-list requires -list-file, -pkg, and -prefix")
	}
	rawList, err := os.ReadFile(listFile)
	if err != nil {
		return fmt.Errorf("read -list-file %s: %w", listFile, err)
	}
	binNames, err := parseTestListOutput(rawList, prefix)
	if err != nil {
		return err
	}
	pkgs, err := goListPkgs(goBin, []string{pkg})
	if err != nil {
		return err
	}
	if len(pkgs) != 1 {
		return fmt.Errorf("expected 1 package for %s, got %d", pkg, len(pkgs))
	}
	files := append(append([]string(nil), pkgs[0].TestGoFiles...), pkgs[0].XTestGoFiles...)
	astNames, err := parseTestFiles(pkgs[0].Dir, files, "", prefix)
	if err != nil {
		return err
	}
	if err := verifySetSubset(astNames, binNames, "compiled binary"); err != nil {
		return err
	}
	if err := verifySetSubset(binNames, astNames, "active-build source"); err != nil {
		return err
	}
	if len(binNames) == 0 {
		return fmt.Errorf("no %s* test was found in %s", prefix, pkg)
	}
	for _, n := range binNames {
		fmt.Println(n)
	}
	return nil
}

func runReconcile(goBin, expectedPath string, exitCode int, stdin io.Reader) error {
	if expectedPath == "" {
		return errors.New("reconcile requires -expected")
	}
	rawExp, err := os.ReadFile(expectedPath)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	var expected []string
	for _, line := range strings.Split(string(rawExp), "\n") {
		name := strings.TrimSpace(line)
		if name == "" {
			continue
		}
		if seen[name] {
			return fmt.Errorf("duplicate expected test %q", name)
		}
		seen[name] = true
		expected = append(expected, name)
	}
	if len(expected) == 0 {
		return errors.New("expected test list is empty")
	}

	rawOut, err := io.ReadAll(stdin)
	if err != nil {
		return err
	}
	framedOut, framedCount := extractFramedLines(rawOut)
	if framedCount == 0 {
		return fmt.Errorf("reconciliation refused: no structured test2json framing (^V) present in test output; MISSING=%s", strings.Join(expected, ","))
	}
	conv := exec.Command(goBin, "tool", "test2json")
	conv.Stdin = bytes.NewReader(framedOut)
	var jsonBuf, errBuf bytes.Buffer
	conv.Stdout, conv.Stderr = &jsonBuf, &errBuf
	if err := conv.Run(); err != nil {
		return fmt.Errorf("go tool test2json: %v\n%s", err, strings.TrimSpace(errBuf.String()))
	}
	res, _, err := reconcileJSON(expected, jsonBuf.Bytes())
	if err != nil {
		return err
	}
	fmt.Printf("wall: exit %d, %d of %d wall tests passed as nobody, %d skipped, %d failed, %d missing\n",
		exitCode, len(res.Passed), len(expected), len(res.Skipped), len(res.Failed), len(res.Missing))
	if exitCode == 0 && len(res.Skipped) == 0 && len(res.Failed) == 0 && len(res.Missing) == 0 {
		return nil
	}
	var parts []string
	if exitCode != 0 {
		parts = append(parts, fmt.Sprintf("exit=%d", exitCode))
	}
	if len(res.Failed) > 0 {
		parts = append(parts, "FAILED="+strings.Join(res.Failed, ","))
	}
	if len(res.Skipped) > 0 {
		parts = append(parts, "SKIPPED="+strings.Join(res.Skipped, ","))
	}
	if len(res.Missing) > 0 {
		parts = append(parts, "MISSING="+strings.Join(res.Missing, ","))
	}
	return fmt.Errorf("reconciliation refused: %s", strings.Join(parts, "; "))
}
