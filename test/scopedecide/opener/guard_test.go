package opener

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

const openerImport = "github.com/aiii-dot-id/aii-os/test/scopedecide/opener"

var openerFiles = []string{"opener.go", "opener_unix.go", "opener_other.go"}

var exempt = map[string]bool{
	"scopedecide/opener/opener.go":       true,
	"scopedecide/opener/opener_unix.go":  true,
	"scopedecide/opener/opener_other.go": true,
	"skipreport/opener.go":               true,
	"skipreport/opener_unix.go":          true,
}

func names(list ...string) map[string]bool {
	m := make(map[string]bool, len(list))
	for _, n := range list {
		m[n] = true
	}
	return m
}

var watchedNames = map[string]map[string]bool{
	"os": names("Open", "OpenFile", "ReadFile", "ReadDir", "Stat", "Lstat", "OpenRoot", "NewFile",
		"Executable", "Stdin", "WriteFile", "Create", "Mkdir", "MkdirAll", "Remove", "RemoveAll",
		"Rename", "Chtimes", "Chmod", "SameFile"),
	"io":            names("ReadAll", "Copy", "ReadFull"),
	"bufio":         names("NewReader", "NewScanner"),
	"path/filepath": names("WalkDir", "Walk", "EvalSymlinks", "Glob"),
	"os/exec":       names("Command", "CommandContext", "LookPath"),
}

var sysPackages = names("golang.org/x/sys/unix", "syscall")

var sysPrefixes = []string{"Open", "Read", "Stat", "Lstat", "Fstat", "Mkdir", "Unlink", "Rename",
	"Fchmod", "Chmod", "Getdents", "Readlink", "Access", "Faccessat", "Exec", "Write"}

var receiverNames = names("Stat", "Readdir", "Readdirnames", "ReadDir", "ReadFile", "ReadFrom",
	"RemoveAll", "OpenFile", "Open")

var limitNames = names("Tree", "WeightsLogs", "Record")

func watched(path, name string) bool {
	if watchedNames[path][name] {
		return true
	}
	if !sysPackages[path] || strings.HasSuffix(name, "_t") {
		return false
	}
	for _, p := range sysPrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

func shortName(path string) string { return path[strings.LastIndex(path, "/")+1:] }

type finding struct {
	file, fn, call string
	line           int
	limit          bool
}

func (f finding) key() string { return f.file + ":" + f.fn + ":" + f.call }

type ref struct {
	file, fn, name string
	method, called bool
	line           int
}

type unit struct {
	name    string
	method  bool
	display string
}

type scanResult struct {
	findings []finding
	units    map[string]bool
}

type srcFile struct {
	rel     string
	ast     *ast.File
	imports map[string]string
	pkgVars map[any]bool
}

type pkgScan struct {
	fset      *token.FileSet
	findings  []finding
	refs      []ref
	units     map[string]unit
	copyNames map[string]bool
}

func packageDirs(testDir string) ([]string, error) {
	top := filepath.Join(testDir, "scopedecide")
	dirs := []string{top}
	var below func(dir string) error
	below = func(dir string) error {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if !e.IsDir() || e.Name() == "testdata" || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			sub := filepath.Join(dir, e.Name())
			dirs = append(dirs, sub)
			if err := below(sub); err != nil {
				return err
			}
		}
		return nil
	}
	if err := below(top); err != nil {
		return nil, err
	}
	skip := filepath.Join(testDir, "skipreport")
	if _, err := os.ReadDir(skip); err != nil {
		return nil, err
	}
	return append(dirs, skip), nil
}

func sourceFiles(testDir, dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var rels []string
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") {
			continue
		}
		rel, err := filepath.Rel(testDir, filepath.Join(dir, n))
		if err != nil {
			return nil, err
		}
		rels = append(rels, filepath.ToSlash(rel))
	}
	return rels, nil
}

func scanTree(testDir string) (scanResult, error) {
	dirs, err := packageDirs(testDir)
	if err != nil {
		return scanResult{}, err
	}
	res := scanResult{units: map[string]bool{}}
	for _, dir := range dirs {
		rels, err := sourceFiles(testDir, dir)
		if err != nil {
			return scanResult{}, err
		}
		s, err := scanPackage(testDir, rels)
		if err != nil {
			return scanResult{}, err
		}
		res.findings = append(res.findings, s.findings...)
		res.findings = append(res.findings, s.wrappers()...)
		for k := range s.units {
			res.units[k] = true
		}
	}
	return res, nil
}

func scanPackage(testDir string, rels []string) (*pkgScan, error) {
	s := &pkgScan{fset: token.NewFileSet(), units: map[string]unit{}, copyNames: map[string]bool{}}
	var files []*srcFile
	for _, rel := range rels {
		f, err := s.parse(testDir, rel)
		if err != nil {
			return nil, err
		}

		if isOpenerFile(rel) {
			for _, d := range f.ast.Decls {
				if fd, ok := d.(*ast.FuncDecl); ok && fd.Recv == nil {
					s.copyNames[fd.Name.Name] = true
				}
			}
		}
		if !exempt[rel] {
			files = append(files, f)
		}
	}
	for _, f := range files {
		s.scanFile(f)
	}
	return s, nil
}

func isOpenerFile(rel string) bool {
	for _, n := range openerFiles {
		if filepath.Base(rel) == n {
			return true
		}
	}
	return false
}

func (s *pkgScan) parse(testDir, rel string) (*srcFile, error) {
	af, err := parser.ParseFile(s.fset, filepath.Join(testDir, filepath.FromSlash(rel)), nil, 0)
	if err != nil {
		return nil, err
	}
	f := &srcFile{rel: rel, ast: af, imports: map[string]string{}, pkgVars: map[any]bool{}}
	for _, spec := range af.Imports {
		path := strings.Trim(spec.Path.Value, "\"`")
		local := shortName(path)
		if spec.Name != nil {
			local = spec.Name.Name
		}
		if local == "." && (watchedNames[path] != nil || sysPackages[path] || path == openerImport) {
			s.add(f, "import", ". "+path, spec.Pos(), false)
		}
		if local != "." && local != "_" {
			f.imports[local] = path
		}
	}
	return f, nil
}

func (s *pkgScan) add(f *srcFile, fn, call string, pos token.Pos, limit bool) {
	s.findings = append(s.findings, finding{file: f.rel, fn: fn, call: call,
		line: s.fset.Position(pos).Line, limit: limit})
}

func (s *pkgScan) scanFile(f *srcFile) {
	for _, d := range f.ast.Decls {
		if gd, ok := d.(*ast.GenDecl); ok && gd.Tok == token.VAR {
			for _, sp := range gd.Specs {
				f.pkgVars[sp] = true
			}
		}
	}
	for _, d := range f.ast.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			u := funcUnit(d)
			s.units[f.rel+":"+u.display] = u
			if d.Body != nil {
				s.walk(f, u.display, d.Body)
			}
		case *ast.GenDecl:
			if d.Tok == token.VAR {
				s.scanVars(f, d)
			}
		}
	}
}

func (s *pkgScan) scanVars(f *srcFile, d *ast.GenDecl) {
	for _, sp := range d.Specs {
		vs := sp.(*ast.ValueSpec)
		for i, v := range vs.Values {
			name := vs.Names[0].Name
			if len(vs.Values) == len(vs.Names) {
				name = vs.Names[i].Name
			}
			u := unit{name: name, display: "var:" + name}
			s.units[f.rel+":"+u.display] = u
			s.walk(f, u.display, v)
		}
	}
}

