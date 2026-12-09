package tools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func n39r3Move(t *testing.T, rename func(calls int, oldpath, newpath string) error) (r Result, from, to, kept string) {
	t.Helper()
	base := t.TempDir()
	from = filepath.Join(base, "from")
	to = filepath.Join(base, "dst", "to")
	kept = filepath.Join(from, "kept")
	if err := os.MkdirAll(from, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(from, "plain"), []byte("PLAIN"), 0o644); err != nil {
		t.Fatal(err)
	}
	wt := &WriteTool{deny: func(_ context.Context, p string) bool {
		return p == kept || filepath.Dir(p) == kept
	}}
	wt.window = func(at, _ string) {
		if at == "parents" {
			if err := os.WriteFile(kept, []byte("KEPT-R3-2"), 0o600); err != nil {
				t.Errorf("window: %v", err)
			}
		}
	}
	if rename != nil {
		calls := 0
		wt.rename = func(oldpath, newpath string) error {
			calls++
			return rename(calls, oldpath, newpath)
		}
	}
	r, err := wt.Execute(context.Background(), map[string]any{"action": "move", "file_path": from, "to": to})
	if err != nil {
		t.Fatalf("go error: %v", err)
	}
	return r, from, to, kept
}

func TestN39R3AMoveRefusesASubtreeThatBecameUnreadableAfterTheSurvey(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a mode of 000 does not make a folder unreadable on windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("root reads a folder of mode 000; run as an ordinary account")
	}
	base := t.TempDir()
	from := filepath.Join(base, "from")
	sub := filepath.Join(from, "sub")
	to := filepath.Join(base, "dst", "to")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "inside"), []byte("INSIDE"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(from, "plain"), []byte("PLAIN"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chmod(sub, 0o755)
		_ = os.Chmod(filepath.Join(to, "sub"), 0o755)
	})
	wt := &WriteTool{deny: func(context.Context, string) bool { return false }}
	wt.window = func(at, _ string) {
		if at == "parents" {
			if err := os.Chmod(sub, 0); err != nil {
				t.Errorf("window: %v", err)
			}
		}
	}
	r, err := wt.Execute(context.Background(), map[string]any{"action": "move", "file_path": from, "to": to})
	_, atTo := os.Lstat(filepath.Join(to, "sub"))
	_, atFrom := os.Lstat(sub)
	t.Logf("ROW R3-1 move-unreadable | subtree at to=%v | subtree at file_path=%v | error=%q output=%q go-error=%v", atTo == nil, atFrom == nil, r.Error, r.Output, err)
	if atTo == nil {
		t.Errorf("FAIL R3-1: the move carried a subtree it could not survey after the rename")
	}
	if atFrom != nil {
		t.Errorf("FAIL R3-1: the subtree is not at file_path after the refusal: %v", atFrom)
	}
	if r.Error == "" || r.Output != "" {
		t.Errorf("FAIL R3-1: the move answered no refusal")
	}
}

func TestN39R3ARenameBackThatFailedIsNeverReportedAsMovedBack(t *testing.T) {
	r, _, to, _ := n39r3Move(t, func(calls int, oldpath, newpath string) error {
		if calls == 2 {
			return errors.New("STAND-IN: the rename back failed")
		}
		return os.Rename(oldpath, newpath)
	})
	_, atTo := os.Lstat(filepath.Join(to, "kept"))
	t.Logf("ROW R3-2a rename-back-fails | kept place at to=%v | error=%q output=%q", atTo == nil, r.Error, r.Output)
	if strings.Contains(r.Error, "moved back to file_path, and nothing was moved") {
		t.Errorf("FAIL R3-2a: the answer says it was moved back, but the rename back failed: %q", r.Error)
	}
	if !strings.Contains(r.Error, "moving it back to file_path failed") {
		t.Errorf("FAIL R3-2a: the answer does not say the rename back failed: %q", r.Error)
	}

	if strings.Contains(r.Error, "STAND-IN: the rename back failed") {
		t.Errorf("FAIL R3-2a: the answer carries the rename's own error: %q", r.Error)
	}
	if !strings.Contains(r.Error, "after it was surveyed") {
		t.Errorf("FAIL R3-2a: the answer lost the reason: %q", r.Error)
	}
}

