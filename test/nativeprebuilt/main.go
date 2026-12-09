package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/doc"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

var helpers = []struct{ name, pkg string }{
	{"aii", "./cmd/aii"},
	{"aii-plugin-worker", "./cmd/aii-plugin-worker"},
	{"fakechild", "./internal/supervisor/testdata/fakechild"},
	{"wallprobe", "./internal/supervisor/testdata/wallprobe"},
}

const appTestPkg = "internal/app"

const dedicatedPart = "dedicated"

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "build":
		err = buildCmd(os.Args[2:])
	case "convert":
		err = convertCmd(os.Args[2:])
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "PREBUILT_REFUSED %s: %v\n", os.Args[1], err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: nativeprebuilt build -commit OID -omit FILE [-heavy DIRS -shards N] TREE OUT | convert -plan PLAN -parts PARTS -omit FILE RAW LOG")
	os.Exit(2)
}

func goTool() string {
	if g := os.Getenv("GO"); g != "" {
		return g
	}
	return "go"
}

type omission map[string]map[string]string

func readOmissions(path string) (omission, string, error) {
	raw, sum, err := readSum(path)
	if err != nil {
		return nil, "", err
	}
	o := omission{}
	for n, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) != 3 || f[0] == "" || !testName.MatchString(f[1]) || strings.TrimSpace(f[2]) == "" {
			return nil, "", fmt.Errorf("%s line %d: want PACKAGE<TAB>TEST<TAB>REASON", path, n+1)
		}
		if o[f[0]] == nil {
			o[f[0]] = map[string]string{}
		}
		if _, dup := o[f[0]][f[1]]; dup {
			return nil, "", fmt.Errorf("%s line %d: %s %s is named twice", path, n+1, f[0], f[1])
		}
		o[f[0]][f[1]] = f[2]
	}
	return o, sum, nil
}

func readSum(path string) ([]byte, string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, "", err
	}
	return raw, bytesSum(raw), nil
}

func bytesSum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

var testName = regexp.MustCompile(`^(Test|Fuzz|Example)[A-Za-z0-9_]*$`)

