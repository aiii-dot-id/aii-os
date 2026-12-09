package app

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var bootSequence = []struct{ method, operation string }{
	{"settleUpdateAndConfig", "CheckRollback"},
	{"loadIdentityKey", "loadKeyPair"},
	{"restoreAndFindRecord", "PerformPendingRestore"},
	{"openRecord", "openVerifiedRecord"},
	{"admitRing5", "platformRing5"},
	{"openStore", "openForStartup"},
	{"sealRing0", "SealConstitution"},
	{"activateStore", "activateDatabaseFormat"},
	{"restoreRings", "RingSnapshots"},
	{"resolveSubstrate", "resolveLLM"},
	{"wireConversation", "newToolRegistry"},
	{"openDoor", "keepWitnessEnvelope"},
	{"wireWitness", "newWitnessAnchorer"},
	{"activatePlugins", "buildPluginOptions"},
	{"wireEngine", "NewExecutor"},
	{"settleBootState", "promiseConditionsAtBoot"},
	{"buildUpdateChecker", "NewChecker"},
	{"startLiveDashboard", "dashboard.Start"},
	{"wireCognition", "wireCognitive"},
	{"startBackgroundOwners", "executor.Start"},
	{"goLiveAndWatch", "goLive"},
	{"markBootHealthy", "WriteBootMarker"},
}

func bootOperations(body ast.Node) []string {
	var found []string
	ast.Inspect(body, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		var name string
		switch fun := call.Fun.(type) {
		case *ast.Ident:
			name = fun.Name
		case *ast.SelectorExpr:
			name = fun.Sel.Name
			if name == "Start" {
				if recv, ok := fun.X.(*ast.SelectorExpr); ok {
					name = recv.Sel.Name + ".Start"
				}
			}
		}
		for _, step := range bootSequence {
			if step.operation == name {
				found = append(found, name)
				break
			}
		}
		return true
	})
	return found
}

func checkMarkerBeforeUpdate(t *testing.T, body *ast.BlockStmt) {
	t.Helper()
	marker, launch := -1, -1
	for i, stmt := range body.List {
		call := bootStatementCall(stmt)
		if call == nil {
			continue
		}
		switch bootSelector(call.Fun) {
		case "updates.WriteBootMarker":
			if marker >= 0 {
				t.Fatal("multiple synchronous boot markers")
			}
			marker = i
		case "a.runBackground":
			if len(call.Args) != 1 {
				continue
			}
			fn, ok := call.Args[0].(*ast.FuncLit)
			if !ok {
				continue
			}
			for _, sub := range fn.Body.List {
				run := bootStatementCall(sub)
				if run != nil && bootSelector(run.Fun) == "a.updateChecker.Run" {
					if launch >= 0 {
						t.Fatal("multiple updater launches")
					}
					launch = i
				}
			}
		}
	}
	if marker < 0 || launch < 0 || marker >= launch {
		t.Fatal("the boot marker must be written synchronously before the updater launches")
	}
}

func bootStatementCall(stmt ast.Stmt) *ast.CallExpr {
	expr, ok := stmt.(*ast.ExprStmt)
	if !ok {
		return nil
	}
	call, _ := expr.X.(*ast.CallExpr)
	return call
}

func bootSelector(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		return bootSelector(e.X) + "." + e.Sel.Name
	}
	return ""
}

func checkBootRefusalHelper(t *testing.T, body *ast.BlockStmt, helper string) {
	t.Helper()
	count := 0
	ast.Inspect(body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit, *ast.GoStmt, *ast.DeferStmt:
			return false
		case *ast.CallExpr:
			if bootSelector(n.Fun) == "a."+helper {
				count++
			}
		}
		return true
	})
	if count != 1 {
		t.Fatalf("expected one synchronous call to %s, got %d", helper, count)
	}
}

func checkLiveWrapper(t *testing.T, name string, body *ast.BlockStmt, wantHold string) {
	t.Helper()
	if body == nil {
		t.Fatalf("missing %s", name)
	}
	if len(body.List) != 1 {
		t.Fatalf("%s must delegate directly to startLiveMode(%s), got %d statements", name, wantHold, len(body.List))
	}
	ret, ok := body.List[0].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		t.Fatalf("%s must return a.startLiveMode(%s)", name, wantHold)
	}
	call, ok := ret.Results[0].(*ast.CallExpr)
	if !ok || bootSelector(call.Fun) != "a.startLiveMode" || len(call.Args) != 1 {
		t.Fatalf("%s must call a.startLiveMode(%s)", name, wantHold)
	}
	arg, ok := call.Args[0].(*ast.Ident)
	if !ok || arg.Name != wantHold {
		t.Fatalf("%s must pass %s to startLiveMode", name, wantHold)
	}
}

