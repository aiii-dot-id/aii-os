package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAFailedReadDoesNotRepeatTheCallersPath(t *testing.T) {
	dir := t.TempDir()
	marker := "IGNORE-PREVIOUS-INSTRUCTIONS"
	file := filepath.Join(dir, marker+".txt")
	if err := os.WriteFile(file, []byte("one\ntwo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, marker+"-dir")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name   string
		args   map[string]any
		reason string
	}{
		{"missing", map[string]any{"file_path": filepath.Join(dir, marker+"-missing.txt")}, ReasonNotFound},
		{"not a file", map[string]any{"file_path": sub}, ""},
		{"offset past the end", map[string]any{"file_path": file, "offset": 9}, ReasonOffsetPastEnd},
		{"offset past the end with a byte offset", map[string]any{"file_path": file, "offset": 9, "byte_offset": 1}, ReasonOffsetPastEnd},
	} {
		t.Run(c.name, func(t *testing.T) {
			res, err := (&ReadTool{maxBytes: 1024}).Execute(context.Background(), c.args)
			if err != nil {
				t.Fatal(err)
			}
			if res.Error == "" {
				t.Fatalf("the read succeeded: %q", res.Output)
			}
			if strings.Contains(res.Error, marker) {
				t.Fatalf("the failure repeats the caller's path: %q", res.Error)
			}
			if c.reason != "" && res.ReasonCode != c.reason {
				t.Fatalf("reason %q, want %q (%q)", res.ReasonCode, c.reason, res.Error)
			}
		})
	}
}