func buildCmd(args []string) error {
	fs := flag.NewFlagSet("build", flag.ExitOnError)
	commit := fs.String("commit", "", "the commit TREE is, 40 hex")
	omitPath := fs.String("omit", "", "the omission list")
	heavy := fs.String("heavy", defaultHeavy, "the folders whose tests are dealt into parts, ./ each, space-separated")
	shards := fs.Int("shards", 4, "how many parts a heavy package is dealt into")
	fs.Parse(args)
	if fs.NArg() != 2 || !hex40.MatchString(*commit) || *omitPath == "" || *shards < 1 {
		usage()
	}
	tree, out := fs.Arg(0), fs.Arg(1)
	omit, _, err := readOmissions(*omitPath)
	if err != nil {
		return err
	}
	tree, err = filepath.Abs(tree)
	if err != nil {
		return err
	}
	out, err = filepath.Abs(out)
	if err != nil {
		return err
	}
	if err := os.Mkdir(out, 0o755); err != nil {
		return fmt.Errorf("OUT must be a new folder: %w", err)
	}
	for _, d := range []string{"bin", "helpers"} {
		if err := os.Mkdir(filepath.Join(out, d), 0o755); err != nil {
			return err
		}
	}
	env := append(os.Environ(), "CGO_ENABLED=0", "GOOS=windows", "GOARCH=amd64",
		"GOFLAGS="+strings.TrimSpace(os.Getenv("GOFLAGS")+" -buildvcs=false"))
	pkgs, err := listPackages(tree, env)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, p := range pkgs {
		seen[p.importPath] = true
	}
	for path := range omit {
		if !seen[path] {
			return fmt.Errorf("the omission list names %s, which is not a package of the tree for windows", path)
		}
	}

	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []error
		sem  = make(chan struct{}, maxInt(1, runtime.NumCPU()))
	)
	run := func(dir string, argv ...string) {
		defer wg.Done()
		sem <- struct{}{}
		defer func() { <-sem }()
		cmd := exec.Command(goTool(), argv...)
		cmd.Dir, cmd.Env = dir, env
		if b, err := cmd.CombinedOutput(); err != nil {
			mu.Lock()
			errs = append(errs, fmt.Errorf("go %s: %v\n%s", strings.Join(argv, " "), err, b))
			mu.Unlock()
		}
	}
	var appExe string
	for i := range pkgs {
		p := &pkgs[i]
		if !p.tests {
			continue
		}
		p.exe = exeName(p.rel)
		if p.rel == appTestPkg {
			appExe = p.exe
		}
		wg.Add(1)
		go run(tree, "test", "-c", "-o", filepath.Join(out, "bin", p.exe), p.importPath)
	}
	for _, h := range helpers {
		wg.Add(1)
		go run(tree, "build", "-o", filepath.Join(out, "helpers", h.name+".exe"), h.pkg)
	}
	wg.Wait()
	if len(errs) > 0 {
		return fmt.Errorf("%d build(s) failed; the first: %w", len(errs), errs[0])
	}
	if appExe == "" {
		return fmt.Errorf("%s has no test binary to be the app.test helper", appTestPkg)
	}
	if err := copyFile(filepath.Join(out, "bin", appExe), filepath.Join(out, "helpers", "app.test.exe")); err != nil {
		return err
	}

	for i := range pkgs {
		p := &pkgs[i]
		names := omit[p.importPath]
		if len(names) == 0 {
			continue
		}
		if !p.tests {
			return fmt.Errorf("the omission list names tests of %s, which has none for windows", p.importPath)
		}
		static, err := staticTests(p.dir, p.testFiles)
		if err != nil {
			return err
		}
		p.static = static
		for n := range names {
			if !static[n] {
				return fmt.Errorf("the omission list names %s %s, which is not a test of it for windows", p.importPath, n)
			}
		}
		if len(names) == len(static) {
			p.skip = "*"
		} else {
			p.skip = "^(" + strings.Join(sortedKeys(names), "|") + ")$"
		}
	}
	files := []string{"aii.exe", "aii-plugin-worker.exe", "app.test.exe", "fakechild.exe", "wallprobe.exe"}
	var m strings.Builder
	fmt.Fprintf(&m, "commit=%s\ngoos=windows\ngoarch=amd64\n", *commit)
	for _, f := range files {
		h, err := hashFile(filepath.Join(out, "helpers", f))
		if err != nil {
			return err
		}
		fmt.Fprintf(&m, "%s=%s\n", f, h)
	}
	if err := os.WriteFile(filepath.Join(out, "helpers", "manifest.txt"), []byte(m.String()), 0o644); err != nil {
		return err
	}
	parts, err := deal(pkgs, omit, " "+*heavy+" ", *shards)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(out, "parts.txt"), []byte(parts), 0o644); err != nil {
		return err
	}
	var plan strings.Builder
	tested := 0
	for _, p := range pkgs {
		exe, skip := "-", "-"
		if p.tests {
			exe, tested = p.exe, tested+1
			if p.skip != "" {
				skip = p.skip
			}
		}
		fmt.Fprintf(&plan, "%s\t%s\t%s\t%s\n", p.importPath, p.rel, exe, skip)
	}
	if err := os.WriteFile(filepath.Join(out, "packages.txt"), []byte(plan.String()), 0o644); err != nil {
		return err
	}
	sum := sha256.Sum256([]byte(m.String()))
	fmt.Printf("PREBUILT_BUILT packages=%d with_tests=%d helpers=%d\n", len(pkgs), tested, len(files))
	fmt.Printf("PREBUILT_MANIFEST_SHA256=%s\n", hex.EncodeToString(sum[:]))
	return nil
}

type pkg struct {
	importPath, dir, rel string
	tests                bool
	testFiles            []string
	exe, skip            string
	static               map[string]bool
}

