//go:build linux && !android

package install

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
)

var runtimeNames = []string{"user", "user.control", "transient", "generator", "generator.early", "generator.late"}

func unitDirsUnder(t *testing.T, rt string, owner func(string) (uint32, error)) (home string, dirs []string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SUDO_USER", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_RUNTIME_DIR", rt)
	if owner != nil {
		prev := runtimeDirOwner
		t.Cleanup(func() { runtimeDirOwner = prev })
		runtimeDirOwner = owner
	}
	dirs, err := userUnitDirs()
	if err != nil {
		t.Fatal(err)
	}
	return home, dirs
}

func ownDirsNamed(t *testing.T, home string, dirs []string) {
	t.Helper()
	for _, dir := range []string{
		filepath.Join(home, ".config", "systemd", "user"), filepath.Join(home, ".config", "systemd", "user.control"),
		filepath.Join(home, ".local", "share", "systemd", "user"),
	} {
		if !slices.Contains(dirs, dir) {
			t.Fatalf("the account's unit directory %s is not named: %v", dir, dirs)
		}
	}
}

func runtimeNamed(rt string, dirs []string) (n int) {
	for _, name := range runtimeNames {
		if slices.Contains(dirs, filepath.Join(rt, "systemd", name)) {
			n++
		}
	}
	return n
}

func TestARuntimeDirectoryOfAnotherAccountNamesNoUnitDirectory(t *testing.T) {
	rt := filepath.Join(t.TempDir(), "anothers")
	home, dirs := unitDirsUnder(t, rt, func(string) (uint32, error) { return uint32(os.Geteuid()) + 1, nil })
	if n := runtimeNamed(rt, dirs); n != 0 {
		t.Fatalf("%d of the six unit directories of another account's runtime directory are named: %v", n, dirs)
	}
	ownDirsNamed(t, home, dirs)
	if len(dirs) != 3 {
		t.Fatalf("want the three directories that hang on no runtime directory, got %v", dirs)
	}
}

func TestTheAccountsOwnRuntimeDirectoryNamesItsUnitDirectories(t *testing.T) {
	rt := filepath.Join(t.TempDir(), "own")
	home, dirs := unitDirsUnder(t, rt, func(string) (uint32, error) { return uint32(os.Geteuid()), nil })
	if n := runtimeNamed(rt, dirs); n != 6 {
		t.Fatalf("%d of the six unit directories of the account's own runtime directory are named: %v", n, dirs)
	}
	ownDirsNamed(t, home, dirs)
}

func TestARuntimeDirectoryThatCannotBeAskedWhoseItIsStillNamesItsUnitDirectories(t *testing.T) {
	for _, c := range []struct {
		name  string
		owner func(string) (uint32, error)
	}{
		{"not made, by the stat itself", nil},
		{"not made", func(dir string) (uint32, error) { return 0, &fs.PathError{Op: "stat", Path: dir, Err: syscall.ENOENT} }},
		{"may not be searched", func(dir string) (uint32, error) { return 0, &fs.PathError{Op: "stat", Path: dir, Err: syscall.EACCES} }},
		{"an error of the device", func(dir string) (uint32, error) { return 0, &fs.PathError{Op: "stat", Path: dir, Err: syscall.EIO} }},
		{"names no owner", func(string) (uint32, error) { return 0, errors.New("the stat names no owner") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			rt := filepath.Join(t.TempDir(), "run")
			home, dirs := unitDirsUnder(t, rt, c.owner)
			if n := runtimeNamed(rt, dirs); n != 6 {
				t.Fatalf("%d of the six unit directories are named where whose the runtime directory is could not be asked: %v", n, dirs)
			}
			ownDirsNamed(t, home, dirs)
		})
	}
}

func TestARootOwnedRuntimeDirectoryAnotherAccountCannotListNamesNoUnitDirectory(t *testing.T) {
	uid := os.Geteuid()
	rt := os.Getenv("AII_TEST_ROOT_OWNED_DIR")
	if !filepath.IsAbs(rt) {
		rt = "/proc/1/fd"
	}
	if uid == 0 {
		t.Skipf("NOT RUN as uid %d: root owns %s and can list it, so nothing here is another account's", uid, rt)
	}
	st, err := os.Stat(rt)
	if err != nil {
		t.Skipf("NOT RUN as uid %d: no stat of %s: %v", uid, rt, err)
	}
	if sys, ok := st.Sys().(*syscall.Stat_t); !ok || sys.Uid != 0 {
		t.Skipf("NOT RUN as uid %d: %s is not root's", uid, rt)
	}
	if _, err := os.ReadDir(rt); err == nil {
		t.Skipf("NOT RUN as uid %d: %s can be listed by this account", uid, rt)
	}
	home, dirs := unitDirsUnder(t, rt, nil)
	if n := runtimeNamed(rt, dirs); n != 0 {
		t.Fatalf("as uid %d, %d of the six unit directories under root's %s, which this account cannot list, are named: %v", uid, n, rt, dirs)
	}
	ownDirsNamed(t, home, dirs)
	t.Logf("RAN as uid %d against %s (owner 0, not listable by this account): none of the six named", uid, rt)
}