func funcUnit(d *ast.FuncDecl) unit {
	if d.Recv == nil || len(d.Recv.List) == 0 {
		return unit{name: d.Name.Name, display: d.Name.Name}
	}
	t := d.Recv.List[0].Type
	for {
		switch x := t.(type) {
		case *ast.StarExpr:
			t = x.X
			continue
		case *ast.IndexExpr:
			t = x.X
			continue
		case *ast.IndexListExpr:
			t = x.X
			continue
		}
		break
	}
	return unit{name: d.Name.Name, method: true, display: types.ExprString(t) + "." + d.Name.Name}
}

type walker struct {
	s        *pkgScan
	f        *srcFile
	fn       string
	selCalls map[*ast.SelectorExpr]bool
	callees  map[ast.Expr]bool
}

func (s *pkgScan) walk(f *srcFile, fn string, n ast.Node) {
	w := &walker{s: s, f: f, fn: fn, selCalls: map[*ast.SelectorExpr]bool{}, callees: map[ast.Expr]bool{}}
	ast.Inspect(n, w.visit)
}

func (w *walker) visit(n ast.Node) bool {
	switch x := n.(type) {
	case *ast.CallExpr:
		w.call(x)
	case *ast.SelectorExpr:
		w.selector(x)
		ast.Inspect(x.X, w.visit)
		return false
	case *ast.Ident:
		w.ident(x)
	}
	return true
}

func (w *walker) pkgPath(e ast.Expr) (string, bool) {
	id, ok := e.(*ast.Ident)
	if !ok || id.Obj != nil {
		return "", false
	}
	p, ok := w.f.imports[id.Name]
	return p, ok
}

func (w *walker) openerFunc(e ast.Expr) (string, bool) {
	switch x := e.(type) {
	case *ast.SelectorExpr:
		if p, ok := w.pkgPath(x.X); ok && p == openerImport {
			return x.Sel.Name, true
		}
	case *ast.Ident:
		if w.s.copyNames[x.Name] && w.packageLevel(x) {
			return x.Name, true
		}
	}
	return "", false
}

const readAsValue = "opener.Read taken as a value"

func (w *walker) call(x *ast.CallExpr) {
	w.callees[x.Fun] = true
	if name, ok := w.openerFunc(x.Fun); ok && name == "Read" && len(x.Args) == 2 {
		want := ""
		if c, ok := x.Args[1].(*ast.CallExpr); ok {
			want, _ = w.openerFunc(c.Fun)
		}
		switch want {
		case "Tree", "WeightsLogs":
			w.s.add(w.f, w.fn, "opener.Read(opener."+want+"())", x.Pos(), true)
		case "Digest", "Record":
		default:
			w.s.add(w.f, w.fn, "opener.Read(a want not named by its constructor)", x.Pos(), true)
		}
	}
	sel, ok := x.Fun.(*ast.SelectorExpr)
	if !ok || !receiverNames[sel.Sel.Name] {
		return
	}
	call := types.ExprString(sel)
	if p, isPkg := w.pkgPath(sel.X); isPkg {
		if watched(p, sel.Sel.Name) || p == openerImport {
			return
		}
		call = shortName(p) + "." + sel.Sel.Name
	}
	w.selCalls[sel] = true
	w.s.add(w.f, w.fn, call, sel.Sel.Pos(), false)
}

func (w *walker) selector(x *ast.SelectorExpr) {
	name := x.Sel.Name
	if p, ok := w.pkgPath(x.X); ok {
		switch {
		case watched(p, name):
			w.s.add(w.f, w.fn, shortName(p)+"."+name, x.Sel.Pos(), false)
		case p == openerImport && limitNames[name]:
			w.s.add(w.f, w.fn, "opener."+name, x.Sel.Pos(), true)
		case p == openerImport && name == "Read" && !w.callees[x]:
			w.s.add(w.f, w.fn, readAsValue, x.Sel.Pos(), true)
		}
		return
	}
	if !w.selCalls[x] {
		w.s.refs = append(w.s.refs, ref{file: w.f.rel, fn: w.fn, name: name, method: true,
			called: w.callees[x], line: w.s.fset.Position(x.Sel.Pos()).Line})
	}
}

func (w *walker) ident(x *ast.Ident) {
	if !w.packageLevel(x) {
		return
	}
	if w.s.copyNames[x.Name] && limitNames[x.Name] {
		w.s.add(w.f, w.fn, "opener."+x.Name, x.Pos(), true)
	}
	if w.s.copyNames[x.Name] && x.Name == "Read" && !w.callees[x] {
		w.s.add(w.f, w.fn, readAsValue, x.Pos(), true)
	}
	w.s.refs = append(w.s.refs, ref{file: w.f.rel, fn: w.fn, name: x.Name,
		called: w.callees[x], line: w.s.fset.Position(x.Pos()).Line})
}

func (w *walker) packageLevel(x *ast.Ident) bool {
	if x.Obj == nil {
		return true
	}
	return x.Obj.Kind == ast.Fun || w.f.pkgVars[x.Obj.Decl]
}

func (s *pkgScan) wrappers() []finding {
	funcs, methods := map[string]string{}, map[string][]string{}
	for _, f := range s.findings {
		u, ok := s.units[f.file+":"+f.fn]
		if f.limit || !ok {
			continue
		}
		if u.method {
			if !containsString(methods[u.name], u.display) {
				methods[u.name] = append(methods[u.name], u.display)
			}
		} else {
			funcs[u.name] = u.name
		}
	}
	var out []finding
	for _, r := range s.refs {
		if !r.called && strings.HasPrefix(r.fn, "var:") {
			continue
		}
		var call string
		if r.method && len(methods[r.name]) > 0 && !containsString(methods[r.name], r.fn) {
			sort.Strings(methods[r.name])
			call = strings.Join(methods[r.name], "|")
		}
		if !r.method && funcs[r.name] != "" && r.fn != r.name && r.fn != "var:"+r.name {
			call = funcs[r.name]
		}
		if call != "" {
			out = append(out, finding{file: r.file, fn: r.fn, call: call, line: r.line})
		}
	}
	return out
}

func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

type exception struct {
	key    string
	count  int
	status string
	commit string
	reason string
}

type problem struct{ kind, key, detail string }

func (p problem) String() string { return p.kind + " " + p.key + ": " + p.detail }

func check(res scanResult, list []exception, sites map[string]map[string]int) []problem {
	found := map[string][]int{}
	limits := map[string][]int{}
	atSite := map[string][]int{}
	allowed := map[string]int{}
	for _, f := range res.findings {
		if f.limit {
			if n := permitted(f, sites); n > 0 {
				atSite[f.key()] = append(atSite[f.key()], f.line)
				allowed[f.key()] = n
			} else {
				limits[f.key()] = append(limits[f.key()], f.line)
			}
			continue
		}
		found[f.key()] = append(found[f.key()], f.line)
	}
	var probs []problem
	for k, lines := range limits {
		probs = append(probs, problem{"limit", k, "a Limit want or the record grammar outside its sites, " + linesOf(lines)})
	}

	for k, lines := range atSite {
		if len(lines) > allowed[k] {
			probs = append(probs, problem{"limit-over-count", k, fmt.Sprintf("allowed %d at its site, found %d, %s", allowed[k], len(lines), linesOf(lines))})
		}
	}
	listed := map[string]int{}
	for _, e := range list {
		if _, dup := listed[e.key]; dup {
			probs = append(probs, problem{"listed-twice", e.key, "one entry a key"})
		}
		listed[e.key] += e.count
	}
	for k, lines := range found {
		switch n := listed[k]; {
		case n == 0:
			probs = append(probs, problem{"not-listed", k, linesOf(lines)})
		case len(lines) > n:
			probs = append(probs, problem{"over-count", k, fmt.Sprintf("listed %d, found %d, %s", n, len(lines), linesOf(lines))})
		}
	}
	for k, n := range listed {
		if len(found[k]) < n {
			probs = append(probs, problem{"stale", k, fmt.Sprintf("listed %d, found %d", n, len(found[k]))})
		}
	}
	sort.Slice(probs, func(i, j int) bool { return probs[i].String() < probs[j].String() })
	return probs
}