const maxPatterns = 24000

const defaultHeavy = "./internal/app ./internal/dashboard ./internal/identity ./internal/store ./internal/pluginhost ./internal/updates ./internal/witness ./internal/plugincatalog ./internal/memory ./internal/tools ./test"

func deal(pkgs []pkg, omit omission, heavy string, shards int) (string, error) {
	var b strings.Builder
	n := 0
	for i := range pkgs {
		p := &pkgs[i]
		if !p.tests || p.skip == "*" {
			continue
		}
		n++
		if len(p.skip) > maxPatterns {
			return "", fmt.Errorf("%s: its skip pattern is %d bytes, over the %d a Windows command line leaves it", p.importPath, len(p.skip), maxPatterns)
		}
		if !strings.Contains(heavy, " ./"+p.rel+" ") {
			fmt.Fprintf(&b, "p%d\t%s\t-\n", n, p.importPath)
			continue
		}
		if p.static == nil {
			static, err := staticTests(p.dir, p.testFiles)
			if err != nil {
				return "", err
			}
			p.static = static
		}
		var names []string
		for t := range p.static {
			if _, left := omit[p.importPath][t]; !left {
				names = append(names, t)
			}
		}
		sort.Strings(names)

		for _, t := range names {
			if len("^("+t+")$")+len(p.skip) > maxPatterns {
				return "", fmt.Errorf("%s: %s with the skip pattern is over the %d bytes a Windows command line leaves them", p.importPath, t, maxPatterns)
			}
		}

		var dealt [][]string
		for k := shards; ; k++ {
			dealt = make([][]string, k)
			for j, t := range names {
				dealt[j%k] = append(dealt[j%k], t)
			}
			fits := true
			for _, d := range dealt {
				if len("^("+strings.Join(d, "|")+")$")+len(p.skip) > maxPatterns {
					fits = false
				}
			}
			if fits {
				break
			}
		}
		for k, d := range dealt {
			if len(d) > 0 {
				fmt.Fprintf(&b, "h%d-%d\t%s\t^(%s)$\n", n, k, p.importPath, strings.Join(d, "|"))
			}
		}
	}
	return b.String(), nil
}

func listPackages(tree string, env []string) ([]pkg, error) {
	cmd := exec.Command(goTool(), "list", "-e", "-json=ImportPath,Dir,TestGoFiles,XTestGoFiles,Error", "./...")
	cmd.Dir, cmd.Env = tree, env
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	raw, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list ./... for windows: %v\n%s", err, stderr.Bytes())
	}
	var pkgs []pkg
	dec := json.NewDecoder(bytes.NewReader(raw))
	for {
		var p struct {
			ImportPath, Dir           string
			TestGoFiles, XTestGoFiles []string
			Error                     *struct{ Err string }
		}
		if err := dec.Decode(&p); err == io.EOF {
			break
		} else if err != nil {
			return nil, fmt.Errorf("go list ./... for windows: %v", err)
		}
		if p.Error != nil {
			return nil, fmt.Errorf("go list: %s: %s", p.ImportPath, p.Error.Err)
		}
		rel, err := filepath.Rel(tree, p.Dir)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			return nil, fmt.Errorf("package %s is not under the tree (%s)", p.ImportPath, p.Dir)
		}
		files := append(append([]string{}, p.TestGoFiles...), p.XTestGoFiles...)
		pkgs = append(pkgs, pkg{importPath: p.ImportPath, dir: p.Dir, rel: filepath.ToSlash(rel), tests: len(files) > 0, testFiles: files})
	}
	if len(pkgs) == 0 {
		return nil, errors.New("go list ./... for windows named no package")
	}
	return pkgs, nil
}

func exeName(rel string) string {
	if rel == "." {
		return "root.test.exe"
	}
	return strings.ReplaceAll(rel, "/", "_") + ".test.exe"
}

