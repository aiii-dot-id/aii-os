//go:build unix

package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func answerFuncs(files map[string]*ast.File) map[string][]string {
	funcs := map[string][]string{}
	for _, f := range files {
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Recv != nil {
				continue
			}
			var names []string
			for _, p := range fd.Type.Params.List {
				if len(p.Names) == 0 {
					names = append(names, "")
				}
				for _, n := range p.Names {
					names = append(names, n.Name)
				}
			}
			funcs[fd.Name.Name] = names
		}
	}
	return funcs
}

func isWriter(e ast.Expr) bool {
	s, ok := e.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	x, ok := s.X.(*ast.Ident)
	return ok && x.Name == "io" && s.Sel.Name == "Writer"
}

func answerViolations(fset *token.FileSet, files map[string]*ast.File, funcs map[string][]string) []string {
	var bad []string
	report := func(n ast.Node, why string) {
		p := fset.Position(n.Pos())
		bad = append(bad, filepath.Base(p.Filename)+":"+strconv.Itoa(p.Line)+": "+why)
	}
	checkParams := func(ft *ast.FuncType) {
		for _, p := range ft.Params.List {
			if !isWriter(p.Type) {
				continue
			}
			if len(p.Names) == 0 {
				report(p, "an io.Writer parameter with no name")
			}
			for _, n := range p.Names {
				if n.Name != "stdout" && n.Name != "stderr" {
					report(n, "an io.Writer parameter named "+n.Name)
				}
			}
		}
	}
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		f := files[name]
		base := filepath.Base(name)
		for _, imp := range f.Imports {

			path, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				report(imp, "an import path that does not decode: "+imp.Path.Value)
				continue
			}
			if path == "fmt" && imp.Name != nil && imp.Name.Name != "fmt" {
				report(imp, "fmt imported under the name "+imp.Name.Name)
			}
		}
		var stack []ast.Node
		inAnswer := false
		ast.Inspect(f, func(n ast.Node) bool {
			if n == nil {
				if top := stack[len(stack)-1]; top != nil {
					if fd, ok := top.(*ast.FuncDecl); ok && fd.Name.Name == "answer" && fd.Recv == nil {
						inAnswer = false
					}
				}
				stack = stack[:len(stack)-1]
				return true
			}
			var parent ast.Node
			if len(stack) > 0 {
				parent = stack[len(stack)-1]
			}
			stack = append(stack, n)
			switch x := n.(type) {
			case *ast.FuncDecl:
				checkParams(x.Type)
				if x.Name.Name == "answer" && x.Recv == nil {
					inAnswer = true
				}
			case *ast.FuncLit:
				checkParams(x.Type)
			case *ast.CallExpr:
				switch fun := x.Fun.(type) {
				case *ast.SelectorExpr:
					if id, ok := fun.X.(*ast.Ident); ok && id.Name == "fmt" && (fun.Sel.Name == "Print" || fun.Sel.Name == "Printf" || fun.Sel.Name == "Println") {
						report(x, "fmt."+fun.Sel.Name+" prints to the implicit standard output")
					}
				case *ast.Ident:
					if _, declared := funcs[fun.Name]; !declared && (fun.Name == "print" || fun.Name == "println") {
						report(x, "the builtin "+fun.Name+" prints to the implicit standard output")
					}
				}
			case *ast.SelectorExpr:
				if id, ok := x.X.(*ast.Ident); ok && id.Name == "fmt" && (x.Sel.Name == "Print" || x.Sel.Name == "Printf" || x.Sel.Name == "Println") {
					if call, ok := parent.(*ast.CallExpr); !ok || call.Fun != ast.Expr(x) {
						report(x, "fmt."+x.Sel.Name+" mentioned other than as a direct call")
					}
				}
				if id, ok := x.X.(*ast.Ident); ok && id.Name == "os" && x.Sel.Name == "Stdout" {
					call, ok := parent.(*ast.CallExpr)
					fun, isIdent := (*ast.Ident)(nil), false
					if ok {
						fun, isIdent = call.Fun.(*ast.Ident)
					}
					if !(base == "main.go" && isIdent && fun.Name == "call") {
						report(x, "os.Stdout outside main's call of the dispatch")
					}
				}
			case *ast.Ident:
				if x.Name != "stdout" && x.Name != "refOut" {
					return true
				}
				if inAnswer {
					return true
				}
				switch p := parent.(type) {
				case *ast.Field:
					return true
				case *ast.ValueSpec:
					if base == "main.go" && x.Name == "refOut" {
						return true
					}
				case *ast.AssignStmt:
					if base == "main.go" && x.Name == "refOut" && slices.Contains(p.Lhs, ast.Expr(x)) {
						return true
					}
				case *ast.CallExpr:
					if i := slices.Index(p.Args, ast.Expr(x)); i >= 0 {
						if fun, ok := p.Fun.(*ast.Ident); ok {
							if params, ok := funcs[fun.Name]; ok && i < len(params) && params[i] == "stdout" {
								return true
							}
							report(x, x.Name+" passed to "+fun.Name+", not to a parameter named stdout")
							return true
						}
						report(x, x.Name+" passed to a function of another package")
						return true
					}
				}
				report(x, x.Name+" used other than as an argument for a parameter named stdout")
			}
			return true
		})
	}
	return bad
}

