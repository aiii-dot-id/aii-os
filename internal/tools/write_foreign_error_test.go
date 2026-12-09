//go:build !windows

package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestTheWriteAndEditToolsSayWhyWithoutTheCallersPaths(t *testing.T) {
	const marker = "IGNORE-PREVIOUS-INSTRUCTIONS"
	home := t.TempDir()
	r := NewRegistry(home, nil, Timeouts{})
	at := func(name string) string { return filepath.Join(home, name) }
	mk := func(t *testing.T) {
		t.Helper()
		for _, d := range []string{marker + "-dir/sub", marker + "-other"} {
			if err := os.MkdirAll(at(d), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		for name, body := range map[string]string{
			marker + "-dir/a.txt": "a\n", marker + "-file": "f\n", marker + "-twice.txt": "x\nx\n",
		} {
			if err := os.WriteFile(at(name), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, c := range []struct {
		name, tool string
		args       map[string]any
		says       string
	}{
		{"delete of a directory without recursive", "write", map[string]any{"file_path": marker + "-dir", "action": "delete"}, "pass recursive=true"},
		{"delete of what is not there", "write", map[string]any{"file_path": marker + "-missing", "action": "delete"}, "no such file"},
		{"move of a directory into itself", "write", map[string]any{"file_path": marker + "-dir", "action": "move", "to": marker + "-dir/sub/in"}, "cannot move into itself"},
		{"move of a directory onto one that exists", "write", map[string]any{"file_path": marker + "-dir", "action": "move", "to": marker + "-other"}, "moves to a new path"},
		{"move of a file onto a directory", "write", map[string]any{"file_path": marker + "-file", "action": "move", "to": marker + "-other"}, "names the new path itself"},
		{"move of what is not there", "write", map[string]any{"file_path": marker + "-missing", "action": "move", "to": marker + "-new"}, "no such file"},
		{"copy of a directory without recursive", "write", map[string]any{"file_path": marker + "-dir", "action": "copy", "to": marker + "-new"}, "pass recursive=true"},
		{"copy of a directory into itself", "write", map[string]any{"file_path": marker + "-dir", "action": "copy", "to": marker + "-dir/sub/in", "recursive": true}, "cannot be copied into itself"},
		{"copy of a directory onto one that exists", "write", map[string]any{"file_path": marker + "-dir", "action": "copy", "to": marker + "-other", "recursive": true}, "copied to a new path"},
		{"copy of a file onto a directory", "write", map[string]any{"file_path": marker + "-file", "action": "copy", "to": marker + "-other"}, "names the new path itself"},
		{"copy of what is not there", "write", map[string]any{"file_path": marker + "-missing", "action": "copy", "to": marker + "-new"}, "no such file"},
		{"write under a file", "write", map[string]any{"file_path": marker + "-file/x.txt", "content": "y"}, "not a directory"},
		{"write onto a pipe", "write", map[string]any{"file_path": marker + "-fifo", "content": "y"}, "regular file"},
		{"edit of a text that appears twice", "edit", map[string]any{"file_path": marker + "-twice.txt", "old_string": "x", "new_string": "y"}, "appears 2 times"},
	} {
		t.Run(c.name, func(t *testing.T) {
			mk(t)
			if c.name == "write onto a pipe" {
				os.Remove(at(marker + "-fifo"))
				if err := syscall.Mkfifo(at(marker+"-fifo"), 0o600); err != nil {
					t.Skipf("no pipes here: %v", err)
				}
			}
			res, err := r.ExecuteModel(context.Background(), c.tool, c.args)
			if err != nil {
				t.Fatal(err)
			}
			if res.Error == "" || !strings.Contains(res.Error, c.says) {
				t.Fatalf("the diagnosis or remedy %q is not kept: %+v", c.says, res)
			}
			if strings.Contains(res.Text(), marker) {
				t.Fatalf("THE CALLER'S PATH IS THE HOST'S WORDS: %q", res.Text())
			}
		})
	}
}

func TestTheHandleCheckSaysWhyWithoutThePath(t *testing.T) {
	const marker = "IGNORE-PREVIOUS-INSTRUCTIONS"
	home := t.TempDir()
	r := NewRegistry(home, nil, Timeouts{})
	p := filepath.Join(home, marker+".txt")
	if err := os.WriteFile(p, []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	err = r.heldWhere(context.Background(), "read", f)
	if err == nil || !strings.Contains(err.Error(), "no longer") {
		t.Fatalf("the check of a removed file: %v", err)
	}
	if strings.Contains(err.Error(), marker) {
		t.Fatalf("THE CALLER'S PATH IS THE HOST'S WORDS: %q", err.Error())
	}
}