func TestN39R3AFailedParentCleanupIsNotReportedAsAFailedMoveBack(t *testing.T) {
	r, _, _, kept := n39r3Move(t, func(calls int, oldpath, newpath string) error {
		if err := os.Rename(oldpath, newpath); err != nil {
			return err
		}
		if calls == 2 {
			if err := os.WriteFile(filepath.Join(filepath.Dir(oldpath), "STRANGER"), []byte("not made by the call"), 0o644); err != nil {
				t.Errorf("seam: %v", err)
			}
		}
		return nil
	})
	_, atFrom := os.Lstat(kept)
	t.Logf("ROW R3-2b cleanup-fails | kept place at file_path=%v | error=%q output=%q", atFrom == nil, r.Error, r.Output)
	if strings.Contains(r.Error, "moving it back failed") {
		t.Errorf("FAIL R3-2b: a failed parent cleanup is reported as a failed move back: %q", r.Error)
	}
	if !strings.Contains(r.Error, "it was moved back to file_path, and nothing was moved") || !strings.Contains(r.Error, "could not all be removed") {
		t.Errorf("FAIL R3-2b: the answer does not say both that it was moved back and that the cleanup failed: %q", r.Error)
	}
	if atFrom != nil {
		t.Errorf("FAIL R3-2b: the kept place is not back at file_path: %v", atFrom)
	}
}

func TestN39R3ARenameBackAndCleanupThatBothSucceed(t *testing.T) {
	r, _, to, kept := n39r3Move(t, nil)
	_, atFrom := os.Lstat(kept)
	_, dstLeft := os.Lstat(filepath.Dir(to))
	t.Logf("ROW R3-2c both-succeed | kept place at file_path=%v | parent left=%v | error=%q output=%q", atFrom == nil, dstLeft == nil, r.Error, r.Output)
	if !strings.Contains(r.Error, "moved back to file_path, and nothing was moved") || strings.Contains(r.Error, "failed") || atFrom != nil || dstLeft == nil {
		t.Errorf("FAIL R3-2c: %q", r.Error)
	}
}

func TestN39R3TheCountSaysWhatKeepsThePlaces(t *testing.T) {
	r, home, _ := writeHome(t, map[string]string{"kept/ledger.jsonl": "{}", "kept/notes.md": "n"})
	res := write(t, r, map[string]any{"file_path": "kept", "action": "delete", "recursive": true})
	t.Logf("ROW R3-4 delete | error=%q", res.Error)
	if !strings.Contains(res.Error, "1 path(s) inside file_path are kept by the host (on the substrate floor, or among the places the shell's wall keeps); nothing was deleted") || gone(filepath.Join(home, "kept", "notes.md")) {
		t.Errorf("FAIL R3-4 delete: %+v", res)
	}
	ls := modelCall(t, r, "ls", map[string]any{"path": "kept"})
	t.Logf("ROW R3-4 ls | output=%q error=%q", ls.Output, ls.Error)
	if !strings.Contains(ls.Output, "1 path(s) kept by the host (on the substrate floor, or among the places the shell's wall keeps) were not listed") || strings.Contains(ls.Output, "ledger") {
		t.Errorf("FAIL R3-4 ls: %+v", ls)
	}
}

func TestN39R3MeasureALinkOutOfTheSandboxInADeletedTree(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links need a privilege on windows")
	}
	r, home, outside := writeHome(t, map[string]string{"tree/a.txt": "a"})
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(home, "tree", "out")); err != nil {
		t.Fatal(err)
	}
	res := write(t, r, map[string]any{"file_path": "tree", "action": "delete", "recursive": true})
	_, outsideThere := os.Lstat(outside)
	t.Logf("ROW R3-4M link-outside delete | error=%q output=%q | outside still there=%v", res.Error, res.Output, outsideThere == nil)
}
