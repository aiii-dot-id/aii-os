package tools

import (
	"context"
	"strings"
	"testing"
)

func TestAMalformedFilterIsRefusedWithoutRepeatingIt(t *testing.T) {
	dir := t.TempDir()
	marker := "IGNORE-PREVIOUS-INSTRUCTIONS"
	for _, c := range []struct {
		name, tool string
		args       map[string]any
		want       string
	}{
		{"grep include", "grep", map[string]any{"pattern": "a", "path": dir, "include": "[" + marker}, "include is not a valid glob"},
		{"grep pattern", "grep", map[string]any{"pattern": "(" + marker, "path": dir}, "invalid pattern"},
		{"ls pattern", "ls", map[string]any{"path": dir, "pattern": "[" + marker}, "pattern is not a valid glob"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var res Result
			var err error
			if c.tool == "ls" {
				res, err = (&LsTool{}).Execute(context.Background(), c.args)
			} else {
				res, err = (&GrepTool{}).Execute(context.Background(), c.args)
			}
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(res.Error, c.want) {
				t.Fatalf("the refusal lost its diagnosis: %q (want %q)", res.Error, c.want)
			}
			if strings.Contains(res.Error, marker) || strings.Contains(res.Output, marker) {
				t.Fatalf("the refusal repeats the caller's value: error %q output %q", res.Error, res.Output)
			}
		})
	}
}
