package test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"testing"
)

// NOTHING IS SIGNED WITHOUT THE SCREEN. The
// ledger's own writers, (*ledger.Ledger).Append and AppendPrepared, sign whatever they are given;
// the secret screen runs in the door (internal/app/adapters.go, admit), which prepares the payload
// through PreparePayloadScreened. So outside the ledger package itself, the one place that may
// reach either writer is admit, and the one that may reach Append is the birth
// (internal/genesis/genesis.go, Birth), which has no door yet to pass. A reach is any selection of
// the method, a call or a method value, through any embedding or name: the guard type-checks every
// package of the module from source against its dependencies' export data, so a writer promoted
// through a struct that embeds the ledger is found as surely as a direct call.
// Test files are not read: a test's ledger is its own.
// COVERAGE LIMIT, NAMED: the packages and files this host's platform builds. The birth's own call
// of the screen is a separate leg, and this guard gains that half with it.
var ledgerWriterSites = map[string]string{
	"internal/app/adapters.go:admit":    "the door: the payload is prepared through the screen",
	"internal/genesis/genesis.go:Birth": "the birth, before any door exists",
}

// guard:tree
func TestNothingReachesTheLedgersWritersButTheDoor(t *testing.T) {
	root := repoRoot(t)
	for _, s := range ledgerWriterReaches(t, root) {
		if _, ok := ledgerWriterSites[s.site]; !ok {
			t.Errorf("%s reaches (*ledger.Ledger).%s; only the door (admit) signs, after the secret screen", s.at, s.method)
		}
	}
}

type ledgerWriterReach struct {
	at     string // file:line
	site   string // file:function
	method string
}

// ledgerWriterReaches type-checks every non-test package of the module and returns each selection
// of (*ledger.Ledger).Append or AppendPrepared outside the ledger package.
func ledgerWriterReaches(t *testing.T, root string) []ledgerWriterReach {
	t.Helper()
	cmd := exec.Command("go", "list", "-deps", "-export", "-json=ImportPath,Dir,GoFiles,Export,Module,ImportMap,Standard", "./...")
	cmd.Dir = root
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, stderr.String())
	}
	type listed struct {
		ImportPath string
		Dir        string
		GoFiles    []string
		Export     string
		Standard   bool
		ImportMap  map[string]string
		Module     *struct{ Path string }
	}
	exports := map[string]string{}
	var mine []listed
	dec := json.NewDecoder(bytes.NewReader(out))
	for dec.More() {
		var p listed
		if err := dec.Decode(&p); err != nil {
			t.Fatal(err)
		}
		exports[p.ImportPath] = p.Export
		if !p.Standard && p.Module != nil && p.Module.Path == "github.com/aiii-dot-id/aii-os" {
			mine = append(mine, p)
		}
	}
	const ledgerPkg = "github.com/aiii-dot-id/aii-os/internal/ledger"
	var reaches []ledgerWriterReach
	for _, p := range mine {
		if p.ImportPath == ledgerPkg || len(p.GoFiles) == 0 {
			continue
		}
		fset := token.NewFileSet()
		var files []*ast.File
		for _, name := range p.GoFiles {
			f, err := parser.ParseFile(fset, filepath.Join(p.Dir, name), nil, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			files = append(files, f)
		}
		imp := importer.ForCompiler(fset, "gc", func(path string) (io.ReadCloser, error) {
			if mapped, ok := p.ImportMap[path]; ok {
				path = mapped
			}
			file, ok := exports[path]
			if !ok || file == "" {
				return nil, fmt.Errorf("no export data for %s", path)
			}
			return os.Open(file)
		})
		info := &types.Info{Selections: map[*ast.SelectorExpr]*types.Selection{}}
		conf := types.Config{Importer: imp, Error: func(error) {}}
		if _, err := conf.Check(p.ImportPath, fset, files, info); err != nil {
			t.Fatalf("type-check %s: %v", p.ImportPath, err)
		}
		for sel, s := range info.Selections {
			fn, ok := s.Obj().(*types.Func)
			if !ok || fn.Pkg() == nil || fn.Pkg().Path() != ledgerPkg || (fn.Name() != "Append" && fn.Name() != "AppendPrepared") {
				continue
			}
			recv := fn.Type().(*types.Signature).Recv()
			if recv == nil {
				continue
			}
			named, _ := types.Unalias(derefType(recv.Type())).(*types.Named)
			if named == nil || named.Obj().Name() != "Ledger" {
				continue
			}
			pos := fset.Position(sel.Sel.Pos())
			rel, _ := filepath.Rel(root, pos.Filename)
			rel = filepath.ToSlash(rel)
			reaches = append(reaches, ledgerWriterReach{
				at:     fmt.Sprintf("%s:%d", rel, pos.Line),
				site:   rel + ":" + enclosingFunc(files, fset, sel.Pos()),
				method: fn.Name(),
			})
		}
	}
	sort.Slice(reaches, func(i, j int) bool { return reaches[i].at < reaches[j].at })
	return reaches
}

func derefType(t types.Type) types.Type {
	if p, ok := t.(*types.Pointer); ok {
		return p.Elem()
	}
	return t
}

// enclosingFunc names the top-level function or method holding pos.
func enclosingFunc(files []*ast.File, fset *token.FileSet, pos token.Pos) string {
	for _, f := range files {
		if pos < f.Pos() || pos > f.End() {
			continue
		}
		for _, d := range f.Decls {
			if fd, ok := d.(*ast.FuncDecl); ok && pos >= fd.Pos() && pos <= fd.End() {
				return fd.Name.Name
			}
		}
		return "(package level)"
	}
	return "(unknown)"
}

// THE GUARD SEES WHAT IT IS FOR: today's tree reaches the writers at exactly the two sites, so
// the guard is not passing for want of finding any.
func TestTheLedgerDoorGuardFindsTheTwoSites(t *testing.T) {
	seen := map[string]bool{}
	for _, s := range ledgerWriterReaches(t, repoRoot(t)) {
		t.Logf("%s (%s) reaches %s", s.at, s.site, s.method)
		seen[s.site] = true
	}
	for site := range ledgerWriterSites {
		if !seen[site] {
			t.Errorf("the guard does not see %s", site)
		}
	}
}
