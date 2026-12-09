package test

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

const gateDefaultParentOnPurpose = "THE GATE'S DEFAULT PARENT, ON PURPOSE"

func gateCommand(t testing.TB, ctx context.Context, dir, parent string, env []string, prefix ...string) *exec.Cmd {
	t.Helper()
	if parent == "" {
		t.Fatal("gateCommand: no parent for the gate's temporary root")
		return nil
	}
	args := append(append([]string{}, prefix...), "sh", "test/gate.sh")
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir = dir

	cmd.Env = append(append([]string{}, env...), "AII_GATE_TMP_PARENT="+parent)
	return cmd
}

func gateCommandDefaultParent(t testing.TB, ctx context.Context, dir string, env []string) *exec.Cmd {
	t.Helper()
	for _, kv := range env {
		if strings.HasPrefix(kv, "AII_GATE_TMP_PARENT=") {
			t.Fatal("gateCommandDefaultParent: env names a parent (" + kv + "), so the gate's default is not the one started")
			return nil
		}
	}
	cmd := exec.CommandContext(ctx, "sh", "test/gate.sh")
	cmd.Dir = dir
	cmd.Env = append([]string{}, env...)
	return cmd
}

func TestEveryGateATestStartsNamesAParentOfItsOwn(t *testing.T) {
	files, err := filepath.Glob("*_test.go")
	if err != nil {
		t.Fatal(err)
	}
	srcs := map[string][]byte{}
	for _, name := range files {
		if srcs[name], err = os.ReadFile(name); err != nil {
			t.Fatal(err)
		}
	}
	unbound, starts, err := unboundGates(srcs)
	if err != nil {
		t.Fatal(err)
	}
	if starts == 0 {
		t.Fatal("no test of this package starts test/gate.sh, so this check reads nothing")
	}
	if len(unbound) > 0 {
		t.Fatalf("the check names %d places among the %d gate launches of this package's tests where a launch can go without a parent of its own, so a root of theirs can be kept in /var/tmp: %s", len(unbound), starts, strings.Join(unbound, " "))
	}
}

func TestTheGateParentCheckSeesEachLaunch(t *testing.T) {
	const direct = `package test

import (
	"context"
	"os/exec"
)

func gateCommand(ctx context.Context) *exec.Cmd {
	return exec.CommandContext(ctx, "sh", "test/gate.sh")
}

func f() {
	cmd := exec.Command("sh", "test/gate.sh")
	_ = cmd
}
`
	const after = `package test

import (
	"context"
	"os"
	"testing"
)

func f(t *testing.T, ctx context.Context, dir, p string) {
	cmd := gateCommand(t, ctx, dir, p, nil)
	cmd.Env = os.Environ()
	_ = cmd.Run()
}
`
	const alias = `package test

import (
	"context"
	"os"
	"testing"
)

func f(t *testing.T, ctx context.Context, dir, p string) {
	cmd := gateCommand(t, ctx, dir, p, nil)
	c2 := cmd
	c2.Env = os.Environ()
	_ = c2.Run()
}
`
	const closure = `package test

import (
	"context"
	"os"
	"os/exec"
	"testing"
)

func f(t *testing.T, ctx context.Context, dir, p string) {
	cmd := gateCommand(t, ctx, dir, p, nil)
	func() {
		cmd.Env = os.Environ()
	}()
	func() {
		cmd := exec.Command("git", "status")
		cmd.Env = os.Environ()
		_ = cmd.Run()
	}()
	_ = cmd.Run()
}
`
	const shadowOuter = `package test

import (
	"context"
	"os"
	"os/exec"
	"testing"
)

func f(t *testing.T, ctx context.Context, dir, p string) {
	cmd := gateCommand(t, ctx, dir, p, nil)
	func() {
		if dir != "" {
			cmd := exec.Command("git")
			cmd.Env = os.Environ()
			_ = cmd.Run()
		}
		cmd.Env = os.Environ()
	}()
	_ = cmd.Run()
}
`
	const shadowInner = `package test

import (
	"context"
	"os"
	"os/exec"
	"testing"
)

func f(t *testing.T, ctx context.Context, dir, p string) {
	cmd := gateCommand(t, ctx, dir, p, nil)
	func() {
		if dir != "" {
			cmd := exec.Command("git")
			cmd.Env = os.Environ()
			_ = cmd.Run()
		}
	}()
	_ = cmd.Run()
}
`
	const twoDefaults = `package test

import (
	"context"
	"testing"
)

func f(t *testing.T, dir string) {
	// ` + gateDefaultParentOnPurpose + `: the test of the default.
	cmd := gateCommandDefaultParent(t, context.Background(), dir, nil)
	other := gateCommandDefaultParent(t, context.Background(), dir, nil)
	_, _ = cmd.Run(), other.Run()
}
`
	const unsaidDefault = `package test

import (
	"context"
	"testing"
)

func f(t *testing.T, dir string) {
	// The gate's own default, not said in the words of the exception.
	cmd := gateCommandDefaultParent(t, context.Background(), dir, nil)
	_ = cmd.Run()
}
`
	for _, c := range []struct {
		name, src string
		want      string
		launches  int
	}{
		{"direct.go", direct, "direct.go:13", 1},
		{"after.go", after, "after.go:11", 1},
		{"alias.go", alias, "alias.go:12", 1},
		{"closure.go", closure, "closure.go:13", 1},
		{"shadow_outer.go", shadowOuter, "shadow_outer.go:18", 1},
		{"shadow_inner.go", shadowInner, "", 1},
		{"default.go", twoDefaults, "default.go:11", 2},
		{"default2.go", unsaidDefault, "default2.go:10", 1},
	} {
		got, starts, err := unboundGates(map[string][]byte{c.name: []byte(c.src)})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Join(got, " ") != c.want || starts != c.launches {
			t.Errorf("over %s the check names [%s] of its %d launches, want [%s] of %d", c.name, strings.Join(got, " "), starts, c.want, c.launches)
		}
	}
}