func staticTests(dir string, files []string) (map[string]bool, error) {
	fset := token.NewFileSet()
	names := map[string]bool{}
	var parsed []*ast.File
	for _, f := range files {
		af, err := parser.ParseFile(fset, filepath.Join(dir, f), nil, parser.ParseComments)
		if err != nil {
			return nil, err
		}
		parsed = append(parsed, af)
		for _, d := range af.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || fn.Type.Params == nil || len(fn.Type.Params.List) != 1 || len(fn.Type.Params.List[0].Names) > 1 {
				continue
			}

			if fn.Name.Name == "TestMain" && isTestingM(fn.Type.Params.List[0].Type) {
				continue
			}
			if isTest(fn.Name.Name, "Test") || isTest(fn.Name.Name, "Fuzz") {
				names[fn.Name.Name] = true
			}
		}
	}
	for _, ex := range doc.Examples(parsed...) {
		if ex.Output != "" || ex.EmptyOutput {
			names["Example"+ex.Name] = true
		}
	}
	return names, nil
}

func isTestingM(t ast.Expr) bool {
	star, ok := t.(*ast.StarExpr)
	if !ok {
		return false
	}
	switch x := star.X.(type) {
	case *ast.SelectorExpr:
		return x.Sel.Name == "M"
	case *ast.Ident:
		return x.Name == "M"
	}
	return false
}

func isTest(name, prefix string) bool {
	if !strings.HasPrefix(name, prefix) {
		return false
	}
	if len(name) == len(prefix) {
		return true
	}
	r, _ := utf8.DecodeRuneInString(name[len(prefix):])
	return !unicode.IsLower(r)
}

type planRow struct{ importPath, rel, exe, skip string }

func readPlan(path string) ([]planRow, string, error) {
	raw, sum, err := readSum(path)
	if err != nil {
		return nil, "", err
	}
	var rows []planRow
	for n, line := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 4 || f[0] == "" || f[1] == "" || f[2] == "" || f[3] == "" {
			return nil, "", fmt.Errorf("%s line %d: want IMPORTPATH<TAB>FOLDER<TAB>EXE<TAB>SKIP", path, n+1)
		}
		rows = append(rows, planRow{f[0], f[1], f[2], f[3]})
	}
	if len(rows) == 0 {
		return nil, "", fmt.Errorf("%s names no package", path)
	}
	return rows, sum, nil
}

type partRow struct {
	name, importPath string
	tests            []string
}

func readParts(path string) ([]partRow, string, error) {
	raw, sum, err := readSum(path)
	if err != nil {
		return nil, "", err
	}
	var rows []partRow
	for n, line := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 3 || !partName.MatchString(f[0]) || f[1] == "" {
			return nil, "", fmt.Errorf("%s line %d: want NAME<TAB>IMPORTPATH<TAB>RUN", path, n+1)
		}
		r := partRow{name: f[0], importPath: f[1]}
		if f[2] != "-" {
			if !strings.HasPrefix(f[2], "^(") || !strings.HasSuffix(f[2], ")$") {
				return nil, "", fmt.Errorf("%s line %d: a part's pattern is ^(A|B)$ or -", path, n+1)
			}
			r.tests = strings.Split(f[2][2:len(f[2])-2], "|")
			for _, t := range r.tests {
				if !testName.MatchString(t) {
					return nil, "", fmt.Errorf("%s line %d: %q is not a test's name", path, n+1, t)
				}
			}
		}
		rows = append(rows, r)
	}
	return rows, sum, nil
}

var ownLine = regexp.MustCompile(`^(|go version .*|native .*|native-suite: .*|NATIVE_EXIT=[0-9]+|NATIVE_DEDICATED .*|NATIVE_QUALIFICATION_(REFUSED|NO_RECEIPT) .*)$`)