func TestEveryAnswerGoesThroughAnswer(t *testing.T) {
	paths, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	files := map[string]*ast.File{}
	for _, p := range paths {
		if strings.HasSuffix(p, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, p, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		files[p] = f
	}
	if len(files) < 8 {
		t.Fatalf("read %d files of the package, which has more", len(files))
	}
	answers := 0
	for _, f := range files {
		for _, d := range f.Decls {
			if fd, ok := d.(*ast.FuncDecl); ok && fd.Recv == nil && fd.Name.Name == "answer" {
				answers++
			}
		}
	}
	if answers != 1 {
		t.Fatalf("the package declares %d functions named answer, not one", answers)
	}
	if bad := answerViolations(fset, files, answerFuncs(files)); len(bad) > 0 {
		t.Fatalf("answers that do not go through answer:\n%s", strings.Join(bad, "\n"))
	}
}

func TestTheAnswerGuardRefusesWhatItIsFor(t *testing.T) {
	const head = "package main\n\nimport (\n\t\"fmt\"\n\t\"io\"\n\t\"os\"\n)\n\nvar _, _, _ = fmt.Sprint, io.EOF, os.Args\n\n" +
		"func answer(stdout io.Writer, what, text string, stderr io.Writer) int { io.WriteString(stdout, text); return 0 }\n\n" +
		"func say(stderr io.Writer, format string, a ...any) {}\n\n" +
		"func helper(stdout, stderr io.Writer) int { return answer(stdout, \"x\", \"y\\n\", stderr) }\n\n"
	for _, c := range []struct {
		name, body, want string
	}{
		{"clean", "func a(args []string, stdout, stderr io.Writer) int { return helper(stdout, stderr) }\n", ""},
		{"a print of its own", "func a(args []string, stdout, stderr io.Writer) int { fmt.Fprintln(stdout, \"x\"); return 0 }\n", "stdout passed to a function of another package"},
		{"a method of stdout", "func a(args []string, stdout, stderr io.Writer) int { stdout.Write(nil); return 0 }\n", "stdout used other than"},
		{"stdout kept under another name", "func a(args []string, stdout, stderr io.Writer) int { w := stdout; _ = w; return 0 }\n", "stdout used other than"},
		{"stdout handed in stderr's place", "func a(args []string, stdout, stderr io.Writer) int { say(stdout, \"x\"); return 0 }\n", "stdout passed to say"},
		{"os.Stdout", "func a() { os.Stdout.Write(nil) }\n", "os.Stdout outside"},
		{"a writer under another name", "func a(w io.Writer) {}\n", "an io.Writer parameter named w"},
		{"a closure's writer", "func a() { _ = func(out io.Writer) {} }\n", "an io.Writer parameter named out"},
		{"refOut written", "func a() { refOut.Write(nil) }\n", "refOut used other than"},
		{"fmt.Println", "func a() { fmt.Println(\"x\") }\n", "fmt.Println prints to the implicit standard output"},
		{"fmt.Printf", "func a() { fmt.Printf(\"%s\\n\", \"x\") }\n", "fmt.Printf prints to the implicit standard output"},
		{"fmt.Print", "func a() { fmt.Print(\"x\") }\n", "fmt.Print prints to the implicit standard output"},
		{"the builtin println", "func a() { println(\"x\") }\n", "the builtin println prints"},
		{"the builtin print", "func a() { print(\"x\") }\n", "the builtin print prints"},
		{"fmt under another name", "package main\n\nimport f \"fmt\"\n\nfunc a() { f.Println(\"x\") }\n", "fmt imported under the name f"},
		{"fmt under another name by a raw string", "package main\n\nimport f `fmt`\n\nfunc a() { f.Println(\"x\") }\n", "fmt imported under the name f"},
		{"fmt.Println kept as a value", "func a() { p := fmt.Println; p(\"x\") }\n", "fmt.Println mentioned other than as a direct call"},
		{"a function of the package named println", "func println(s string) {}\n\nfunc a() { println(\"x\") }\n", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			fset := token.NewFileSet()

			src := head + c.body
			if strings.HasPrefix(c.body, "package ") {
				src = c.body
			}
			f, err := parser.ParseFile(fset, "planted.go", src, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			files := map[string]*ast.File{"planted.go": f}
			bad := answerViolations(fset, files, answerFuncs(files))
			if c.want == "" {
				if len(bad) > 0 {
					t.Fatalf("a clean source was refused: %q", bad)
				}
				return
			}
			if len(bad) == 0 || !strings.Contains(strings.Join(bad, "\n"), c.want) {
				t.Fatalf("planted %s: got %q, want a refusal saying %q", c.name, bad, c.want)
			}
		})
	}
}