type fatalTB struct {
	testing.TB
	said string
}

func (f *fatalTB) Helper() {}

func (f *fatalTB) Fatal(args ...any) {
	f.said = fmt.Sprint(args...)
	panic(f)
}

func TestTheGateConstructorRefusesAnEmptyParent(t *testing.T) {
	fb := &fatalTB{TB: t}
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		gateCommand(fb, context.Background(), ".", "", nil)
	}()
	if recovered != fb {
		t.Fatalf("gateCommand given no parent did not stop the test (recovered %v)", recovered)
	}
	if !strings.Contains(fb.said, "no parent") {
		t.Errorf("gateCommand's refusal of an empty parent does not say there is no parent: %q", fb.said)
	}
	cmd := gateCommand(t, context.Background(), ".", "/p", []string{"AII_GATE_TMP_PARENT=/x", "A=1"})
	if n := len(cmd.Env); n == 0 || cmd.Env[n-1] != "AII_GATE_TMP_PARENT=/p" {
		t.Errorf("gateCommand's environment does not end with the parent it was given: %q", cmd.Env)
	}
	if n := len(cmd.Args); n < 2 || cmd.Args[n-2] != "sh" || cmd.Args[n-1] != "test/gate.sh" {
		t.Errorf("gateCommand's arguments do not end with sh test/gate.sh: %q", cmd.Args)
	}
}

var gateConstructors = map[string]bool{"gateCommand": true, "gateCommandDefaultParent": true}

func unboundGates(srcs map[string][]byte) ([]string, int, error) {
	names := make([]string, 0, len(srcs))
	for name := range srcs {
		names = append(names, name)
	}
	sort.Strings(names)
	fset := token.NewFileSet()
	var problems []token.Position
	launches := 0
	type defaultCall struct {
		at     token.Position
		saysSo bool
	}
	var defaults []defaultCall
	for _, name := range names {
		src := srcs[name]

		f, err := parser.ParseFile(fset, name, src, parser.ParseComments)
		if err != nil {
			return nil, 0, fmt.Errorf("%s does not parse: %v", name, err)
		}
		lines := strings.Split(string(src), "\n")

		var stack []ast.Node
		ast.Inspect(f, func(n ast.Node) bool {
			if n == nil {
				stack = stack[:len(stack)-1]
				return true
			}
			if fd, ok := n.(*ast.FuncDecl); ok && fd.Recv == nil && gateConstructors[fd.Name.Name] {
				return false
			}
			stack = append(stack, n)
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			switch constructorCalled(call) {
			case "gateCommand":
				launches++
			case "gateCommandDefaultParent":
				launches++
				var stmt ast.Node = call
				for i := len(stack) - 1; i >= 0; i-- {
					if s, ok := stack[i].(ast.Stmt); ok {
						stmt = s
						break
					}
				}
				defaults = append(defaults, defaultCall{fset.Position(call.Pos()), onPurpose(lines, fset.Position(stmt.Pos()).Line)})
			default:
				if startsTheGate(call) {
					launches++
					problems = append(problems, fset.Position(call.Pos()))
				}
			}
			return true
		})
		constructedEnvs(fset, f, &problems)
	}
	for i, d := range defaults {
		if i > 0 || !d.saysSo {
			problems = append(problems, d.at)
		}
	}
	sort.Slice(problems, func(i, j int) bool {
		if problems[i].Filename != problems[j].Filename {
			return problems[i].Filename < problems[j].Filename
		}
		return problems[i].Line < problems[j].Line
	})
	named := make([]string, 0, len(problems))
	for _, p := range problems {
		named = append(named, fmt.Sprintf("%s:%d", p.Filename, p.Line))
	}
	return named, launches, nil
}

