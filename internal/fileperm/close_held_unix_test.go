//go:build !windows

package fileperm

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func swapIn(t *testing.T, dir, aside string) {
	t.Helper()
	if err := os.Rename(dir, aside); err != nil {
		t.Fatal(err)
	}
	makeOpenDir(t, dir)
}

func permOf(t *testing.T, path string) os.FileMode {
	t.Helper()
	st, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return st.Mode().Perm()
}

func TestAFolderReplacedBetweenTheReadAndTheWriteIsRefusedAndNeitherIsWritten(t *testing.T) {
	base := t.TempDir()
	dir, aside := filepath.Join(base, "data"), filepath.Join(base, "aside")
	makeOpenDir(t, dir)
	prev := afterTheRead
	t.Cleanup(func() { afterTheRead = prev })
	swapped := false
	afterTheRead = func() {
		if !swapped {
			swapped = true
			swapIn(t, dir, aside)
		}
	}
	n := countCloses(t, true)
	changed, err := CloseOwnerOnlyDir(dir)
	if !errors.Is(err, ErrChangedDuringClose) || changed || *n != 0 {
		t.Fatalf("changed=%v err=%v closes=%d; want false, ErrChangedDuringClose, 0", changed, err, *n)
	}
	for _, p := range []string{dir, aside} {
		if got := permOf(t, p); got != 0o750 {
			t.Fatalf("A FOLDER WAS WRITTEN BY A CLOSE THAT WAS REFUSED: %s is %o", p, got)
		}
	}
}

func TestTheWriteGoesToTheFolderThatWasReadNotToItsName(t *testing.T) {
	base := t.TempDir()
	dir, aside := filepath.Join(base, "data"), filepath.Join(base, "aside")
	makeOpenDir(t, dir)
	prev := closeDir
	t.Cleanup(func() { closeDir = prev })
	closeDir = func(h *heldDir) error {
		swapIn(t, dir, aside)
		return prev(h)
	}
	changed, err := CloseOwnerOnlyDir(dir)
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v; want true, nil: the folder that was read is closed", changed, err)
	}
	if got := permOf(t, dir); got != 0o750 {
		t.Fatalf("A FOLDER THAT WAS NEVER READ WAS WRITTEN: the one now at %s is %o, was 750", dir, got)
	}
	if got := permOf(t, aside); got != 0o700 {
		t.Fatalf("the folder that was read is %o after its close; want 700", got)
	}
}

func passes(t *testing.T, f func(pass int)) *int {
	t.Helper()
	n := new(int)
	prev := afterTheRead
	t.Cleanup(func() { afterTheRead = prev })
	afterTheRead = func() { *n++; f(*n) }
	return n
}

func TestAFolderLedAwayDuringTheFirstReadOnlyIsClosedOnTheSecond(t *testing.T) {
	base := t.TempDir()
	dir, aside := filepath.Join(base, "data"), filepath.Join(base, "aside")
	makeOpenDir(t, dir)
	n := passes(t, func(pass int) {
		switch pass {
		case 1:
			swapIn(t, dir, aside)
		case 2:
			if err := os.Remove(dir); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(aside, dir); err != nil {
				t.Fatal(err)
			}
		}
	})
	closes := countCloses(t, true)
	changed, err := CloseOwnerOnlyDir(dir)
	if err != nil || !changed || *n != 2 || *closes != 1 {
		t.Fatalf("changed=%v err=%v passes=%d closes=%d; want true, nil, 2, 1: a change during the first read only does not refuse the close", changed, err, *n, *closes)
	}
	if got := permOf(t, dir); got != 0o700 {
		t.Fatalf("the folder is %o after its close; want 700", got)
	}
}

func TestAFolderChangedDuringEveryReadIsRefusedAfterTheThird(t *testing.T) {
	base := t.TempDir()
	dir, aside := filepath.Join(base, "data"), filepath.Join(base, "aside")
	makeOpenDir(t, dir)
	n := passes(t, func(pass int) {
		if pass == 1 {
			swapIn(t, dir, aside)
		}
	})
	closes := countCloses(t, true)
	changed, err := CloseOwnerOnlyDir(dir)
	if !errors.Is(err, ErrChangedDuringClose) || changed || *n != 3 || *closes != 0 {
		t.Fatalf("changed=%v err=%v passes=%d closes=%d; want false, ErrChangedDuringClose, 3, 0", changed, err, *n, *closes)
	}
	for _, p := range []string{dir, aside} {
		if got := permOf(t, p); got != 0o750 {
			t.Fatalf("A FOLDER WAS WRITTEN BY A CLOSE THAT WAS REFUSED: %s is %o", p, got)
		}
	}
}

func TestAClosedFolderItsOwnerCannotReadIsLeftAsItIs(t *testing.T) {
	for _, mode := range []os.FileMode{0o300, 0o000} {
		dir := filepath.Join(t.TempDir(), "data")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(dir, 0o700) })
		n := countCloses(t, true)
		changed, err := CloseOwnerOnlyDir(dir)
		if err != nil || changed || *n != 0 {
			t.Fatalf("a closed folder of mode %o: changed=%v err=%v closes=%d; want false, nil, 0", mode, changed, err, *n)
		}
		if got := permOf(t, dir); got != mode {
			t.Fatalf("the folder's mode is %o; it was %o and is to be left as it is", got, mode)
		}
	}
}

func TestAnOpenFolderItsOwnerCannotReadIsRefusedNotWritten(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root opens a folder whatever its mode")
	}
	dir := filepath.Join(t.TempDir(), "data")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o350); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	n := countCloses(t, true)
	changed, err := CloseOwnerOnlyDir(dir)
	if err == nil || changed || *n != 0 {
		t.Fatalf("changed=%v err=%v closes=%d; want false, an error, 0", changed, err, *n)
	}
	if got := permOf(t, dir); got != 0o350 {
		t.Fatalf("the refused folder's mode is %o; it was 350", got)
	}
}
