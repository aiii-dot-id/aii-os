package tools

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
)

// THE LIST OF WHAT MAY SPEAK IN THE HOST'S NAME IS CLOSED (D440.5).
// Result.HostSaid makes the registry say a plugin tool's error as the
// host's (HostSaysPrefix) instead of framing it as the plugin's. Only two
// constructors may set it — SafeStopped and SafeSuspendedRefusal, each
// building its sentence from the host's own constants and SAFE's
// host-owned reason — so every non-test Go file under internal/ is read
// here, and every place that sets the field to anything but false, in a
// composite literal or an assignment, is named by the function it is in.
// The set of those functions must be exactly the two.
func TestOnlySAFEsTwoSentencesAreMarkedTheHosts(t *testing.T) {
	allowed := []string{"tools.SafeStopped", "tools.SafeSuspendedRefusal"}
	root := ".." // internal/
	fset := token.NewFileSet()
	setters := map[string][]string{}
	files := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		files++
		rel, _ := filepath.Rel(root, filepath.Dir(path))
		pkg := filepath.ToSlash(rel)
		for _, decl := range f.Decls {
			owner := pkg + ".<package scope>"
			if fd, ok := decl.(*ast.FuncDecl); ok {
				owner = pkg + "." + funcName(fd)
			}
			ast.Inspect(decl, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.KeyValueExpr:
					if k, ok := n.Key.(*ast.Ident); ok && k.Name == "HostSaid" && !isFalse(n.Value) {
						setters[owner] = append(setters[owner], fset.Position(n.Pos()).String())
					}
				case *ast.AssignStmt:
					for i, lhs := range n.Lhs {
						sel, ok := lhs.(*ast.SelectorExpr)
						if !ok || sel.Sel.Name != "HostSaid" {
							continue
						}
						if len(n.Rhs) == len(n.Lhs) && isFalse(n.Rhs[i]) && n.Tok == token.ASSIGN {
							continue
						}
						setters[owner] = append(setters[owner], fset.Position(n.Pos()).String())
					}
				case *ast.CompositeLit:
					// An unkeyed Result literal could set it by position, where
					// no field name says so: none is allowed to.
					if isResultType(n.Type, pkg) && len(n.Elts) > 0 {
						if _, keyed := n.Elts[0].(*ast.KeyValueExpr); !keyed {
							setters[owner] = append(setters[owner], fset.Position(n.Pos()).String()+" (an unkeyed Result literal)")
						}
					}
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if files < 100 {
		t.Fatalf("rig: only %d Go files read under internal/", files)
	}
	var got []string
	for owner := range setters {
		got = append(got, owner)
	}
	sort.Strings(got)
	if !slices.Equal(got, allowed) {
		var where []string
		for _, owner := range got {
			where = append(where, owner+": "+strings.Join(setters[owner], ", "))
		}
		t.Fatalf("Result.HostSaid is set by %v, and must be set by exactly %v:\n%s", got, allowed, strings.Join(where, "\n"))
	}
}

func funcName(fd *ast.FuncDecl) string {
	if fd.Recv == nil || len(fd.Recv.List) == 0 {
		return fd.Name.Name
	}
	recv := fd.Recv.List[0].Type
	if star, ok := recv.(*ast.StarExpr); ok {
		recv = star.X
	}
	if idx, ok := recv.(*ast.IndexExpr); ok {
		recv = idx.X
	}
	if id, ok := recv.(*ast.Ident); ok {
		return id.Name + "." + fd.Name.Name
	}
	return "?." + fd.Name.Name
}

func isFalse(e ast.Expr) bool {
	id, ok := e.(*ast.Ident)
	return ok && id.Name == "false"
}

// isResultType reports tools.Result: by its bare name inside package tools,
// and qualified elsewhere.
func isResultType(e ast.Expr, pkg string) bool {
	switch t := e.(type) {
	case *ast.Ident:
		return pkg == "tools" && t.Name == "Result"
	case *ast.SelectorExpr:
		x, ok := t.X.(*ast.Ident)
		return ok && x.Name == "tools" && t.Sel.Name == "Result"
	}
	return false
}