func constructedEnvs(fset *token.FileSet, f *ast.File, problems *[]token.Position) {
	type assigned struct {
		//lint:ignore SA1019 the parser's resolution of identifiers is exact for the local variables this check binds, commands and their aliases, which is all it reads; the ambiguity the deprecation names is a composite literal's keys, which it never reads.
		obj   *ast.Object
		value ast.Expr
	}
	var pairs []assigned
	var lefts []ast.Expr
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.AssignStmt:
			if len(x.Lhs) == len(x.Rhs) {
				for i, l := range x.Lhs {
					if id, ok := ast.Unparen(l).(*ast.Ident); ok && id.Obj != nil {
						pairs = append(pairs, assigned{id.Obj, x.Rhs[i]})
					}
				}
			}
			lefts = append(lefts, x.Lhs...)
		case *ast.ValueSpec:
			if len(x.Names) == len(x.Values) {
				for i, id := range x.Names {
					if id.Obj != nil {
						pairs = append(pairs, assigned{id.Obj, x.Values[i]})
					}
				}
			}
		case *ast.RangeStmt:
			if x.Tok == token.ASSIGN {
				for _, e := range []ast.Expr{x.Key, x.Value} {
					if e != nil {
						lefts = append(lefts, e)
					}
				}
			}
		}
		return true
	})

	//lint:ignore SA1019 the parser's resolution of identifiers is exact for the local variables this check binds, commands and their aliases, which is all it reads; the ambiguity the deprecation names is a composite literal's keys, which it never reads.
	bound := map[*ast.Object]bool{}
	boundName := func(e ast.Expr) bool {
		id, ok := ast.Unparen(e).(*ast.Ident)
		return ok && id.Obj != nil && bound[id.Obj]
	}
	for changed := true; changed; {
		changed = false
		for _, p := range pairs {
			if !bound[p.obj] && (constructorCalled(p.value) != "" || boundName(p.value)) {
				bound[p.obj] = true
				changed = true
			}
		}
	}
	for _, l := range lefts {
		e := ast.Unparen(l)
		for {
			ix, ok := e.(*ast.IndexExpr)
			if !ok {
				break
			}
			e = ast.Unparen(ix.X)
		}
		sel, ok := e.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Env" {
			continue
		}
		if boundName(sel.X) || constructorCalled(sel.X) != "" {
			*problems = append(*problems, fset.Position(l.Pos()))
		}
	}
}

func constructorCalled(e ast.Expr) string {
	call, ok := ast.Unparen(e).(*ast.CallExpr)
	if !ok {
		return ""
	}
	if id, ok := ast.Unparen(call.Fun).(*ast.Ident); ok && gateConstructors[id.Name] {
		return id.Name
	}
	return ""
}

func onPurpose(lines []string, line int) bool {
	for i := line - 2; i >= 0; i-- {
		l := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(l, "//") {
			return false
		}
		if strings.Contains(l, gateDefaultParentOnPurpose) {
			return true
		}
	}
	return false
}

func gateTmpParent(t *testing.T) string {
	t.Helper()
	return t.TempDir()
}

func startsTheGate(call *ast.CallExpr) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	if x, ok := sel.X.(*ast.Ident); !ok || x.Name != "exec" || (sel.Sel.Name != "Command" && sel.Sel.Name != "CommandContext") {
		return false
	}
	for _, a := range call.Args {
		if lit, ok := a.(*ast.BasicLit); ok && lit.Kind == token.STRING && strings.HasSuffix(strings.Trim(lit.Value, "`\""), "gate.sh") {
			return true
		}
	}
	return false
}
