//go:build !windows

package tools

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
)

func TestARefusalAtAdmissionKeepsTheCallersNameApart(t *testing.T) {
	const marker = "IGNORE-PREVIOUS-INSTRUCTIONS"
	real := func(p string) string {
		if resolved, err := filepath.EvalSymlinks(p); err == nil {
			return resolved
		}
		return p
	}
	home := real(t.TempDir())
	if err := os.WriteFile(filepath.Join(home, "notes.md"), []byte("a note\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	granted := filepath.Join(real(t.TempDir()), marker+"-root")
	holder := filepath.Join(home, marker+"-holder")
	inner := filepath.Join(holder, "granted")
	for _, d := range []string{granted, inner} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	r := NewRegistry(home, nil, Timeouts{})
	r.SetExtraRoots([]string{granted, inner})

	for _, c := range []struct {
		name, tool string
		args       map[string]any
		code       string
		remedy     string
		named      int
	}{
		{"a delete of a granted root itself", "write",
			map[string]any{"file_path": granted, "action": "delete", "recursive": true}, ReasonRootItself, "what is inside it may be deleted, not the root", 0},
		{"a delete of what holds a granted root", "write",
			map[string]any{"file_path": marker + "-holder", "action": "delete", "recursive": true}, ReasonRootInside, "the operator removes that grant first", 1},
		{"a shell call in a cwd that is not there", "shell",
			map[string]any{"command": "true", "cwd": marker + "-missing"}, ReasonPathRefused, "the shell starts in a directory that exists", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			res, err := r.ExecuteModel(context.Background(), c.tool, c.args)
			if err != nil {
				t.Fatal(err)
			}
			if !res.Refused || res.ReasonCode != c.code || !strings.Contains(res.Error, c.remedy) {
				t.Fatalf("refused %v with %q, want %q and the remedy %q: %q", res.Refused, res.ReasonCode, c.code, c.remedy, res.Error)
			}
			if n := strings.Count(res.Text(), marker); n != c.named {
				t.Fatalf("THE CALLER'S NAME IS THE HOST'S WORDS: %d time(s), want %d: %q", n, c.named, res.Text())
			}
		})
	}
	if _, err := os.Stat(granted); err != nil {
		t.Fatalf("the granted root went: %v", err)
	}
	if _, err := os.Stat(inner); err != nil {
		t.Fatalf("what holds a granted root went: %v", err)
	}
}

func TestTheLinkToDeleteIsNamedApartFromTheHostsSentence(t *testing.T) {
	const marker = "IGNORE-PREVIOUS-INSTRUCTIONS"
	home, shut := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(shut, "inside"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "notes.md"), []byte("a note of the home\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	place := filepath.Join(home, marker, "google", "token.json")
	policy := firewall.DefaultPolicy()
	policy.SetPlaces(stockPlaces(home, place))
	r := NewRegistry(home, policy, Timeouts{})
	if err := os.Symlink(filepath.Join(shut, "inside"), filepath.Join(home, marker)); err != nil {
		t.Skipf("symlinks unavailable here: %v", err)
	}
	if err := os.Chmod(shut, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(shut, 0o700) })
	if _, err := os.Stat(place); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Skipf("the directory at mode 000 is still searched here (%v): nothing fails to be checked", err)
	}
	res, err := r.ExecuteModel(context.Background(), "read", map[string]any{"file_path": "notes.md"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Refused || res.ReasonCode != ReasonPathRefused || !strings.Contains(res.Error, "deleting it clears this") {
		t.Fatalf("refused, with its code and the remedy: %+v", res)
	}
	if strings.Contains(res.Error, marker) {
		t.Fatalf("THE LINK'S NAME IS THE HOST'S WORDS: %q", res.Error)
	}
	if res.Foreign == "" || res.Output != strconv.Quote(marker) {
		t.Fatalf("the link's name is the result's foreign part: %q from %q", res.Output, res.Foreign)
	}
}
