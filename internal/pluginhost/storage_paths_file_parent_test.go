package pluginhost

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestAStoragePathThroughAFileIsNeverTakenAsContainedAndAbsent(t *testing.T) {
	windows := func(info fs.FileInfo, err error) (fs.FileInfo, error) {
		if err != nil && errors.Is(err, syscall.ENOTDIR) {
			return nil, &fs.PathError{Op: "lstat", Err: fs.ErrNotExist}
		}
		return info, err
	}
	answers := map[string]struct {
		dir  func(string) (fs.FileInfo, error)
		root func(*os.Root, string) (fs.FileInfo, error)
	}{
		"this_system": {os.Lstat, func(r *os.Root, name string) (fs.FileInfo, error) { return r.Lstat(name) }},
		"windows_answer": {
			func(name string) (fs.FileInfo, error) { return windows(os.Lstat(name)) },
			func(r *os.Root, name string) (fs.FileInfo, error) { return windows(r.Lstat(name)) },
		},
	}
	for label, answer := range answers {
		t.Run(label, func(t *testing.T) {
			prevDir, prevRoot := lstatStorageDir, lstatUnderStorageRoot
			lstatStorageDir, lstatUnderStorageRoot = answer.dir, answer.root
			t.Cleanup(func() { lstatStorageDir, lstatUnderStorageRoot = prevDir, prevRoot })

			base := t.TempDir()
			storageFixture(t, PluginStorageDir(base, "id.example.contained"), "kept")

			t.Run("path_through_a_file_is_refused", func(t *testing.T) {
				blocker := filepath.Join(base, ".by-id", "not-a-dir")
				if err := os.WriteFile(blocker, []byte("file"), 0o600); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Remove(blocker) })
				if err := CheckContainedStorageDir(base, filepath.Join(blocker, "leaf")); err == nil {
					t.Fatal("a path through a file inside .by-id was taken as contained and absent")
				}
			})

			t.Run("path_through_a_link_to_a_file_is_refused", func(t *testing.T) {
				target := filepath.Join(base, ".by-id", "a-file")
				link := filepath.Join(base, ".by-id", "link-to-a-file")
				if err := os.WriteFile(target, []byte("file"), 0o600); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Remove(target) })
				if err := os.Symlink("a-file", link); err != nil {
					t.Skipf("this account cannot make a link here: %v", err)
				}
				t.Cleanup(func() { _ = os.Remove(link) })
				if err := CheckContainedStorageDir(base, filepath.Join(link, "leaf")); err == nil {
					t.Fatal("a path through a link to a file inside .by-id was taken as contained and absent")
				}
			})

			t.Run("absent_leaf_under_a_link_to_a_folder_is_admitted", func(t *testing.T) {
				target := filepath.Join(base, ".by-id", "a-folder")
				link := filepath.Join(base, ".by-id", "link-to-a-folder")
				if err := os.Mkdir(target, 0o700); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Remove(target) })
				if err := os.Symlink("a-folder", link); err != nil {
					t.Skipf("this account cannot make a link here: %v", err)
				}
				t.Cleanup(func() { _ = os.Remove(link) })
				if err := CheckContainedStorageDir(base, filepath.Join(link, "leaf")); err != nil {
					t.Fatalf("an absent leaf under a link to a folder inside .by-id was refused: %v", err)
				}
			})

			t.Run("absent_leaf_under_a_folder_is_admitted", func(t *testing.T) {
				if err := CheckContainedStorageDir(base, PluginStorageDir(base, "id.example.absent")); err != nil {
					t.Fatalf("an absent leaf under .by-id was refused: %v", err)
				}
			})

			t.Run("absent_leaf_under_an_absent_folder_is_admitted", func(t *testing.T) {
				if err := CheckContainedStorageDir(base, filepath.Join(base, ".by-id", "absent-folder", "leaf")); err != nil {
					t.Fatalf("an absent leaf under an absent folder was refused: %v", err)
				}
			})
		})
	}
}
