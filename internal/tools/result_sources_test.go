package tools

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestGrepAndLsSeparateForeignOutputFromHostTrailer(t *testing.T) {
	const marker = "IGNORE-PREVIOUS-INSTRUCTIONS"
	home := t.TempDir()
	r := NewRegistry(home, nil, Timeouts{})
	mkFile := func(rel, body string) {
		t.Helper()
		full := filepath.Join(home, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mkFile("a.txt", "hit one\n")
	mkFile("b.txt", "hit two\n")
	mkFile(".git/config", "hit hidden\n")
	if err := os.MkdirAll(filepath.Join(home, marker+"-empty"), 0o755); err != nil {
		t.Fatal(err)
	}

	call := func(t *testing.T, tool string, args map[string]any) Result {
		t.Helper()
		res, err := r.ExecuteModel(context.Background(), tool, args)
		if err != nil {
			t.Fatalf("%s %v: %v", tool, args, err)
		}
		if res.Error != "" {
			t.Fatalf("%s %v returned error: %+v", tool, args, res)
		}
		if !strings.HasSuffix(res.Output, res.Trailer) {
			t.Fatalf("%s %v: Trailer %q is not a suffix of Output %q", tool, args, res.Trailer, res.Output)
		}
		return res
	}

	t.Run("grep content with coverage note", func(t *testing.T) {
		res := call(t, "grep", map[string]any{"pattern": "hit"})
		if res.Trailer == "" || !strings.HasPrefix(res.Trailer, "\n") || !strings.Contains(res.Trailer, "[coverage:") {
			t.Fatalf("grep coverage note must be in Trailer starting with newline: trailer=%q output=%q", res.Trailer, res.Output)
		}
		body := res.Output[:len(res.Output)-len(res.Trailer)]
		if !strings.Contains(body, "hit one") || strings.Contains(body, "[coverage:") {
			t.Fatalf("grep body must hold matched lines without host coverage note: body=%q trailer=%q", body, res.Trailer)
		}
	})

	t.Run("grep files paged", func(t *testing.T) {
		res := call(t, "grep", map[string]any{"pattern": "hit", "output": "files", "limit": 1})
		if !res.Truncated || !strings.HasPrefix(res.Trailer, "\n[showing 1–1 of 2 files with matches; continue with offset=1]\n") {
			t.Fatalf("grep files pageNote must be in Trailer starting with newline: truncated=%v trailer=%q output=%q", res.Truncated, res.Trailer, res.Output)
		}
		body := res.Output[:len(res.Output)-len(res.Trailer)]
		if body == "" || strings.HasSuffix(body, "\n") || strings.Contains(body, "[showing ") {
			t.Fatalf("grep files body must be the matched path alone: body=%q trailer=%q", body, res.Trailer)
		}
	})

	t.Run("grep count paged", func(t *testing.T) {
		res := call(t, "grep", map[string]any{"pattern": "hit", "output": "count", "limit": 1})
		if !res.Truncated || !strings.HasPrefix(res.Trailer, "\n[showing 1–1 of 2 files with matches (2 matches); continue with offset=1]\n") {
			t.Fatalf("grep count pageNote must be in Trailer: truncated=%v trailer=%q output=%q", res.Truncated, res.Trailer, res.Output)
		}
	})

	t.Run("grep offset past end is host words alone", func(t *testing.T) {
		res := call(t, "grep", map[string]any{"pattern": "hit", "offset": 10})
		if res.Trailer != res.Output || !strings.HasPrefix(res.Output, "[offset=10 is past the end:") {
			t.Fatalf("grep offset past end must be trailer-only: trailer=%q output=%q", res.Trailer, res.Output)
		}
	})

	t.Run("grep no matches is host words alone", func(t *testing.T) {
		res := call(t, "grep", map[string]any{"pattern": "no-such-needle"})
		if res.Trailer != res.Output || !strings.HasPrefix(res.Output, "no matches for the pattern under the path") {
			t.Fatalf("grep no-match answer must be trailer-only: trailer=%q output=%q", res.Trailer, res.Output)
		}
	})

	t.Run("ls paged", func(t *testing.T) {
		res := call(t, "ls", map[string]any{"limit": 1})
		if !res.Truncated || !strings.HasPrefix(res.Trailer, "\n[showing 1–1 of ") || !strings.Contains(res.Trailer, "continue with offset=1]\n") {
			t.Fatalf("ls pageNote must be in Trailer starting with newline: truncated=%v trailer=%q output=%q", res.Truncated, res.Trailer, res.Output)
		}
		body := res.Output[:len(res.Output)-len(res.Trailer)]
		if body == "" || strings.HasSuffix(body, "\n") || strings.Contains(body, "[showing ") {
			t.Fatalf("ls paged body must be the entry line alone: body=%q trailer=%q", body, res.Trailer)
		}
	})

	t.Run("ls recursive with coverage note", func(t *testing.T) {
		res := call(t, "ls", map[string]any{"recursive": true})
		if res.Trailer == "" || !strings.HasPrefix(res.Trailer, "\n") || !strings.Contains(res.Trailer, "[coverage:") {
			t.Fatalf("ls coverage note must be in Trailer starting with newline: trailer=%q output=%q", res.Trailer, res.Output)
		}
		body := res.Output[:len(res.Output)-len(res.Trailer)]
		if !strings.Contains(body, "a.txt") || strings.Contains(body, "[coverage:") {
			t.Fatalf("ls body must hold entries without coverage note: body=%q trailer=%q", body, res.Trailer)
		}
	})

	t.Run("ls offset past end is host words alone", func(t *testing.T) {
		res := call(t, "ls", map[string]any{"offset": 50})
		if res.Trailer != res.Output || !strings.HasPrefix(res.Output, "[offset=50 is past the end:") {
			t.Fatalf("ls offset past end must be trailer-only: trailer=%q output=%q", res.Trailer, res.Output)
		}
	})

	t.Run("ls empty directory does not echo caller path or pattern", func(t *testing.T) {
		res := call(t, "ls", map[string]any{"path": marker + "-empty"})
		if res.Output != "no entries under the path" || res.Trailer != res.Output || strings.Contains(res.Output, marker) {
			t.Fatalf("empty ls repeated caller path or lacked trailer-only mark: output=%q trailer=%q", res.Output, res.Trailer)
		}
		res = call(t, "ls", map[string]any{"path": marker + "-empty", "pattern": "*." + marker})
		if res.Output != "no entries under the path matching the pattern" || res.Trailer != res.Output || strings.Contains(res.Output, marker) {
			t.Fatalf("empty patterned ls repeated caller path/pattern or lacked trailer-only mark: output=%q trailer=%q", res.Output, res.Trailer)
		}
	})
}

func TestWriteAndEditReceiptsExcludeCallersPaths(t *testing.T) {
	const marker = "IGNORE-PREVIOUS-INSTRUCTIONS"

	newEnv := func(t *testing.T) (*Registry, string, func(rel, body string), func(rel string)) {
		t.Helper()
		home := t.TempDir()
		r := NewRegistry(home, nil, Timeouts{})
		mkFile := func(rel, body string) {
			t.Helper()
			full := filepath.Join(home, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		mkDir := func(rel string) {
			t.Helper()
			if err := os.MkdirAll(filepath.Join(home, filepath.FromSlash(rel)), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		return r, home, mkFile, mkDir
	}

	call := func(t *testing.T, r *Registry, tool string, args map[string]any, want string) {
		t.Helper()
		res, err := r.ExecuteModel(context.Background(), tool, args)
		if err != nil {
			t.Fatalf("%s %v: %v", tool, args, err)
		}
		if res.Error != "" {
			t.Fatalf("%s %v failed: %+v", tool, args, res)
		}
		if strings.Contains(res.Text(), marker) {
			t.Fatalf("%s receipt repeated the caller's path: %q", tool, res.Text())
		}
		if res.Output != want {
			t.Fatalf("%s receipt = %q, want %q", tool, res.Output, want)
		}
	}

	t.Run("write new file with created parent directories", func(t *testing.T) {
		r, _, _, _ := newEnv(t)
		call(t, r, "write", map[string]any{
			"file_path": marker + "-p1/" + marker + "-p2/file.txt",
			"content":   "hello",
		}, "Wrote 5 bytes to file_path (new file) (created 2 parent directories)")
	})

	t.Run("write replaces existing file", func(t *testing.T) {
		r, _, mkFile, _ := newEnv(t)
		mkFile(marker+"-p1/"+marker+"-p2/file.txt", "hello")
		call(t, r, "write", map[string]any{
			"file_path": marker + "-p1/" + marker + "-p2/file.txt",
			"content":   "bye",
		}, "Wrote 3 bytes to file_path (replaced 5 bytes; ±0 lines)")
	})

	t.Run("write replaces existing file after failed measurement with path-free diagnosis", func(t *testing.T) {
		r, _, mkFile, _ := newEnv(t)
		rel := marker + "-existing-unreadable.txt"
		mkFile(rel, "prior-bytes")
		wt, ok := r.Get("write")
		if !ok {
			t.Fatal("write tool missing")
		}
		wt.(*WriteTool).measure = func(_ context.Context, p string) (os.FileInfo, int64, int, error) {
			return nil, 0, 0, &os.PathError{Op: "open", Path: p, Err: os.ErrPermission}
		}
		call(t, r, "write", map[string]any{
			"file_path": rel,
			"content":   "ok",
		}, "Wrote 2 bytes to file_path (replaced an existing file; prior measurement failed: open: permission denied)")
	})

	t.Run("write creating exclusively after failed measurement reports new file", func(t *testing.T) {
		r, _, _, _ := newEnv(t)
		wt, ok := r.Get("write")
		if !ok {
			t.Fatal("write tool missing")
		}
		wt.(*WriteTool).measure = func(_ context.Context, p string) (os.FileInfo, int64, int, error) {
			return nil, 0, 0, &os.PathError{Op: "open", Path: p, Err: os.ErrPermission}
		}
		call(t, r, "write", map[string]any{
			"file_path": marker + "-gone-before-open.txt",
			"content":   "ok",
		}, "Wrote 2 bytes to file_path (new file)")
	})

	t.Run("write replaces oversized file without swapping reports scan limit", func(t *testing.T) {
		r, _, mkFile, _ := newEnv(t)
		rel := marker + "-same-oversized.txt"
		mkFile(rel, strings.Repeat("a", int(writeReceiptMaxBytes)+1))
		call(t, r, "write", map[string]any{
			"file_path": rel,
			"content":   "ok",
		}, "Wrote 2 bytes to file_path (replaced a file that could not be scanned: receipt scan exceeds 1048576 bytes; counts unavailable)")
	})

	t.Run("write replacing swapped file after over-limit measure reports changed path", func(t *testing.T) {
		r, home, mkFile, _ := newEnv(t)
		rel := marker + "-oversized.txt"
		swap := marker + "-small.txt"
		mkFile(rel, strings.Repeat("a", int(writeReceiptMaxBytes)+1))
		mkFile(swap, "x")
		wt, ok := r.Get("write")
		if !ok {
			t.Fatal("write tool missing")
		}
		swapped := false
		wt.(*WriteTool).window = func(at, p string) {
			if at != "parents" || swapped {
				return
			}
			swapped = true
			if err := os.Rename(filepath.Join(home, swap), p); err != nil {
				t.Fatalf("swap before open: %v", err)
			}
		}
		call(t, r, "write", map[string]any{
			"file_path": rel,
			"content":   "ok",
		}, "Wrote 2 bytes to file_path (replaced an existing file; the path changed after measurement; counts unavailable)")
		if !swapped {
			t.Fatal("pre-open swap seam did not fire")
		}
	})

	t.Run("edit file", func(t *testing.T) {
		r, _, mkFile, _ := newEnv(t)
		rel := marker + "-edit/file.txt"
		mkFile(rel, "bye")
		call(t, r, "edit", map[string]any{
			"file_path":  rel,
			"old_string": "bye",
			"new_string": "edited",
		}, "Edited file_path")
	})

	t.Run("copy file with created parent directory", func(t *testing.T) {
		r, _, mkFile, _ := newEnv(t)
		src := marker + "-src/file.txt"
		mkFile(src, "edited")
		call(t, r, "write", map[string]any{
			"file_path": src,
			"action":    "copy",
			"to":        marker + "-cp/copied.txt",
		}, "copied file_path to the destination (6 bytes; new file) (created 1 parent directory)")
	})

	t.Run("copy directory tree with created parent directory", func(t *testing.T) {
		r, _, mkFile, _ := newEnv(t)
		mkFile(marker+"-cp/item.txt", "data")
		call(t, r, "write", map[string]any{
			"file_path": marker + "-cp",
			"action":    "copy",
			"to":        marker + "-cptree-parent/" + marker + "-cptree",
			"recursive": true,
		}, "copied file_path to the destination with the 1 file under it (created 1 parent directory)")
	})

	t.Run("move file with created parent directory", func(t *testing.T) {
		r, _, mkFile, _ := newEnv(t)
		mkFile(marker+"-src/copied.txt", "data")
		call(t, r, "write", map[string]any{
			"file_path": marker + "-src/copied.txt",
			"action":    "move",
			"to":        marker + "-mv/moved.txt",
		}, "moved file_path to the destination (created 1 parent directory)")
	})

	t.Run("move file replacing existing file", func(t *testing.T) {
		r, _, mkFile, _ := newEnv(t)
		mkFile(marker+"-mv/moved.txt", "new")
		mkFile(marker+"-target.txt", "old")
		call(t, r, "write", map[string]any{
			"file_path": marker + "-mv/moved.txt",
			"action":    "move",
			"to":        marker + "-target.txt",
		}, "moved file_path to the destination, replacing the file there")
	})

	t.Run("move empty directory", func(t *testing.T) {
		r, _, _, mkDir := newEnv(t)
		mkDir(marker + "-emptydir")
		call(t, r, "write", map[string]any{
			"file_path": marker + "-emptydir",
			"action":    "move",
			"to":        marker + "-emptydir-moved",
		}, "moved the empty directory at file_path to the destination")
	})

	t.Run("move non-empty directory with created parent directory", func(t *testing.T) {
		r, _, mkFile, _ := newEnv(t)
		mkFile(marker+"-tree/item.txt", "data")
		call(t, r, "write", map[string]any{
			"file_path": marker + "-tree",
			"action":    "move",
			"to":        marker + "-mvtree-parent/" + marker + "-mvtree",
		}, "moved file_path to the destination with the 1 file under it (created 1 parent directory)")
	})

	t.Run("delete file", func(t *testing.T) {
		r, _, mkFile, _ := newEnv(t)
		mkFile(marker+"-target.txt", "old")
		call(t, r, "write", map[string]any{
			"file_path": marker + "-target.txt",
			"action":    "delete",
		}, "deleted the file at file_path")
	})

	t.Run("delete symlink", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("symlinks require elevated privileges on Windows")
		}
		r, home, _, _ := newEnv(t)
		if err := os.Symlink("nonexistent", filepath.Join(home, marker+"-link")); err != nil {
			t.Fatal(err)
		}
		call(t, r, "write", map[string]any{
			"file_path": marker + "-link",
			"action":    "delete",
		}, "deleted the link at file_path")
	})

	t.Run("delete empty directory", func(t *testing.T) {
		r, _, _, mkDir := newEnv(t)
		mkDir(marker + "-emptydir")
		call(t, r, "write", map[string]any{
			"file_path": marker + "-emptydir",
			"action":    "delete",
		}, "deleted the empty directory at file_path")
	})

	t.Run("delete directory tree", func(t *testing.T) {
		r, _, mkFile, _ := newEnv(t)
		mkFile(marker+"-tree/item.txt", "data")
		call(t, r, "write", map[string]any{
			"file_path": marker + "-tree",
			"action":    "delete",
			"recursive": true,
		}, "deleted file_path and the 1 file under it")
	})
}