func permitted(f finding, sites map[string]map[string]int) int {
	want := strings.TrimPrefix(f.call, "opener.")
	if i := strings.Index(want, "(opener."); i >= 0 {
		want = strings.TrimSuffix(want[i+len("(opener."):], "())")
	}
	return sites[want][f.file+":"+f.fn]
}

func linesOf(lines []int) string {
	s := make([]string, len(lines))
	for i, l := range lines {
		s[i] = fmt.Sprint(l)
	}
	return "line " + strings.Join(s, ", ")
}

var limitSites = map[string]map[string]int{
	"Tree": {
		"scopedecide/lists.go:inOwnRepository": 1,
		"scopedecide/lists.go:need":            1,
		"scopedecide/plan/plan.go:loadWeights": 1,
		"skipreport/held_unix.go:readCritical": 1,
	},
	"WeightsLogs": {"scopedecide/weights/weights.go:scanLog": 1},
	"Record":      {"scopedecide/lists.go:jobRC": 1, "scopedecide/leftroots.go:endedWhy": 1},
}

func TestGuardRealTree(t *testing.T) {
	res, err := scanTree(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.findings) == 0 {
		t.Fatal("the guard found nothing: it is not reading the sources")
	}
	for _, p := range check(res, exceptions, limitSites) {
		t.Error(p)
	}
}

