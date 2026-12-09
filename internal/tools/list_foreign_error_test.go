//go:build !windows

package tools

import (
	"context"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestAFailedListingOrSearchDoesNotRepeatTheCallersPath(t *testing.T) {
	dir := t.TempDir()
	marker := "IGNORE-PREVIOUS-INSTRUCTIONS"
	fifo := filepath.Join(dir, marker+"-fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, marker+"-missing")
	for _, c := range []struct {
		name, tool string
		args       map[string]any
		reason     string
	}{
		{"ls of a missing path", "ls", map[string]any{"path": missing}, ReasonNotFound},
		{"ls of a path that is no file or folder", "ls", map[string]any{"path": fifo}, ReasonNotAFile},
		{"grep under a missing path", "grep", map[string]any{"pattern": "a", "path": missing}, ""},
		{"grep under a path that is no file or folder", "grep", map[string]any{"pattern": "a", "path": fifo}, ""},
		{"grep whose include filter matched nothing", "grep", map[string]any{"pattern": "a", "path": dir, "include": "*." + marker}, ""},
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
			if strings.Contains(res.Error, marker) || strings.Contains(res.Output, marker) {
				t.Fatalf("the answer repeats the caller's path: error %q output %q", res.Error, res.Output)
			}
			if c.reason != "" && res.ReasonCode != c.reason {
				t.Fatalf("reason %q, want %q (%q)", res.ReasonCode, c.reason, res.Error)
			}
		})
	}
}