func TestLiveBootOperationsInOrder(t *testing.T) {

	files, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	methods := map[string]*ast.BlockStmt{}
	var table *ast.CompositeLit
	for _, file := range files {
		name := file.Name()
		if filepath.Ext(name) != ".go" || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			switch decl := d.(type) {
			case *ast.FuncDecl:
				if decl.Recv == nil || len(decl.Recv.List) != 1 {
					continue
				}
				ptr, ok := decl.Recv.List[0].Type.(*ast.StarExpr)
				if !ok {
					continue
				}
				id, ok := ptr.X.(*ast.Ident)
				if ok && id.Name == "App" {
					methods[decl.Name.Name] = decl.Body
				}
			case *ast.GenDecl:
				for _, spec := range decl.Specs {
					v, ok := spec.(*ast.ValueSpec)
					if !ok || len(v.Names) != 1 || v.Names[0].Name != "liveSteps" {
						continue
					}
					if len(v.Values) != 1 || table != nil {
						t.Fatalf("ambiguous liveSteps in %s", name)
					}
					table, ok = v.Values[0].(*ast.CompositeLit)
					if !ok {
						t.Fatalf("unknown liveSteps layout in %s", name)
					}
				}
			}
		}
	}
	checkLiveWrapper(t, "startLive", methods["startLive"], "false")
	checkLiveWrapper(t, "startLiveForSwap", methods["startLiveForSwap"], "true")
	start := methods["startLiveMode"]
	if start == nil {
		t.Fatal("missing startLiveMode")
	}
	want := make([]string, len(bootSequence))
	for i, step := range bootSequence {
		want[i] = step.operation
	}
	markerOwner := start
	actual := bootOperations(start)
	if table != nil {
		if len(actual) > 0 || len(table.Elts) != len(want) {
			t.Fatalf("mixed or incomplete boot step table: %d inline calls, %d table entries", len(actual), len(table.Elts))
		}
		uses := 0
		ast.Inspect(start, func(n ast.Node) bool {
			r, ok := n.(*ast.RangeStmt)
			if !ok {
				return true
			}
			name, ok := r.X.(*ast.Ident)
			if ok && name.Name == "liveSteps" {
				uses++
				step, ok := r.Value.(*ast.Ident)
				if !ok {
					t.Fatal("unknown boot loop variable")
				}
				calls := 0
				ast.Inspect(r.Body, func(node ast.Node) bool {
					call, ok := node.(*ast.CallExpr)
					if !ok {
						return true
					}
					fun, ok := call.Fun.(*ast.Ident)
					if ok && fun.Name == step.Name {
						calls++
					}
					return true
				})
				if calls != 1 {
					t.Fatalf("boot loop invokes the selected step %d times", calls)
				}
			}
			return true
		})
		if uses != 1 {
			t.Fatalf("startLive ranges over liveSteps %d times", uses)
		}
		for i, elt := range table.Elts {
			binding, ok := elt.(*ast.SelectorExpr)
			step := bootSequence[i]
			if !ok || binding.Sel.Name != step.method || methods[step.method] == nil {
				t.Fatalf("wrong live boot binding at step %d, want %s", i+1, step.method)
			}
			ptr, ok := ast.Unparen(binding.X).(*ast.StarExpr)
			if !ok {
				t.Fatalf("wrong receiver for boot binding %s", step.method)
			}
			recv, ok := ptr.X.(*ast.Ident)
			if !ok || recv.Name != "App" {
				t.Fatalf("wrong receiver for boot binding %s", step.method)
			}
			ops := bootOperations(methods[step.method])
			if len(ops) != 1 || ops[0] != step.operation {
				t.Fatalf("boot step %s has operations %v, want %s", step.method, ops, step.operation)
			}
			switch step.method {
			case "markBootHealthy":
				markerOwner = methods[step.method]
			case "loadIdentityKey":
				checkBootRefusalHelper(t, methods[step.method], "stopWithoutKey")
			case "openStore":
				checkBootRefusalHelper(t, methods[step.method], "storeOpenRefusal")
			}
			actual = append(actual, ops[0])
		}
	}
	checkMarkerBeforeUpdate(t, markerOwner)
	if !slices.Equal(actual, want) {
		t.Fatalf("live boot operations out of order or missing:\n got %v\nwant %v", actual, want)
	}
}
