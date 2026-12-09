package fileperm

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestMkdirOwnerOnlyIfAbsentCreatesEveryMissingComponentAndPreservesExisting(t *testing.T) {
	root := filepath.Join(t.TempDir(), "existing-open")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(root, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	target := filepath.Join(root, "level1", "level2", "data")
	if err := MkdirOwnerOnlyIfAbsent(target); err != nil {
		t.Fatalf("MkdirOwnerOnlyIfAbsent(%s): %v", target, err)
	}
	for _, created := range []string{
		filepath.Join(root, "level1"),
		filepath.Join(root, "level1", "level2"),
		target,
	} {
		ok, err := IsOwnerOnlyDir(created)
		if err != nil || !ok {
			t.Fatalf("created component %s is not owner-only: (%v, %v)", created, ok, err)
		}
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(root)
		if err != nil {
			t.Fatal(err)
		}
		if got := fi.Mode().Perm(); got != 0o755 {
			t.Fatalf("existing ancestor mode changed: got %#o, want 0755", got)
		}
	}

	if err := MkdirOwnerOnlyIfAbsent(root); err != nil {
		t.Fatalf("MkdirOwnerOnlyIfAbsent(existing open dir): %v", err)
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(root)
		if err != nil {
			t.Fatal(err)
		}
		if got := fi.Mode().Perm(); got != 0o755 {
			t.Fatalf("existing dir mode altered on re-call: got %#o, want 0755", got)
		}
	}
}

func TestMkdirOwnerOnlyIfAbsentRefusesFileTargetOrAncestor(t *testing.T) {
	file := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := MkdirOwnerOnlyIfAbsent(file); err == nil {
		t.Fatal("expected error for regular file target")
	}
	if err := MkdirOwnerOnlyIfAbsent(filepath.Join(file, "child")); err == nil {
		t.Fatal("expected error for regular file ancestor")
	}
}

func TestMkdirOwnerOnlyIfAbsentRefusesUnexpectedCreation(t *testing.T) {
	t.Run("refuses unexpected open directory created between discovery and creation", func(t *testing.T) {
		root := t.TempDir()
		raced := filepath.Join(root, "raced")
		leaf := filepath.Join(raced, "leaf")
		err := mkdirOwnerOnlyIfAbsent(leaf, func(p string) error {
			if p == raced {
				if err := os.Mkdir(p, 0o755); err != nil {
					t.Fatal(err)
				}
				if runtime.GOOS != "windows" {
					if err := os.Chmod(p, 0o755); err != nil {
						t.Fatal(err)
					}
				}
			}
			return MkdirOwnerOnly(p)
		})
		if !errors.Is(err, fs.ErrExist) {
			t.Fatalf("expected fs.ErrExist refusal for unexpected open dir, got: %v", err)
		}
		if _, serr := os.Stat(leaf); !errors.Is(serr, fs.ErrNotExist) {
			t.Fatalf("leaf should not have been created after unexpected open dir refusal; stat err=%v", serr)
		}
	})

	t.Run("refuses unexpected 0700 directory created between discovery and creation", func(t *testing.T) {
		root := t.TempDir()
		raced := filepath.Join(root, "raced-private")
		leaf := filepath.Join(raced, "leaf")
		err := mkdirOwnerOnlyIfAbsent(leaf, func(p string) error {
			if p == raced {
				if err := MkdirOwnerOnly(p); err != nil {
					t.Fatal(err)
				}
			}
			return MkdirOwnerOnly(p)
		})
		if !errors.Is(err, fs.ErrExist) {
			t.Fatalf("expected fs.ErrExist refusal for unexpected 0700 dir (never adopted), got: %v", err)
		}
		if _, serr := os.Stat(leaf); !errors.Is(serr, fs.ErrNotExist) {
			t.Fatalf("leaf should not have been created after unexpected dir refusal; stat err=%v", serr)
		}
	})

	t.Run("refuses unexpected target leaf created between discovery and creation", func(t *testing.T) {
		root := t.TempDir()
		target := filepath.Join(root, "target")
		err := mkdirOwnerOnlyIfAbsent(target, func(p string) error {
			if p == target {
				if err := os.Mkdir(p, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			return MkdirOwnerOnly(p)
		})
		if !errors.Is(err, fs.ErrExist) {
			t.Fatalf("expected fs.ErrExist refusal for unexpected target leaf, got: %v", err)
		}
	})

	t.Run("refuses unexpected file created between discovery and creation", func(t *testing.T) {
		root := t.TempDir()
		raced := filepath.Join(root, "raced-file")
		leaf := filepath.Join(raced, "leaf")
		err := mkdirOwnerOnlyIfAbsent(leaf, func(p string) error {
			if p == raced {
				if err := os.WriteFile(p, []byte("blocker"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			return MkdirOwnerOnly(p)
		})
		if !errors.Is(err, fs.ErrExist) {
			t.Fatalf("expected fs.ErrExist refusal for unexpected file, got: %v", err)
		}
	})

	t.Run("refuses unexpected symlink created between discovery and creation", func(t *testing.T) {
		root := t.TempDir()
		realTarget := filepath.Join(root, "real-private")
		if err := MkdirOwnerOnly(realTarget); err != nil {
			t.Fatal(err)
		}
		raced := filepath.Join(root, "raced-link")
		leaf := filepath.Join(raced, "leaf")
		var symlinkErr error
		err := mkdirOwnerOnlyIfAbsent(leaf, func(p string) error {
			if p == raced {
				if err := os.Symlink(realTarget, p); err != nil {
					symlinkErr = err
					return err
				}
			}
			return MkdirOwnerOnly(p)
		})
		if symlinkErr != nil {
			if runtime.GOOS == "windows" && isWindowsSymlinkPrivilegeNotHeld(symlinkErr) && os.Getenv("AII_REQUIRE_WINDOWS_SYMLINK_TEST") != "1" {
				t.Skipf("symlink creation requires privilege on windows (set AII_REQUIRE_WINDOWS_SYMLINK_TEST=1 to fail closed): %v", symlinkErr)
			}
			t.Fatalf("create raced symlink %q -> %q: %v", raced, realTarget, symlinkErr)
		}
		if !errors.Is(err, fs.ErrExist) {
			t.Fatalf("expected fs.ErrExist refusal for unexpected symlink, got: %v", err)
		}
		if _, serr := os.Stat(filepath.Join(realTarget, "leaf")); !errors.Is(serr, fs.ErrNotExist) {
			t.Fatalf("leaf should not have been created through symlink; stat err=%v", serr)
		}
		t.Logf("verified raced symlink refusal: %q -> %q returned %v; target leaf absent", raced, realTarget, err)
	})
}