func TestGuardListIsWellFormed(t *testing.T) {
	commits := names("C3", "C4", "C5", "C6")
	for _, e := range exceptions {
		if strings.Count(e.key, ":") < 2 || e.count < 1 || e.reason == "" {
			t.Errorf("%s: an entry needs FILE:FUNCTION:CALL, a count and a reason", e.key)
		}
		switch e.status {
		case "EXCEPTED", "UNTABLED":
			if e.commit != "" {
				t.Errorf("%s: %s names no commit that removes it", e.key, e.status)
			}
		case "MOVED", "GONE":
			if !commits[e.commit] {
				t.Errorf("%s: %s must name the commit that removes it, C3 to C6", e.key, e.status)
			}
		default:
			t.Errorf("%s: class %q", e.key, e.status)
		}
	}
	res, err := scanTree(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	for want, sites := range limitSites {
		for s, n := range sites {
			if n < 1 {
				t.Errorf("the %s site %s allows %d asks", want, s, n)
			}
			if !res.units[s] {
				t.Errorf("the %s site %s is not a function of the tree", want, s)
			}
		}
	}
}

func plantTree(t *testing.T, edits map[string]func(*testing.T, string) string) string {
	t.Helper()
	real, root := filepath.Join("..", ".."), t.TempDir()
	dirs, err := packageDirs(real)
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range dirs {
		rels, err := sourceFiles(real, dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, rel := range rels {
			raw, err := os.ReadFile(filepath.Join(real, filepath.FromSlash(rel)))
			if err != nil {
				t.Fatal(err)
			}
			src := string(raw)
			if edit, ok := edits[rel]; ok {
				src = edit(t, src)
				delete(edits, rel)
			}
			dst := filepath.Join(root, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(dst, []byte(src), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}

	for rel, edit := range edits {
		if !strings.HasPrefix(rel, "new:") {
			t.Fatalf("the planted edit of %s found no such file", rel)
		}
		dst := filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(rel, "new:")))
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, []byte(edit(t, "")), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func appendFunc(code string) func(*testing.T, string) string {
	return func(_ *testing.T, src string) string { return src + "\n" + code + "\n" }
}

func addImport(spec string, then func(*testing.T, string) string) func(*testing.T, string) string {
	return func(t *testing.T, src string) string {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, "planted.go", src, parser.PackageClauseOnly)
		if err != nil {
			t.Fatal(err)
		}
		at := fset.Position(f.Name.End()).Offset
		return then(t, src[:at]+"\n\nimport "+spec+"\n"+src[at:])
	}
}

func insertInFunc(fn, stmt string) func(*testing.T, string) string {
	return func(t *testing.T, src string) string {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, "planted.go", src, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			if fd, ok := d.(*ast.FuncDecl); ok && funcUnit(fd).display == fn && fd.Body != nil {
				at := fset.Position(fd.Body.Lbrace).Offset + 1
				return src[:at] + "\n\t" + stmt + "\n" + src[at:]
			}
		}
		t.Fatalf("no function %s to plant in", fn)
		return ""
	}
}

type plantedCase struct {
	name  string
	edits map[string]func(*testing.T, string) string
	list  func([]exception) []exception
	want  []string
}

func plantedCases() []plantedCase {
	lists, rundir := "scopedecide/lists.go", "scopedecide/rundir.go"
	removed := exceptions[len(exceptions)/2]

	limitIn := func(want string) map[string]func(*testing.T, string) string {
		return map[string]func(*testing.T, string) string{lists: appendFunc("func plantedLimit(p, s string) { _, _ = opener.Read(p, " + want + ") }")}
	}
	return []plantedCase{
		{name: "the real tree", want: nil},
		{name: "1 a new read in lists.go",
			edits: map[string]func(*testing.T, string) string{lists: appendFunc(`func plantedRead() { _, _ = os.ReadFile("planted") }`)},
			want:  []string{"not-listed " + lists + ":plantedRead:os.ReadFile"}},
		{name: "2 the list one entry short",
			list: func(l []exception) []exception { return without(l, removed.key) },
			want: []string{"not-listed " + removed.key}},
		{name: "3 an entry that matches nothing",
			list: func(l []exception) []exception {
				return append(append([]exception(nil), l...), exception{lists + ":plantedNothing:os.ReadFile", 1, "EXCEPTED", "", "planted"})
			},
			want: []string{"stale " + lists + ":plantedNothing:os.ReadFile"}},
		{name: "4 a renamed import",
			edits: map[string]func(*testing.T, string) string{lists: addImport(`o "os"`,
				appendFunc(`func plantedRenamed() { _, _ = o.ReadFile("planted") }`))},
			want: []string{"not-listed " + lists + ":plantedRenamed:os.ReadFile"}},
		{name: "5 a reference that is not a call",
			edits: map[string]func(*testing.T, string) string{lists: appendFunc(`func plantedValue() { r := os.ReadFile; _, _ = r("planted") }`)},
			want:  []string{"not-listed " + lists + ":plantedValue:os.ReadFile"}},
		{name: "6 a new caller of an excepted reader",
			edits: map[string]func(*testing.T, string) string{rundir: appendFunc(`func plantedStat(fd int) { _, _ = fstat(fd) }`)},
			want:  []string{"not-listed " + rundir + ":plantedStat:fstat"}},
		{name: "7a a read by digest, at any site", edits: limitIn("opener.Digest(s)"), want: nil},
		{name: "7b the same read by Tree, at a site not permitted", edits: limitIn("opener.Tree()"),
			want: []string{"limit " + lists + ":plantedLimit:opener.Read(opener.Tree())", "limit " + lists + ":plantedLimit:opener.Tree"}},

		{name: "7c Tree at its own site, asked once (the real tree's need)", want: nil},
		{name: "7d WeightsLogs at Tree's site",
			edits: map[string]func(*testing.T, string) string{lists: insertInFunc("need", `_, _ = opener.Read("x.log", opener.WeightsLogs())`)},
			want:  []string{"limit " + lists + ":need:opener.Read(opener.WeightsLogs())", "limit " + lists + ":need:opener.WeightsLogs"}},
		{name: "7e the record grammar outside jobRC", edits: limitIn("opener.Record(opener.JobRecord)"),
			want: []string{"limit " + lists + ":plantedLimit:opener.Record"}},
		{name: "7f a second Tree read at Tree's own site",
			edits: map[string]func(*testing.T, string) string{lists: insertInFunc("need", `_, _ = opener.Read("other.txt", opener.Tree())`)},
			want:  []string{"limit-over-count " + lists + ":need:opener.Read(opener.Tree())", "limit-over-count " + lists + ":need:opener.Tree"}},
		{name: "7g Tree bound to a local in need and used for two reads",
			edits: map[string]func(*testing.T, string) string{lists: insertInFunc("need", `w := opener.Tree(); _, _ = opener.Read("one.txt", w); _, _ = opener.Read("other.txt", w)`)},
			want:  []string{"limit " + lists + ":need:opener.Read(a want not named by its constructor)", "limit-over-count " + lists + ":need:opener.Tree"}},
		{name: "7h Read taken as a value in need, its want a Tree",
			edits: map[string]func(*testing.T, string) string{lists: insertInFunc("need", `r := opener.Read; _, _ = r("other.txt", opener.Tree())`)},
			want:  []string{"limit " + lists + ":need:" + readAsValue, "limit-over-count " + lists + ":need:opener.Tree"}},
		{name: "9 a fourth file of the opener asking a Limit by its bare name",
			edits: map[string]func(*testing.T, string) string{"new:scopedecide/opener/planted.go": func(*testing.T, string) string {
				return "package opener\n\nfunc plantedOwn(p string) { _, _ = Read(p, Tree()) }\n"
			}},
			want: []string{"limit scopedecide/opener/planted.go:plantedOwn:opener.Read(opener.Tree())", "limit scopedecide/opener/planted.go:plantedOwn:opener.Tree"}},

		{name: "7i a skipreport log entry read by Tree",
			edits: map[string]func(*testing.T, string) string{"skipreport/held_unix.go": insertInFunc("readLogEntry", `_, _ = Read(name, Tree())`)},
			want:  []string{"limit skipreport/held_unix.go:readLogEntry:opener.Read(opener.Tree())", "limit skipreport/held_unix.go:readLogEntry:opener.Tree"}},
		{name: "8 one more read of an excepted call in its function",
			edits: map[string]func(*testing.T, string) string{rundir: insertInFunc("runDir.jobLogs", `_, _ = io.ReadAll(nil)`)},
			want:  []string{"over-count " + rundir + ":runDir.jobLogs:io.ReadAll"}},
	}
}

func without(list []exception, key string) []exception {
	var out []exception
	for _, e := range list {
		if e.key != key {
			out = append(out, e)
		}
	}
	return out
}

func TestGuardPlanted(t *testing.T) {
	for _, c := range plantedCases() {
		t.Run(c.name, func(t *testing.T) {
			if c.edits == nil {
				c.edits = map[string]func(*testing.T, string) string{}
			}
			res, err := scanTree(plantTree(t, c.edits))
			if err != nil {
				t.Fatal(err)
			}
			list := exceptions
			if c.list != nil {
				list = c.list(exceptions)
			}
			var got []string
			for _, p := range check(res, list, limitSites) {
				got = append(got, p.kind+" "+p.key)
			}
			sort.Strings(got)
			want := append([]string(nil), c.want...)
			sort.Strings(want)
			if strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Errorf("the guard reported\n\t%s\nwant\n\t%s", strings.Join(got, "\n\t"), strings.Join(want, "\n\t"))
			}
		})
	}
}

var exceptions = []exception{

	{"scopedecide/endline/endline.go:ReadFile:os.ReadFile", 1, "MOVED", "C6", ":110 reads a sealed list whole, held to no digest: C4 moved every reader but these to ReadRef; it stays for shards' EXPECTED and PKGLIST, whose paths come from the job rows (jobs.go:188, :248; section 9.3), and for plan's TESTS, split's or browser-pick's list, whose ref the runner cannot hold beside the count it keeps as their answer (the site C4 names to the lead); C6 removes it"},
	{"scopedecide/endline/endline.go:WriteFile:os.OpenFile", 1, "EXCEPTED", "", ":128 creates a sealed list (O_EXCL): a write; since C4 it returns the SHA-256 of the bytes written, which the call prints as a ref [C4 (changed, stays excepted)]"},

	{"scopedecide/endline/ref.go:WriteManifest:WriteFile", 1, "UNTABLED", "", "not in the page's table (new in C4): a call of WriteFile, a writer of this package (5.3); a manifest is a sealed list WriteFile writes; its own reference is EXCEPTED"},

	{"scopedecide/execution/execution.go:Main:run", 1, "UNTABLED", "", "not in the page's table: a call of run, a reader of this package (5.3); its own references are EXCEPTED (EXPECTED is read by its ref since C4)"},
	{"scopedecide/execution/execution.go:run:os.MkdirAll", 1, "EXCEPTED", "", ":65 MkdirAll of the output folder: a write: makes the folder the call writes into"},
	{"scopedecide/execution/execution.go:run:ensureFreshDestinations", 1, "UNTABLED", "", "not in the page's table: a call of ensureFreshDestinations, a reader of this package (5.3); its own references are EXCEPTED"},
	{"scopedecide/execution/execution.go:run:writeExclusiveBytes", 2, "UNTABLED", "", "not in the page's table: a call of writeExclusiveBytes, a reader of this package (5.3); its own references are EXCEPTED"},
	{"scopedecide/execution/execution.go:ensureFreshDestinations:os.Lstat", 1, "EXCEPTED", "", ":100 Lstat: the two output names are free: tests a name before a write; its answer can only refuse"},
	{"scopedecide/execution/execution.go:writeExclusiveBytes:os.OpenFile", 1, "EXCEPTED", "", ":231 creates an output (O_EXCL): a write"},

	{"scopedecide/host.go:hostCall:os.Stat", 1, "EXCEPTED", "", ":45 Stat of the runner's folder: a folder, tested for presence; it names where the runner is and reads no bytes; the files below it are read as TREE"},
	{"scopedecide/host.go:toolchain:os.Lstat", 1, "EXCEPTED", "", ":81 Lstat of preferredGo (/opt/go-current/bin/go): chooses the program the runner starts; reads no bytes a verdict is made from (limit 8.6); only no such name falls back to PATH, any other failure is refused"},
	{"scopedecide/host.go:toolchain:os.Stat", 1, "EXCEPTED", "", ":102 Stat of the chosen go: as host.go:81"},
	{"scopedecide/host.go:toolchain:filepath.EvalSymlinks", 1, "EXCEPTED", "", ":94 EvalSymlinks of that go: as host.go:81; a failure is refused"},
	{"scopedecide/host.go:toolchain:exec.LookPath", 1, "EXCEPTED", "", ":84 exec.LookPath(\"go\") (stats PATH entries), only when nothing is at preferredGo: as host.go:81"},
	{"scopedecide/host.go:private:unix.Mkdir", 1, "EXCEPTED", "", ":110 unix.Mkdir of a scratch folder: a write"},
	{"scopedecide/host.go:private:unix.Open", 1, "EXCEPTED", "", ":114 unix.Open of that folder: opens the folder it made, to set and read back its mode"},
	{"scopedecide/host.go:private:unix.Fchmod", 1, "EXCEPTED", "", ":120 unix.Fchmod: a write"},
	{"scopedecide/host.go:private:fstat", 1, "EXCEPTED", "", ":124 fstat (wrapper call): mode read back: the mode of a folder it made, from its own descriptor"},
	{"scopedecide/host.go:subreaperMeasured:exec.Command", 2, "EXCEPTED", "", ":185 exec.Command(\"sleep\") for the orphan: starts a process; reads no file; :211 exec.Command(self): starts a process"},
	{"scopedecide/host.go:subreaperMeasured:os.Executable", 1, "EXCEPTED", "", ":205 os.Executable (its own image path): names itself to start itself"},
	{"scopedecide/host.go:subreaperMeasured:os.ReadFile", 1, "EXCEPTED", "", ":225 reads /proc/PID/stat: /proc process state, not a file a job wrote"},
	{"scopedecide/host.go:alive:os.ReadFile", 1, "EXCEPTED", "", ":270 reads /proc/PID/stat: /proc process state; decides only how long the grace lasts"},
	{"scopedecide/host.go:alive:psObserve", 1, "UNTABLED", "", "not in the page's table: a call of psObserve, a reader of this package (5.3); its own references are EXCEPTED"},
	{"scopedecide/host.go:psObserve:exec.Command", 1, "EXCEPTED", "", ":296 exec.Command(ps): process state through ps's pipes, not a file"},
	{"scopedecide/host.go:sweepReady:io.ReadAll", 1, "EXCEPTED", "", ":325 io.ReadAll of standard input: a pipe from the runner's own function (race_scope_sweep_py), not a file; the opener refuses pipes by design"},
	{"scopedecide/host.go:sweepReady:bufio.NewReader", 1, "EXCEPTED", "", ":325 io.ReadAll of standard input: a pipe from the runner's own function (race_scope_sweep_py), not a file; the opener refuses pipes by design"},
	{"scopedecide/host.go:sweepReady:os.Stdin", 1, "EXCEPTED", "", ":325 io.ReadAll of standard input: a pipe from the runner's own function (race_scope_sweep_py), not a file; the opener refuses pipes by design"},
	{"scopedecide/host.go:sweepReady:os.Stat", 1, "EXCEPTED", "", ":330 Stat of /proc: /proc present, a folder"},

	{"scopedecide/jobs.go:jobRows:os.ReadFile", 1, "GONE", "C6", ":62 reads JOBS, the shell's rows: the launches come as arguments (G2); JOBS is no longer written"},
	{"scopedecide/jobs.go:shards:judgeShards", 1, "UNTABLED", "", "not in the page's table: a call of judgeShards, a reader of this package (5.3), shards' judgement with its sections written to a buffer; its own references are UNTABLED and MOVED C6"},
	{"scopedecide/jobs.go:judgeShards:jobRows", 1, "UNTABLED", "", "not in the page's table: a call of jobRows, a reader of this package (5.3); its own references are GONE C6, so this entry goes stale when they move"},
	{"scopedecide/jobs.go:judgeShards:endline.ReadFile", 2, "MOVED", "C6", ":221 reads EXPECTED, the plan's N.tests: RUNNER: plan's manifest ref, passed with the launch (section 9.3); :281 reads PKGLIST, the package's list: RUNNER: split's STAY ref, or browser-pick's TESTS ref, passed with the launch"},
	{"scopedecide/jobs.go:scopes:jobRows", 1, "UNTABLED", "", "not in the page's table: a call of jobRows, a reader of this package (5.3); its own references are GONE C6, so this entry goes stale when they move"},

	{"scopedecide/lists.go:appendAssigned:os.OpenFile", 1, "EXCEPTED", "", ":169 appends to ELSEWHERE / ASSIGNED (appendAssigned, :216 since C5): a write; since C5 (G1) it appends to ASSIGNED alone, a diagnostic no program reads (9.12): ELSEWHERE is one sealed list a package, written by elsewhere with endline.WriteFile, in a manifest whose one ref the runner hands to skipreport -elsewhere [C4 (changed, stays excepted)]"},
	{"scopedecide/lists.go:pickAnswer:appendAssigned", 1, "UNTABLED", "", "not in the page's table: :290 a call of appendAssigned, a writer of this package (5.3), from browser-pick's answer, for ASSIGNED alone since C5; its own reference is EXCEPTED"},
	{"scopedecide/lists.go:rest:exec.Command", 1, "EXCEPTED", "", ":334 exec.Command(go list): pipes from a child it runs, read in-process; not files"},
	{"scopedecide/lists.go:importPath:exec.Command", 1, "EXCEPTED", "", ":533 exec.Command(go list -f {{.ImportPath}}): pipes from a child it runs, read in-process; not files"},
	{"scopedecide/lists.go:need:os.Stat", 1, "EXCEPTED", "", ":468b Stat of test/browserscope: a folder: the opener reads files only; in the own repository its absence fails the run (:468a, release_critical.txt, moved to Tree in C3)"},

	{"scopedecide/plan/plan.go:Main:run", 1, "UNTABLED", "", "not in the page's table: a call of run, a reader of this package (5.3); its own references are MOVED C6, so this entry goes stale when they move"},
	{"scopedecide/plan/plan.go:run:endline.ReadFile", 1, "MOVED", "C6", ":57 reads TESTS: RUNNER: split's STAY ref, or browser-pick's TESTS ref; not in C4: each call keeps its count as the answer the runner decides on, and the 9.2 form cannot capture that answer and a ref from one call (the site C4 names to the lead); C6 needs the same refs for shards' PKGLIST"},
	{"scopedecide/plan/plan.go:run:writePlan", 1, "UNTABLED", "", "not in the page's table: a call of writePlan, a reader of this package (5.3); its own references are EXCEPTED"},
	{"scopedecide/plan/plan.go:writePlan:os.MkdirAll", 1, "EXCEPTED", "", ":245 MkdirAll of the plan folder: a write"},
	{"scopedecide/plan/plan.go:writePlan:writeExclusiveFile", 1, "UNTABLED", "", "not in the page's table: a call of writeExclusiveFile, a reader of this package (5.3); its own references are EXCEPTED"},
	{"scopedecide/plan/plan.go:writeExclusiveFile:os.OpenFile", 1, "EXCEPTED", "", ":263 creates N.regex (O_EXCL): a write"},

	{"scopedecide/main.go:main:os.NewFile", 1, "EXCEPTED", "", "not in the page's table (new in C4): descriptor 3, which the runner opens for shards and job alone, where each writes its one ref (section 9.2): a write, not a read"},
	{"scopedecide/main.go:main:fd3.Stat", 1, "EXCEPTED", "", "not in the page's table (new in C4): fstat of descriptor 3 before this program opens anything, so the ref is never written to a file the call opened: it reads no bytes, and can only refuse"},

	{"scopedecide/retain.go:retain:freshCapture", 1, "UNTABLED", "", "not in the page's table: a call of freshCapture, a reader of this package (5.3); its own references are EXCEPTED"},
	{"scopedecide/retain.go:retain:os.WriteFile", 4, "EXCEPTED", "", ":51 writes capture/scope: a write; :54 writes capture/scope-exit: a write; :77 writes .retain-list: a write; :107 writes .retained-complete: a write"},
	{"scopedecide/retain.go:retain:os.Rename", 1, "EXCEPTED", "", ":81 Rename (seam retain-list-lost): seam only"},
	{"scopedecide/retain.go:retain:plantListCut", 1, "UNTABLED", "", "not in the page's table: a call of plantListCut, a reader of this package (5.3); its own references are EXCEPTED"},
	{"scopedecide/retain.go:retain:copyPreserving", 1, "UNTABLED", "", "not in the page's table: a call of copyPreserving, a reader of this package (5.3); its own references are EXCEPTED"},
	{"scopedecide/retain.go:keptEvidence:readRegister", 1, "UNTABLED", "", "not in the page's table: a call of readRegister, a reader of this package (5.3), the register of jobs the capture is bound to; its own references are EXCEPTED"},
	{"scopedecide/retain.go:keptEvidence:evidenceThere", 1, "UNTABLED", "", "not in the page's table: a call of evidenceThere, a reader of this package (5.3), each name the capture keeps; its own reference is EXCEPTED"},
	{"scopedecide/retain.go:evidenceThere:os.Lstat", 1, "EXCEPTED", "", ":209 Lstat of each part of a name kept, without following a link: tests a name before the diagnostic copy; its result can only leave a missing name out or fail the run"},
	{"scopedecide/retain.go:readRegister:os.OpenFile", 1, "EXCEPTED", "", ":230 opens run_dir/.job-logs (non-blocking, no follow): the shell's register, which binds the diagnostic copy to the jobs started; its result can only fail the run"},
	{"scopedecide/retain.go:readRegister:reg.Stat", 1, "EXCEPTED", "", ":238 reg.Stat of the register: its type: as retain.go:230"},
	{"scopedecide/retain.go:readRegister:io.ReadAll", 1, "EXCEPTED", "", ":242 io.ReadAll of the register: as retain.go:230"},
	{"scopedecide/retain.go:freshCapture:io.ReadFull", 1, "EXCEPTED", "", ":118 io.ReadFull(rand.Reader): randomness, not a file"},
	{"scopedecide/retain.go:freshCapture:os.Mkdir", 1, "EXCEPTED", "", ":125 Mkdir of the capture: a write"},
	{"scopedecide/retain.go:plantListCut:os.WriteFile", 2, "EXCEPTED", "", ":147 WriteFile (seam): seam only; :149 WriteFile (seam): seam only"},
	{"scopedecide/retain.go:copyPreserving:os.MkdirAll", 1, "EXCEPTED", "", ":159 MkdirAll: a write"},
	{"scopedecide/retain.go:copyPreserving:os.OpenFile", 2, "EXCEPTED", "", ":162 opens a run_dir file to copy (non-blocking, no follow): diagnostic copy, streamed, never held whole; its result can only fail the run; :171 creates the copy (O_EXCL): a write"},
	{"scopedecide/retain.go:copyPreserving:in.Stat", 1, "EXCEPTED", "", ":167 in.Stat of the source: as retain.go:162"},
	{"scopedecide/retain.go:copyPreserving:io.Copy", 1, "EXCEPTED", "", ":175 io.Copy: as retain.go:162"},
	{"scopedecide/retain.go:copyPreserving:os.Chtimes", 1, "EXCEPTED", "", ":185 Chtimes: a write"},
	{"scopedecide/retain.go:copyPreserving:os.ReadFile", 1, "EXCEPTED", "", ":189 reads back the copy (seam retain-copy-fails-on): seam only: failOn is \"\" in a runner's build"},

	{"scopedecide/leftroots.go:clearLeft:unix.Open", 1, "EXCEPTED", "", ":238 unix.Open of TMPDIR: the parent folder"},
	{"scopedecide/leftroots.go:clearLeft:fstatat", 2, "UNTABLED", "", "not in the page's table (new for TEST.scope-start-clears-left-genesis): :252 and :273 calls of fstatat, a reader of this package (5.3): this run's folder by its name in the TMPDIR held, and each run folder's type and owner before it is opened; its own reference is EXCEPTED"},
	{"scopedecide/leftroots.go:clearLeft:names", 1, "UNTABLED", "", "not in the page's table (new for TEST.scope-start-clears-left-genesis): :260 a call of names, a reader of this package (5.3): the TMPDIR held, listed; its own references are EXCEPTED"},
	{"scopedecide/leftroots.go:clearLeft:openDir", 1, "UNTABLED", "", "not in the page's table (new for TEST.scope-start-clears-left-genesis): :278 a call of openDir, a reader of this package (5.3): a run folder of the caller's; its own reference is EXCEPTED"},
	{"scopedecide/leftroots.go:clearOne:fstat", 1, "UNTABLED", "", "not in the page's table (new for TEST.scope-start-clears-left-genesis): :302 a call of fstat, a reader of this package (5.3): the folder held, its identity and mode; its own reference is EXCEPTED"},
	{"scopedecide/leftroots.go:clearOne:fstatat", 1, "UNTABLED", "", "not in the page's table (new for TEST.scope-start-clears-left-genesis): :307 a call of fstatat, a reader of this package (5.3): whether a genesis folder is at its name; its own reference is EXCEPTED"},
	{"scopedecide/leftroots.go:clearOne:endedWhy", 1, "UNTABLED", "", "not in the page's table (new for TEST.scope-start-clears-left-genesis): :313 a call of endedWhy, a reader of this package (5.3); its own references are EXCEPTED"},
	{"scopedecide/leftroots.go:endedWhy:unix.Fstatat", 2, "EXCEPTED", "", ":334 and :357 unix.Fstatat of the marker below the folder held, without following a link: its type, owner, mode and size before the record is read through the opener (Record(RunRecord), :352), and its identity after; each can only keep the cache"},
	{"scopedecide/leftroots.go:readHostView:tmpdirFilesystem", 1, "UNTABLED", "", "not in the page's table (new for TEST.scope-start-clears-left-genesis): :69 a call of tmpdirFilesystem, a reader of this package (5.3); its own references are EXCEPTED"},
	{"scopedecide/leftroots.go:readHostView:readBootID", 1, "UNTABLED", "", "not in the page's table (new for TEST.scope-start-clears-left-genesis): :70 a call of readBootID, a reader of this package (5.3); its own references are EXCEPTED"},
	{"scopedecide/leftroots.go:readMachineID:readSmall", 1, "UNTABLED", "", "not in the page's table (new for TEST.scope-start-clears-left-genesis): :86 a call of readSmall, a reader of this package (5.3): /etc/machine-id; its own references are EXCEPTED"},
	{"scopedecide/leftroots.go:readSmall:os.Open", 1, "EXCEPTED", "", ":101 os.Open of a file of the host's (/etc/machine-id, the boot id): the host's identity, read whole up to 64 KiB; procfs gives the boot id's size as 0, and the opener reads exactly the size fstat gives, so it cannot read it; an identity that cannot be read names none, which keeps every cache"},
	{"scopedecide/leftroots.go:readSmall:io.ReadAll", 1, "EXCEPTED", "", ":106 io.ReadAll of that file: as leftroots.go:101"},
	{"scopedecide/leftroots.go:writeRecord:unix.Openat", 1, "EXCEPTED", "", ":206 unix.Openat the marker (O_CREAT, O_EXCL, no follow): a write"},
	{"scopedecide/leftroots.go:writeRecord:unix.Write", 1, "EXCEPTED", "", ":210 unix.Write the record into it: a write"},
	{"scopedecide/leftroots_linux.go:tmpdirFilesystem:unix.Fstatfs", 1, "EXCEPTED", "", ":41 unix.Fstatfs of the TMPDIR held: its filesystem type"},
	{"scopedecide/leftroots_linux.go:tmpdirFilesystem:unix.Fstat", 1, "EXCEPTED", "", ":52 unix.Fstat of the TMPDIR held: its device"},
	{"scopedecide/leftroots_linux.go:readBootID:unix.Statfs", 1, "EXCEPTED", "", ":76 unix.Statfs of /proc: whether it is a procfs"},
	{"scopedecide/leftroots_linux.go:readBootID:os.Open", 1, "EXCEPTED", "", ":88 os.Open of /proc/self/mountinfo: the mount table, read a line at a time (bootIDHolder); procfs gives its size as 0, so the opener cannot read it; a table that cannot be read names no boot, which keeps every cache"},
	{"scopedecide/leftroots_linux.go:readBootID:bootIDHolder", 1, "UNTABLED", "", "not in the page's table (new for TEST.scope-start-clears-left-genesis): :92 a call of bootIDHolder, a reader of this package (5.3); its own reference is EXCEPTED"},
	{"scopedecide/leftroots_linux.go:readBootID:readSmall", 1, "UNTABLED", "", "not in the page's table (new for TEST.scope-start-clears-left-genesis): :108 a call of readSmall, a reader of this package (5.3): the boot id; its own references are EXCEPTED"},
	{"scopedecide/leftroots_linux.go:bootIDHolder:bufio.NewScanner", 1, "EXCEPTED", "", ":136 bufio.NewScanner over the mount table: as leftroots_linux.go:88"},

	{"scopedecide/rundir.go:fstat:unix.Fstat", 1, "EXCEPTED", "", ":55 unix.Fstat of a held descriptor: identity of a folder held (run_dir, its parent, tmp)"},
	{"scopedecide/rundir.go:fstatat:unix.Fstatat", 1, "EXCEPTED", "", ":63 unix.Fstatat below a held descriptor: identity of a name below a folder held"},
	{"scopedecide/rundir.go:parentHolds:fstat", 1, "UNTABLED", "", "not in the page's table: a call of fstat, a reader of this package (5.3); its own references are EXCEPTED"},
	{"scopedecide/rundir.go:openDir:unix.Openat", 1, "EXCEPTED", "", ":88 unix.Openat of a folder: opens folders, not files"},
	{"scopedecide/rundir.go:names:openDir", 1, "UNTABLED", "", "not in the page's table: a call of openDir, a reader of this package (5.3); its own references are EXCEPTED"},
	{"scopedecide/rundir.go:names:os.NewFile", 1, "EXCEPTED", "", ":98 os.NewFile over a folder descriptor: folder listing"},
	{"scopedecide/rundir.go:names:f.Readdirnames", 1, "EXCEPTED", "", ":100 Readdirnames: folder listing"},
	{"scopedecide/rundir.go:mkrun:unix.Open", 1, "EXCEPTED", "", ":125 unix.Open of TMPDIR: the parent folder"},
	{"scopedecide/rundir.go:mkrun:io.ReadFull", 1, "EXCEPTED", "", ":138 io.ReadFull(rand.Reader): randomness, not a file"},
	{"scopedecide/rundir.go:mkrun:unix.Mkdirat", 2, "EXCEPTED", "", ":146 unix.Mkdirat run_dir: a write; :182 unix.Mkdirat tmp: a write"},
	{"scopedecide/rundir.go:mkrun:openDir", 1, "UNTABLED", "", "not in the page's table: a call of openDir, a reader of this package (5.3); its own references are EXCEPTED"},
	{"scopedecide/rundir.go:mkrun:fstat", 1, "UNTABLED", "", "not in the page's table: a call of fstat, a reader of this package (5.3); its own references are EXCEPTED"},
	{"scopedecide/rundir.go:mkrun:names", 1, "UNTABLED", "", "not in the page's table: a call of names, a reader of this package (5.3); its own references are EXCEPTED"},
	{"scopedecide/rundir.go:mkrun:writeRecord", 1, "UNTABLED", "", "not in the page's table (new for TEST.scope-start-clears-left-genesis): :187 a call of writeRecord, which makes the marker with the run's record; its own references are EXCEPTED"},
	{"scopedecide/rundir.go:mkrun:unix.Fchmodat", 1, "EXCEPTED", "", ":187 unix.Fchmodat: a write"},
	{"scopedecide/rundir.go:mkrun:unix.Unlinkat", 3, "EXCEPTED", "", ":197 unix.Unlinkat tmp: a removal; :199 unix.Unlinkat the marker: a removal; :203 unix.Unlinkat run_dir: a removal"},
	{"scopedecide/rundir.go:mkrun:fstatat", 1, "UNTABLED", "", "not in the page's table: a call of fstatat, a reader of this package (5.3); its own references are EXCEPTED"},
	{"scopedecide/rundir.go:openRun:unix.Open", 1, "EXCEPTED", "", ":231 unix.Open of run_dir's parent: a folder"},
	{"scopedecide/rundir.go:openRun:plantSwap", 1, "UNTABLED", "", "not in the page's table: a call of plantSwap, a reader of this package (5.3); its own references are EXCEPTED"},
	{"scopedecide/rundir.go:openRun:openDir", 1, "UNTABLED", "", "not in the page's table: a call of openDir, a reader of this package (5.3); its own references are EXCEPTED"},
	{"scopedecide/rundir.go:openRun:fstat", 1, "UNTABLED", "", "not in the page's table: a call of fstat, a reader of this package (5.3); its own references are EXCEPTED"},
	{"scopedecide/rundir.go:runDir.nameHolds:fstatat", 1, "UNTABLED", "", "not in the page's table: a call of fstatat, a reader of this package (5.3); its own references are EXCEPTED"},
	{"scopedecide/rundir.go:runDir.removeName:plantSwap", 1, "UNTABLED", "", "not in the page's table: a call of plantSwap, a reader of this package (5.3); its own references are EXCEPTED"},
	{"scopedecide/rundir.go:runDir.removeName:unix.Unlinkat", 1, "EXCEPTED", "", ":294 unix.Unlinkat run_dir: a removal"},
	{"scopedecide/rundir.go:runDir.removeOwn:os.OpenRoot", 1, "EXCEPTED", "", ":304 os.OpenRoot over the held run_dir: descriptor-held removal"},
	{"scopedecide/rundir.go:runDir.removeOwn:seamLog", 1, "UNTABLED", "", "not in the page's table: a call of seamLog, a reader of this package (5.3); its own references are EXCEPTED"},
	{"scopedecide/rundir.go:runDir.removeOwn:root.RemoveAll", 1, "EXCEPTED", "", ":310 root.RemoveAll: a removal"},
	{"scopedecide/rundir.go:runDir.markerHolds:fstatat", 1, "EXCEPTED", "", ":324 fstatat (wrapper call): the marker: a removal decision that can only keep (moved here from cleanup)"},
	{"scopedecide/rundir.go:runDir.dropGenesis:fstatat", 2, "UNTABLED", "", "not in the page's table: :338 and :351 calls of fstatat, a reader of this package (5.3), the genesis folder's name before and after its removal; its own references are EXCEPTED"},
	{"scopedecide/rundir.go:runDir.dropGenesis:runDir.removeOwn", 1, "UNTABLED", "", "not in the page's table: :348 a call of runDir.removeOwn, a reader of this package (5.3), the genesis folder through the os.Root over the run_dir held; its own references are EXCEPTED"},
	{"scopedecide/rundir.go:keepWithoutGenesis:openRun", 1, "UNTABLED", "", "not in the page's table: :372 a call of openRun, a reader of this package (5.3), run_dir held before its genesis folder goes on a keep decided before it was held; its own references are EXCEPTED"},
	{"scopedecide/rundir.go:runDir.jobLogs:unix.Openat", 1, "EXCEPTED", "", ":323 unix.Openat .job-logs (non-blocking, no follow): the shell's register; decides only keep or rmdir of empty folders, so it can only fail the run; read below the held run_dir, which a path opener cannot express (section 9.4)"},
	{"scopedecide/rundir.go:runDir.jobLogs:os.NewFile", 1, "EXCEPTED", "", ":330 os.NewFile over that descriptor: as rundir.go:323"},
	{"scopedecide/rundir.go:runDir.jobLogs:fstat", 1, "EXCEPTED", "", ":332 fstat (wrapper call): the register's type: as rundir.go:323"},
	{"scopedecide/rundir.go:runDir.jobLogs:io.ReadAll", 1, "EXCEPTED", "", ":335 io.ReadAll of the register: as rundir.go:323"},
	{"scopedecide/rundir.go:cleanup:cleanupEarly", 1, "UNTABLED", "", "not in the page's table: a call of cleanupEarly, a reader of this package (5.3); its own references are EXCEPTED"},
	{"scopedecide/rundir.go:cleanup:openRun", 1, "UNTABLED", "", "not in the page's table: a call of openRun, a reader of this package (5.3); its own references are EXCEPTED"},
	{"scopedecide/rundir.go:cleanup:openDir", 1, "UNTABLED", "", "not in the page's table: a call of openDir, a reader of this package (5.3); its own references are EXCEPTED"},
	{"scopedecide/rundir.go:cleanup:names", 2, "UNTABLED", "", "not in the page's table: a call of names, a reader of this package (5.3); its own references are EXCEPTED"},
	{"scopedecide/rundir.go:cleanup:runDir.jobLogs", 1, "UNTABLED", "", "not in the page's table: a call of runDir.jobLogs, a reader of this package (5.3); its own references are EXCEPTED"},
	{"scopedecide/rundir.go:cleanup:seamLog", 2, "UNTABLED", "", "not in the page's table: a call of seamLog, a reader of this package (5.3); its own references are EXCEPTED"},
	{"scopedecide/rundir.go:cleanup:unix.Unlinkat", 2, "EXCEPTED", "", ":452 unix.Unlinkat job.N: a removal; :459 unix.Unlinkat tmp: a removal"},
	{"scopedecide/rundir.go:cleanup:runDir.removeOwn", 1, "UNTABLED", "", "not in the page's table: a call of runDir.removeOwn, a reader of this package (5.3); its own references are EXCEPTED"},
	{"scopedecide/rundir.go:cleanup:runDir.removeName", 1, "UNTABLED", "", "not in the page's table: a call of runDir.removeName, a reader of this package (5.3); its own references are EXCEPTED"},
	{"scopedecide/rundir.go:cleanupEarly:openRun", 1, "UNTABLED", "", "not in the page's table: a call of openRun, a reader of this package (5.3); its own references are EXCEPTED"},
	{"scopedecide/rundir.go:cleanupEarly:names", 1, "UNTABLED", "", "not in the page's table: a call of names, a reader of this package (5.3); its own references are EXCEPTED"},
	{"scopedecide/rundir.go:cleanupEarly:seamLog", 2, "UNTABLED", "", "not in the page's table: a call of seamLog, a reader of this package (5.3); its own references are EXCEPTED"},
	{"scopedecide/rundir.go:cleanupEarly:unix.Unlinkat", 2, "EXCEPTED", "", ":514 unix.Unlinkat tmp: a removal; :524 unix.Unlinkat an entry: a removal"},
	{"scopedecide/rundir.go:cleanupEarly:runDir.removeName", 1, "UNTABLED", "", "not in the page's table: a call of runDir.removeName, a reader of this package (5.3); its own references are EXCEPTED"},

	{"scopedecide/seams_on.go:seamLog:os.OpenFile", 1, "EXCEPTED", "", ":49 OpenFile of the seam log: seam build only (tag scopedecideseams)"},
	{"scopedecide/seams_on.go:plantSwap:unix.Renameat", 1, "EXCEPTED", "", ":61 unix.Renameat: seam build only"},
	{"scopedecide/seams_on.go:plantSwap:unix.Mkdirat", 1, "EXCEPTED", "", ":67 unix.Mkdirat: seam build only"},
	{"scopedecide/seams_on.go:plantSwap:unix.Openat", 1, "EXCEPTED", "", ":71 unix.Openat (O_CREAT): seam build only"},
	{"scopedecide/seams_on.go:plantSwap:unix.Write", 1, "EXCEPTED", "", ":72 unix.Write: seam build only"},

	{"scopedecide/selftest.go:selfFixtures.write:os.WriteFile", 1, "EXCEPTED", "", ":108 WriteFile of a fixture: a write"},
	{"scopedecide/selftest.go:selfChecks:selfFixtures.refusalChecks", 1, "UNTABLED", "", "not in the page's table: a call of selfFixtures.refusalChecks, a reader of this package (5.3); its own references are EXCEPTED"},
	{"scopedecide/selftest.go:selfFixtures.dealtChecks:selfFixtures.write", 1, "UNTABLED", "", "not in the page's table: a call of selfFixtures.write, a reader of this package (5.3); its own references are EXCEPTED"},
	{"scopedecide/selftest.go:selfFixtures.refusalChecks:os.Mkdir", 1, "EXCEPTED", "", ":187 Mkdir of plan-held: a write"},
	{"scopedecide/selftest.go:selfFixtures.refusalChecks:os.WriteFile", 1, "EXCEPTED", "", ":194 WriteFile of the planted shard: a write"},
	{"scopedecide/selftest.go:selfFixtures.executionChecks:selfFixtures.write", 2, "UNTABLED", "", "not in the page's table: a call of selfFixtures.write, a reader of this package (5.3); its own references are EXCEPTED"},
	{"scopedecide/selftest.go:selfFixtures.weightChecks:selfFixtures.write", 3, "UNTABLED", "", "not in the page's table: a call of selfFixtures.write, a reader of this package (5.3); its own references are EXCEPTED"},
	{"scopedecide/selftest.go:selfFixtures.browserWeightChecks:selfFixtures.write", 5, "UNTABLED", "", "not in the page's table: a call of selfFixtures.write, a reader of this package (5.3); its own references are EXCEPTED"},
	{"scopedecide/selftest.go:selfFixtures.engineChecks:selfFixtures.write", 1, "UNTABLED", "", "not in the page's table: a call of selfFixtures.write, a reader of this package (5.3); its own references are EXCEPTED"},

	{"skipreport/main.go:results.read:bufio.NewScanner", 1, "EXCEPTED", "", ":155 bufio.NewScanner over a reader (:158 since C5): bufio over bytes in memory: since C5 read() is given only a bytes.Reader of bytes a reader returned, on unix the opener's copy (held_unix.go: -logs, each entry, each LOG@SHA256), off unix readUnheldOffUnix (-logs and its entries) [C5 (changed, stays excepted)]"},
	{"skipreport/main.go:main:results.read", 2, "UNTABLED", "", "not in the page's table: a call of results.read, a reader of this package (5.3); its own references are EXCEPTED"},

	{"skipreport/unheld_other.go:readUnheldOffUnix:os.Stat", 1, "EXCEPTED", "", "not in the page's table: :28 Stat of a file named off unix (//go:build !unix): read on the Windows guest by the native suite"},
	{"skipreport/unheld_other.go:readUnheldOffUnix:os.ReadFile", 1, "EXCEPTED", "", "not in the page's table: :35 os.ReadFile of that file off unix: read on the Windows guest by the native suite"},
	{"skipreport/unheld_other.go:readLogs:readUnheldOffUnix", 1, "EXCEPTED", "", "not in the page's table: :45 a call of readUnheldOffUnix (5.3), -logs off unix, its bytes then held to the ref's digest: read on the Windows guest by the native suite"},
	{"skipreport/unheld_other.go:readLogEntry:readUnheldOffUnix", 1, "EXCEPTED", "", "not in the page's table: :66 a call of readUnheldOffUnix (5.3), a log entry off unix, its bytes then held to the entry's digest: read on the Windows guest by the native suite"},
	{"skipreport/unheld_other.go:readCritical:readUnheldOffUnix", 1, "EXCEPTED", "", "not in the page's table: :78 a call of readUnheldOffUnix (5.3), the release-critical list off unix: read on the Windows guest by the native suite"},
}
