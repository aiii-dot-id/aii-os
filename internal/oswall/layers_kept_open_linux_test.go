//go:build linux && !android

package oswall

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
)

func hasFileMask(args []string, path string) bool {
	for i := 0; i+2 < len(args); i++ {
		if args[i] == "--ro-bind" && args[i+1] == os.DevNull && args[i+2] == path {
			return true
		}
	}
	return false
}

func hasDirMask(args []string, path string) bool {
	return slices.Contains(args, "--tmpfs") && slices.Contains(args, path) && slices.Contains(args, "--remount-ro")
}

func TestWallKeptFileOpenOswallArgs(t *testing.T) {
	t.Run("positive_existing_regular_file_masked", func(t *testing.T) {
		dir := t.TempDir()
		kept := filepath.Join(dir, "config.json")
		if err := os.WriteFile(kept, []byte("SECRET\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		args, err := Args([]Layer{Mask(kept)}, Shown([]string{dir}))
		if err != nil {
			t.Fatalf("existing regular file failed: %v", err)
		}
		if !hasFileMask(args, kept) {
			t.Fatalf("existing regular file %q was not masked: %q", kept, args)
		}
	})

	t.Run("positive_existing_directory_masked", func(t *testing.T) {
		dir := t.TempDir()
		kept := filepath.Join(dir, "config")
		if err := os.Mkdir(kept, 0o700); err != nil {
			t.Fatal(err)
		}
		args, err := Args([]Layer{Mask(kept)}, Shown([]string{dir}))
		if err != nil {
			t.Fatalf("existing directory failed: %v", err)
		}
		if !hasDirMask(args, kept) {
			t.Fatalf("existing directory %q was not masked: %q", kept, args)
		}
	})

	t.Run("enoent_absent_mask_skipped_without_error", func(t *testing.T) {
		dir := t.TempDir()
		kept := filepath.Join(dir, "config.json")
		if _, err := os.Lstat(kept); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("FIXTURE: expected %q absent, got %v", kept, err)
		}
		args, err := Args([]Layer{Mask(kept)}, Shown([]string{dir}))
		if err != nil {
			t.Fatalf("expected ENOENT mask to skip at oswall.Args, got err: %v", err)
		}
		if len(args) != 0 {
			t.Fatalf("expected empty args for absent mask, got %q", args)
		}
	})

	t.Run("eacces_unsearchable_parent_fails_closed", func(t *testing.T) {
		base := t.TempDir()
		locked := filepath.Join(base, "locked")
		if err := os.Mkdir(locked, 0o700); err != nil {
			t.Fatal(err)
		}
		kept := filepath.Join(locked, "config.json")
		if err := os.WriteFile(kept, []byte("SECRET\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(locked, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })

		if _, statErr := os.Lstat(kept); !errors.Is(statErr, fs.ErrPermission) {
			if os.Geteuid() == 0 && os.Getenv("AII_REQUIRE_SHELL_WALL") != "1" {
				t.Skip("mode-0000 lookup succeeds as root; EACCES proof runs as ordinary account")
			}
			t.Fatalf("FIXTURE: expected EACCES from os.Lstat(%q), got %v", kept, statErr)
		}
		args, err := Args([]Layer{Mask(kept)}, Shown([]string{base}))
		var le *LayerError
		if !errors.As(err, &le) || !errors.Is(err, fs.ErrPermission) || le.Path != kept {
			t.Fatalf("expected *LayerError wrapping EACCES for %q, got args=%q err=%v", kept, args, err)
		}
	})

	t.Run("symlink_at_kept_path_fails_closed", func(t *testing.T) {
		dir := t.TempDir()
		kept := filepath.Join(dir, "config.json")
		if err := os.Symlink(filepath.Join(dir, "target.json"), kept); err != nil {
			t.Fatal(err)
		}
		args, err := Args([]Layer{Mask(kept)}, Shown([]string{dir}))
		var le *LayerError
		if !errors.As(err, &le) || le.Path != kept || le.Mode&fs.ModeSymlink == 0 {
			t.Fatalf("expected *LayerError for symlink %q, got args=%q err=%v", kept, args, err)
		}
	})

	t.Run("fifo_at_kept_path_fails_closed", func(t *testing.T) {
		dir := t.TempDir()
		kept := filepath.Join(dir, "kept.fifo")
		if err := syscall.Mkfifo(kept, 0o600); err != nil {
			t.Fatal(err)
		}
		args, err := Args([]Layer{Mask(kept)}, Shown([]string{dir}))
		var le *LayerError
		if !errors.As(err, &le) || le.Path != kept || le.Mode&fs.ModeNamedPipe == 0 {
			t.Fatalf("expected *LayerError for FIFO %q, got args=%q err=%v", kept, args, err)
		}
	})

	t.Run("unshown_mask_target_skipped", func(t *testing.T) {
		dir := t.TempDir()
		other := t.TempDir()
		kept := filepath.Join(other, "link.json")
		if err := os.Symlink(filepath.Join(other, "target.json"), kept); err != nil {
			t.Fatal(err)
		}
		args, err := Args([]Layer{Mask(kept)}, Shown([]string{dir}))
		if err != nil || len(args) != 0 {
			t.Fatalf("expected unshown symlink mask to be skipped, got args=%q err=%v", args, err)
		}
	})
}