var (
	partName = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	hex40    = regexp.MustCompile(`^[0-9a-f]{40}$`)
	header   = regexp.MustCompile(`^NATIVE_PART ([A-Za-z0-9_.-]+) (list|run) (\S+) rc=([0-9]{1,3}) bytes=([0-9]{1,12}) sha256=([0-9a-f]{64})$`)
)

type event struct {
	Action  string
	Package string `json:",omitempty"`
	Test    string `json:",omitempty"`
}

func convertCmd(args []string) error {
	fs := flag.NewFlagSet("convert", flag.ExitOnError)
	planPath := fs.String("plan", "", "packages.txt")
	partsPath := fs.String("parts", "", "parts.txt")
	omitPath := fs.String("omit", "", "the omission list")
	fs.Parse(args)
	if fs.NArg() != 2 || *planPath == "" || *partsPath == "" || *omitPath == "" {
		usage()
	}
	plan, planSum, err := readPlan(*planPath)
	if err != nil {
		return err
	}
	parts, partsSum, err := readParts(*partsPath)
	if err != nil {
		return err
	}
	omit, omitSum, err := readOmissions(*omitPath)
	if err != nil {
		return err
	}
	raw, rawSum, err := readSum(fs.Arg(0))
	if err != nil {
		return err
	}
	out, err := convert(plan, parts, omit, raw, test2json)
	if err != nil {
		return err
	}

	said := "PREBUILT_CONVERTED plan=" + planSum + " parts=" + partsSum + " omit=" + omitSum + " raw=" + rawSum
	f, err := os.OpenFile(fs.Arg(1), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(out); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	fmt.Println(said)
	return nil
}

func test2json(pkg string, b []byte) ([]byte, error) {
	cmd := exec.Command(goTool(), "tool", "test2json", "-p", pkg)
	cmd.Stdin = bytes.NewReader(b)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go tool test2json -p %s: %v %s", pkg, err, stderr.Bytes())
	}
	return out, nil
}

type pkgState struct {
	row    planRow
	listed map[string]bool
	lists  int
	parts  []string
	ran    map[string]string
	ranIn  map[string]map[string]bool
	rcs    map[string]int
	dealt  map[string][]string
}

