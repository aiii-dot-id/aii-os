package identity

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

func TestVerbCommitStaysSplitUnderCeiling(t *testing.T) {
	const ceiling = 80
	required := []string{
		"verbCommit",
		"prepareCommitVariant",
		"prepareBeliefUpsert",
		"prepareBeliefPromote",
		"prepareRelationshipUpsert",
		"resolveOperatorAffirmation",
		"prepareEdgeCreate",
		"prepareIntentionStateChange",
		"prepareCommitmentPromised",
		"prepareWorkingStyleUpsert",
		"prepareCommitPayload",
		"canonicalizeCommitRing",
		"finishRing1Commit",
	}

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "commit.go", nil, 0)
	if err != nil {
		t.Fatalf("parse commit.go: %v", err)
	}
	lengths := map[string]int{}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		start := fset.Position(fn.Pos()).Line
		end := fset.Position(fn.End()).Line
		lengths[fn.Name.Name] = end - start + 1
	}

	for _, name := range required {
		n, ok := lengths[name]
		if !ok {
			t.Errorf("commit.go missing expected split function %s", name)
			continue
		}
		if n > ceiling {
			t.Errorf("commit.go %s is %d lines, exceeding unified <= %d ceiling", name, n, ceiling)
		}
	}
}
