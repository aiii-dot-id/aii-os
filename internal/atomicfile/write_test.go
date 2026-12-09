package atomicfile

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/fileperm"
)

func onlyEntry(t *testing.T, dir, name string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if len(names) != 1 || names[0] != name {
		t.Fatalf("directory holds %q, want only %q", names, name)
	}
}

func TestWriteReplacePublishesWholeAndLeavesNoTemporary(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}

	published, err := WriteReplace(path, []byte("new"), 0o600)
	if err != nil || !published {
		t.Fatalf("WriteReplace: published=%v err=%v", published, err)
	}
	if got, _ := os.ReadFile(path); string(got) != "new" {
		t.Fatalf("content = %q, want new", got)
	}
	onlyEntry(t, dir, "config.json")
}

func TestWriteReplaceThatCannotPublishLeavesTheOldAndNoTemporary(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "inside"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}

	published, err := WriteReplace(path, []byte("new"), 0o600)
	if err == nil || published {
		t.Fatalf("WriteReplace over a directory: published=%v err=%v, want a refusal that published nothing", published, err)
	}
	if got, _ := os.ReadFile(filepath.Join(path, "inside")); string(got) != "old" {
		t.Fatalf("the old content was disturbed: %q", got)
	}
	onlyEntry(t, dir, "state")
}

func TestWriteNewRefusesAnExistingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "identity.key")

	published, err := WriteNew(path, []byte("first"), 0o600)
	if err != nil || !published {
		t.Fatalf("WriteNew on a fresh name: published=%v err=%v", published, err)
	}
	published, err = WriteNew(path, []byte("second"), 0o600)
	if err == nil || published {
		t.Fatalf("WriteNew over an existing file: published=%v err=%v, want a refusal that published nothing", published, err)
	}
	if got, _ := os.ReadFile(path); string(got) != "first" {
		t.Fatalf("the existing file was disturbed: %q", got)
	}
	onlyEntry(t, dir, "identity.key")
}

func TestWriteGivesTheModeAndRestrictsASecretToItsOwner(t *testing.T) {
	for _, tc := range []struct {
		perm   os.FileMode
		secret bool
	}{
		{0o600, true},
		{0o644, false},
		{0o755, false},
	} {
		for _, write := range []struct {
			name string
			fn   func(string, []byte, os.FileMode) (bool, error)
		}{{"WriteReplace", WriteReplace}, {"WriteNew", WriteNew}} {
			path := filepath.Join(t.TempDir(), "f")
			if published, err := write.fn(path, []byte("x"), tc.perm); err != nil || !published {
				t.Fatalf("%s %o: published=%v err=%v", write.name, tc.perm, published, err)
			}
			restricted, err := fileperm.IsRestrictedToOwner(path)
			if err != nil {
				t.Fatal(err)
			}
			if restricted != tc.secret {
				t.Errorf("%s %o: restricted to owner = %v, want %v", write.name, tc.perm, restricted, tc.secret)
			}
			if runtime.GOOS == "windows" {
				continue
			}
			fi, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if fi.Mode().Perm() != tc.perm {
				t.Errorf("%s %o: mode = %o", write.name, tc.perm, fi.Mode().Perm())
			}
		}
	}
}

func TestAWriteThatFailsAfterItsTemporaryWasCreatedLeavesNone(t *testing.T) {
	writers := map[string]func(string, []byte, os.FileMode) (bool, error){"replace": WriteReplace, "new": WriteNew}
	for name, write := range writers {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			kept := filepath.Join(dir, "kept")
			if err := os.WriteFile(kept, []byte("old"), 0o600); err != nil {
				t.Fatal(err)
			}
			path := kept
			if name == "new" {
				path = filepath.Join(dir, "fresh")
			}
			refused := errors.New("stand-in: sync refused")
			during := -1
			prev := syncStaged
			t.Cleanup(func() { syncStaged = prev })
			syncStaged = func(*os.File) error {
				if entries, err := os.ReadDir(dir); err == nil {
					during = len(entries)
				}
				return refused
			}

			published, err := write(path, []byte("new"), 0o600)
			if during != 2 {
				t.Fatalf("premise: the folder held %d entries when the sync was refused, want the kept file and the temporary", during)
			}
			if published || !errors.Is(err, refused) {
				t.Fatalf("published=%v err=%v, want nothing published and the refused sync", published, err)
			}
			var left *LeftoverError
			if errors.As(err, &left) {
				t.Fatalf("the temporary file was said to be left at %s although nothing kept it from being removed: %v", left.Path, err)
			}
			if got, _ := os.ReadFile(kept); string(got) != "old" {
				t.Fatalf("the kept file was disturbed: %q", got)
			}
			onlyEntry(t, dir, "kept")
		})
	}
}

func TestATemporaryThatCannotBeRemovedIsSaidWithItsPath(t *testing.T) {
	dir := t.TempDir()
	stuck := filepath.Join(dir, "stuck")
	if err := os.Mkdir(stuck, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stuck, "inside"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	taken := &fs.PathError{Op: "link", Path: filepath.Join(dir, "taken"), Err: fs.ErrExist}

	err := unstage(stuck, taken)
	var left *LeftoverError
	if !errors.As(err, &left) || left.Path != stuck {
		t.Fatalf("the failure does not say the temporary left at %s: %v", stuck, err)
	}
	if !errors.Is(err, fs.ErrExist) || !strings.HasPrefix(err.Error(), taken.Error()) {
		t.Fatalf("the failure that made the removal necessary is not said first: %v", err)
	}
	if !strings.Contains(err.Error(), stuck) {
		t.Fatalf("the failure does not name the path still there: %v", err)
	}
	if _, serr := os.Lstat(stuck); serr != nil {
		t.Fatalf("premise: the stand-in for the temporary is gone: %v", serr)
	}

	gone := filepath.Join(dir, "gone")
	if err := os.WriteFile(gone, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	err = unstage(gone, taken)
	if errors.As(err, &left) || !errors.Is(err, fs.ErrExist) {
		t.Fatalf("a temporary that was removed is said to be left, or its cause was lost: %v", err)
	}
	if _, serr := os.Lstat(gone); !errors.Is(serr, fs.ErrNotExist) {
		t.Fatalf("the temporary was not removed: %v", serr)
	}
}