func convert(plan []planRow, parts []partRow, omit omission, raw []byte, conv func(string, []byte) ([]byte, error)) ([]byte, error) {
	byPath := map[string]*pkgState{}
	for _, r := range plan {
		if _, dup := byPath[r.importPath]; dup {
			return nil, fmt.Errorf("the plan names %s twice", r.importPath)
		}
		byPath[r.importPath] = &pkgState{row: r, ran: map[string]string{}, ranIn: map[string]map[string]bool{}, rcs: map[string]int{}, dealt: map[string][]string{}}
	}
	partOf := map[string]*pkgState{}
	for _, p := range parts {
		st := byPath[p.importPath]
		if st == nil || st.row.exe == "-" || st.row.skip == "*" || p.name == dedicatedPart {
			return nil, fmt.Errorf("part %s is of %s, which the plan does not run", p.name, p.importPath)
		}
		if partOf[p.name] != nil {
			return nil, fmt.Errorf("the parts name %s twice", p.name)
		}
		partOf[p.name] = st
		st.parts = append(st.parts, p.name)
		st.dealt[p.name] = p.tests
	}
	var out bytes.Buffer
	noTests := func() {
		for _, r := range plan {
			said := "[no test files]"
			if r.skip == "*" {
				said = "[every test is on the omission list]"
			} else if r.exe != "-" {
				continue
			}

			writeEvent(&out, event{Action: "start", Package: r.importPath})
			b, _ := json.Marshal(struct{ Action, Package, Output string }{"output", r.importPath, "?   \t" + r.importPath + "\t" + said + "\n"})
			out.Write(b)
			out.WriteByte('\n')
			writeEvent(&out, event{Action: "skip", Package: r.importPath})
		}
	}
	emittedNoTests := false
	seenNames := map[string]bool{}
	for len(raw) > 0 {
		nl := bytes.IndexByte(raw, '\n')
		if nl < 0 {
			return nil, errors.New("the output ends in a line with no end: it was cut short")
		}
		line := string(raw[:nl])
		raw = raw[nl+1:]
		if !strings.HasPrefix(line, "NATIVE_PART") {
			if !ownLine.MatchString(strings.TrimSuffix(line, "\r")) {
				return nil, fmt.Errorf("a line outside the frames is not one of the run's own records: %q", line)
			}
			out.WriteString(line)
			out.WriteByte('\n')
			continue
		}
		m := header.FindStringSubmatch(line)
		if m == nil {
			return nil, fmt.Errorf("a frame's header is not one: %q", line)
		}
		name, kind, path := m[1], m[2], m[3]
		rc, _ := strconv.Atoi(m[4])
		size, _ := strconv.Atoi(m[5])
		if rc > 255 {
			return nil, fmt.Errorf("part %s: exit %d is not one from 0 to 255", name, rc)
		}
		if seenNames[name] {
			return nil, fmt.Errorf("part %s is framed twice", name)
		}
		seenNames[name] = true
		end := "\nNATIVE_PART_END " + name + "\n"
		if len(raw) < size+len(end) || string(raw[size:size+len(end)]) != end {
			return nil, fmt.Errorf("part %s is not %d bytes and its end: it was cut short or overrun", name, size)
		}
		body := raw[:size]
		raw = raw[size+len(end):]
		sum := sha256.Sum256(body)
		if hex.EncodeToString(sum[:]) != m[6] {
			return nil, fmt.Errorf("part %s is not the bytes its digest names", name)
		}
		st := byPath[path]
		if st == nil || st.row.exe == "-" || st.row.skip == "*" {
			return nil, fmt.Errorf("part %s is of %s, which the plan does not run", name, path)
		}
		switch kind {
		case "list":
			if st.lists++; st.lists > 1 {
				return nil, fmt.Errorf("%s is listed twice", path)
			}
			if rc != 0 {
				return nil, fmt.Errorf("the listing of %s ended %d", path, rc)
			}
			st.listed = map[string]bool{}
			for _, l := range strings.Split(string(body), "\n") {
				l = strings.TrimSuffix(l, "\r")
				if testName.MatchString(l) {
					st.listed[l] = true
				}
			}
		case "run":
			if st.listed == nil {
				return nil, fmt.Errorf("part %s of %s runs before its package's listing", name, path)
			}
			if name != dedicatedPart && partOf[name] != st {
				return nil, fmt.Errorf("part %s of %s is not a part the plan deals it", name, path)
			}
			if !emittedNoTests {
				noTests()
				emittedNoTests = true
			}
			ev, err := conv(path, body)
			if err != nil {
				return nil, fmt.Errorf("part %s: %w", name, err)
			}
			final := ""
			ranHere := map[string]bool{}
			for _, l := range bytes.Split(bytes.TrimSuffix(ev, []byte("\n")), []byte("\n")) {
				var e event
				if json.Unmarshal(l, &e) != nil {
					return nil, fmt.Errorf("part %s: test2json wrote a line that is not an event", name)
				}
				switch {
				case e.Test == "" && (e.Action == "pass" || e.Action == "fail" || e.Action == "skip"):
					final = e.Action
				case e.Action == "run" && !strings.Contains(e.Test, "/"):

					if prev, ok := st.ran[e.Test]; ok && prev != name && name != dedicatedPart {
						return nil, fmt.Errorf("%s %s ran in part %s and again in part %s", path, e.Test, prev, name)
					}
					ranHere[e.Test] = true
					if name != dedicatedPart {
						st.ran[e.Test] = name
					}
				}
			}
			out.Write(ev)
			switch {
			case rc == 0 && final != "pass" && final != "skip":
				return nil, fmt.Errorf("part %s ended 0 and its transcript does not say it passed (%q)", name, final)
			case rc != 0 && (final == "pass" || final == "skip"):
				return nil, fmt.Errorf("part %s ended %d and its transcript says it passed", name, rc)
			case rc != 0 && final == "":

				writeEvent(&out, event{Action: "fail", Package: path})
			}
			if name == dedicatedPart {
				for t := range ranHere {
					if !st.listed[t] {
						return nil, fmt.Errorf("%s %s ran in the dedicated part and is not in its listing", path, t)
					}
				}
				continue
			}
			st.ranIn[name] = ranHere
			st.rcs[name] = rc
		}
	}
	if !emittedNoTests {
		noTests()
	}
	if err := reconcile(plan, byPath, omit); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func reconcile(plan []planRow, byPath map[string]*pkgState, omit omission) error {
	var bad []string
	for _, r := range plan {
		st := byPath[r.importPath]
		left := omit[r.importPath]
		if r.exe == "-" || r.skip == "*" {
			continue
		}
		if st.lists != 1 || len(st.parts) == 0 {
			bad = append(bad, fmt.Sprintf("%s has %d listing(s) and the plan deals it %d part(s)", r.importPath, st.lists, len(st.parts)))
			continue
		}
		for t := range left {
			if !st.listed[t] {
				bad = append(bad, fmt.Sprintf("%s %s is on the omission list and not in its listing", r.importPath, t))
			}
			if _, ok := st.ran[t]; ok {
				bad = append(bad, fmt.Sprintf("%s %s is on the omission list and ran", r.importPath, t))
			}
		}
		for t := range st.ran {
			if !st.listed[t] {
				bad = append(bad, fmt.Sprintf("%s %s ran and is not in its listing", r.importPath, t))
			}
		}
		keep := func(t string) bool { _, gone := left[t]; return !gone }
		whole := map[string][]string{}
		if len(st.parts) > 1 || st.dealt[st.parts[0]] != nil {
			got := map[string]bool{}
			for _, part := range st.parts {
				for _, t := range st.dealt[part] {
					got[t] = true
				}
			}
			for t := range st.listed {
				if keep(t) && !got[t] {
					bad = append(bad, fmt.Sprintf("%s %s is listed and dealt to no part", r.importPath, t))
				}
			}
			for t := range got {
				if !st.listed[t] || !keep(t) {
					bad = append(bad, fmt.Sprintf("%s %s is dealt to a part and is not a listed test it keeps", r.importPath, t))
				}
			}
		} else {
			for t := range st.listed {
				if keep(t) {
					whole[st.parts[0]] = append(whole[st.parts[0]], t)
				}
			}
		}
		for _, part := range st.parts {
			rc, back := st.rcs[part]
			if !back {
				bad = append(bad, fmt.Sprintf("part %s of %s did not come back", part, r.importPath))
				continue
			}
			dealt := st.dealt[part]
			if dealt == nil {
				dealt = whole[part]
			}
			mine := map[string]bool{}
			for _, t := range dealt {
				mine[t] = true
				if rc == 0 && !st.ranIn[part][t] {
					bad = append(bad, fmt.Sprintf("%s %s was dealt to part %s, which ended 0, and did not run", r.importPath, t, part))
				}
			}
			for t := range st.ranIn[part] {
				if !mine[t] && st.listed[t] && keep(t) {
					bad = append(bad, fmt.Sprintf("%s %s ran in part %s, which was not dealt it", r.importPath, t, part))
				}
			}
		}
	}
	if len(bad) > 0 {
		sort.Strings(bad)
		return fmt.Errorf("the run does not reconcile: %s", strings.Join(bad, "; "))
	}
	return nil
}

func writeEvent(w *bytes.Buffer, e event) {
	b, _ := json.Marshal(e)
	w.Write(b)
	w.WriteByte('\n')
}

func sortedKeys(m map[string]string) []string {
	k := make([]string, 0, len(m))
	for s := range m {
		k = append(k, s)
	}
	sort.Strings(k)
	return k
}

func hashFile(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, bufio.NewReader(f)); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
