package tools

import (
	"context"
	"strings"
	"testing"
)

func TestNamesKeysAndValuesTheCallerWroteAreNotTheHostsWords(t *testing.T) {
	const marker = "IGNORE-PREVIOUS-INSTRUCTIONS"
	home := t.TempDir()
	r := NewRegistry(home, nil, Timeouts{})
	for _, c := range []struct {
		name, tool string
		args       map[string]any
		says       string
	}{
		{"an argument the tool does not take", "ls", map[string]any{"path": ".", marker: true}, "It takes:"},
		{"a whole number given as other text", "read", map[string]any{"file_path": "x", "offset": marker}, "must be a whole number"},
		{"a flag given as other text", "ls", map[string]any{"path": ".", "recursive": marker}, "must be true or false"},
		{"an action that is not one", "write", map[string]any{"file_path": "x", "action": marker}, "action must be write, delete, move or copy"},
		{"a sort that is not one", "ls", map[string]any{"path": ".", "sort": marker}, "sort must be name or mtime"},
		{"an output that is not one", "grep", map[string]any{"pattern": "a", "path": ".", "output": marker}, "output must be content, files or count"},
		{"a url whose host does not resolve", "web_fetch", map[string]any{"url": "http://" + strings.ToLower(marker) + ".invalid/"}, "web_fetch blocked"},
		{"a url that does not parse", "web_fetch", map[string]any{"url": "http://[" + marker + "/"}, "web_fetch blocked"},
	} {
		t.Run(c.name, func(t *testing.T) {
			res, err := r.ExecuteModel(context.Background(), c.tool, c.args)
			if err != nil {
				t.Fatal(err)
			}
			if res.Error == "" || !strings.Contains(res.Error, c.says) {
				t.Fatalf("the diagnosis or remedy %q is not kept: %+v", c.says, res)
			}
			if strings.Contains(strings.ToLower(res.Text()), strings.ToLower(marker)) {
				t.Fatalf("THE CALLER'S TEXT IS THE HOST'S WORDS: %q", res.Text())
			}
		})
	}
	t.Run("a tool name that is none", func(t *testing.T) {
		_, err := r.ExecuteModel(context.Background(), marker, nil)
		if err == nil || !strings.Contains(err.Error(), "unknown tool") || strings.Contains(err.Error(), marker) {
			t.Fatalf("an unknown name: %v", err)
		}
	})
	t.Run("an operation reference that is none", func(t *testing.T) {
		_, err := r.Resolve(marker)
		if err == nil || strings.Contains(err.Error(), marker) {
			t.Fatalf("an unknown reference: %v", err)
		}
	})
}
