//go:build !windows

package tools

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Set the process-wide mask only in a fresh copy of this test binary.
func TestCopiedRegularFilesKeepTheOpenedSourcesPermissions(t *testing.T) {
	if os.Getenv("AII_TEST_COPY_MODE_CHILD") != "yes" {
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		for _, mask := range []string{"0022", "0077"} {
			t.Run(mask, func(t *testing.T) {
				cmd := exec.Command("sh", "-c", "umask \"$1\" && shift && exec \"$@\"", "copy-test", mask, exe, "-test.run=^TestCopiedRegularFilesKeepTheOpenedSourcesPermissions$", "-test.v")
				cmd.Env = append(os.Environ(), "AII_TEST_COPY_MODE_CHILD=yes")
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%v\n%s", err, out)
				}
			})
		}
		return
	}
	r, home, _ := writeHome(t, map[string]string{"source": "alpha", "private": "old", "tree/sub/file": "nested", "moving": "moving", "empty": ""})
	p := func(name string) string { return filepath.Join(home, name) }
	for name, mode := range map[string]os.FileMode{"source": 0750 | os.ModeSticky, "private": 0600, "tree/sub/file": 0640, "moving": 0751, "empty": 0600} {
		if err := os.Chmod(p(name), mode); err != nil {
			t.Fatal(err)
		}
	}
	check := func(name, content string, want os.FileMode) {
		t.Helper()
		st, err := os.Stat(p(name))
		if err != nil {
			t.Fatal(err)
		}
		actual := st.Mode() & (os.ModePerm | os.ModeSetuid | os.ModeSetgid | os.ModeSticky)
		if actual != want || body(t, p(name)) != content {
			t.Errorf("%s mode %v, want %v and contents %q", name, actual, want, content)
		}
	}
	act := func(action, src, dst string) Result {
		return write(t, r, map[string]any{"file_path": src, "action": action, "to": dst, "recursive": src == "tree"})
	}
	for _, c := range []struct{ src, dst string }{{"source", "new"}, {"source", "private"}, {"tree", "tree-copy"}, {"empty", "new-private"}} {
		if res := act("copy", c.src, c.dst); res.Error != "" {
			t.Fatal(res.Error)
		}
	}
	check("new", "alpha", 0750)
	check("private", "alpha", 0600)
	check("tree-copy/sub/file", "nested", 0640)
	check("new-private", "", 0600)
	tool, _ := r.Get("write")
	wt := tool.(*WriteTool)
	// The destination existed at inspection, but disappeared before open.
	if err := os.WriteFile(p("disappearing"), []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	wt.window = func(stage, path string) {
		if stage == "parents" && path == p("disappearing") {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}
	}
	if res := act("copy", "source", "disappearing"); res.Error != "" {
		t.Fatal(res.Error)
	}
	wt.window = nil
	check("disappearing", "alpha", 0750)
	wt.rename = func(from, to string) error {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: errCrossDevice}
	}
	if res := act("move", "moving", "moved"); res.Error != "" || !gone(p("moving")) {
		t.Fatalf("cross-device move: %+v", res)
	}
	check("moved", "moving", 0751)
	// Fail the destination handle of a zero-byte copy after creation. A
	// finalization failure must still preserve the source in a cross-device move.
	prior := wt.held
	wt.held = func(ctx context.Context, name string, st os.FileInfo, f *os.File) error {
		if prior != nil {
			if err := prior(ctx, name, st, f); err != nil {
				return err
			}
		}
		if name == p("failed") && f != nil {
			return f.Close()
		}
		return nil
	}
	if res := act("move", "empty", "failed"); !strings.Contains(res.Error, "holds 0 of the 0 bytes") || gone(p("empty")) {
		t.Fatalf("failed cross-device move: %+v", res)
	}
}
