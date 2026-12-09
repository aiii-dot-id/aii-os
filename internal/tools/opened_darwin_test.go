//go:build darwin || ios

package tools

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

//go:noinline
func openedAtAtDepth64(depth int, f *os.File) (string, error) {
	var pad [64]byte
	pad[0] = byte(depth)
	if depth > 0 {
		s, err := openedAtAtDepth64(depth-1, f)
		runtime.KeepAlive(&pad)
		return s, err
	}
	s, err := openedAt(f)
	runtime.KeepAlive(&pad)
	return s, err
}

//go:noinline
func openedAtAtDepth48(depth int, f *os.File) (string, error) {
	var pad [48]byte
	pad[0] = byte(depth)
	if depth > 0 {
		s, err := openedAtAtDepth48(depth-1, f)
		runtime.KeepAlive(&pad)
		return s, err
	}
	s, err := openedAt(f)
	runtime.KeepAlive(&pad)
	return s, err
}

func TestOpenedAtSurvivesStackGrowthAcrossDepths(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	wantPath := filepath.Join(base, "my-aii-os-notes.md")
	if err := os.WriteFile(wantPath, []byte("alpha\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(wantPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	wantInfo, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}

	sweeps := []struct {
		name string
		fn   func(int, *os.File) (string, error)
	}{
		{"stride64", openedAtAtDepth64},
		{"stride48", openedAtAtDepth48},
	}
	for _, sw := range sweeps {
		t.Run(sw.name, func(t *testing.T) {
			for depth := 0; depth <= 64; depth++ {
				type res struct {
					at  string
					err error
				}
				ch := make(chan res, 1)
				go func(d int) {
					at, err := sw.fn(d, f)
					ch <- res{at: at, err: err}
				}(depth)
				got := <-ch
				if got.err != nil {
					t.Fatalf("depth %d: openedAt error: %v", depth, got.err)
				}
				if got.at != wantPath {
					t.Fatalf("depth %d: openedAt returned %q, want %q", depth, got.at, wantPath)
				}
				st, err := os.Stat(got.at)
				if err != nil || !os.SameFile(st, wantInfo) {
					t.Fatalf("depth %d: os.Stat(%q) err=%v same=%v", depth, got.at, err, err == nil && os.SameFile(st, wantInfo))
				}
			}
		})
	}
}

func TestOpenedAtValidPathAndRefusalControls(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(base, "probe.txt")
	if err := os.WriteFile(p, []byte("ok\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("regular_file_valid_path", func(t *testing.T) {
		f, err := os.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		at, err := openedAt(f)
		if err != nil || at != p {
			t.Fatalf("openedAt(file) = (%q, %v), want (%q, nil)", at, err, p)
		}
		r := NewRegistry(base, nil, Timeouts{})
		if err := r.heldWhere(context.Background(), "read", f); err != nil {
			t.Fatalf("heldWhere valid file refused: %v", err)
		}
	})

	t.Run("directory_valid_path", func(t *testing.T) {
		d, err := os.Open(base)
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		at, err := openedAt(d)
		if err != nil || at != base {
			t.Fatalf("openedAt(dir) = (%q, %v), want (%q, nil)", at, err, base)
		}
	})

	t.Run("closed_file_refused", func(t *testing.T) {
		f, err := os.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		at, err := openedAt(f)
		if err == nil || at != "" {
			t.Fatalf("openedAt(closed) = (%q, %v), want empty path and error", at, err)
		}
	})

	t.Run("unlinked_file_heldWhere_refused", func(t *testing.T) {
		u := filepath.Join(base, "vanished.txt")
		if err := os.WriteFile(u, []byte("gone\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(u)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		r := NewRegistry(base, nil, Timeouts{})
		if err := r.heldWhere(context.Background(), "read", f); err != nil {
			t.Fatalf("heldWhere(valid before unlink) = %v, want nil", err)
		}
		if err := os.Remove(u); err != nil {
			t.Fatal(err)
		}
		if err := r.heldWhere(context.Background(), "read", f); err == nil {
			t.Fatalf("heldWhere(unlinked) = nil, want refusal error")
		}
	})
}
