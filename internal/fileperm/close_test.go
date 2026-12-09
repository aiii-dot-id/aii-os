package fileperm

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func countCloses(t *testing.T, real bool) *int {
	t.Helper()
	n := new(int)
	prev := closeDir
	t.Cleanup(func() { closeDir = prev })
	closeDir = func(h *heldDir) error {
		*n++
		if real {
			return prev(h)
		}
		return nil
	}
	return n
}

func TestAClosedFolderIsLeftAsItIs(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	if err := MkdirOwnerOnly(dir); err != nil {
		t.Fatal(err)
	}
	n := countCloses(t, true)
	changed, err := CloseOwnerOnlyDir(dir)
	if err != nil || changed || *n != 0 {
		t.Fatalf("a closed folder: changed=%v err=%v closes=%d; want false, nil, 0", changed, err, *n)
	}
}

func TestALinkToAnOpenFolderIsNotClosed(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "elsewhere")
	makeOpenDir(t, target)
	link := filepath.Join(base, "data")
	if err := os.Symlink(target, link); err != nil {
		if isWindowsSymlinkPrivilegeNotHeld(err) {
			t.Skipf("a symbolic link cannot be made here without the symbolic-link privilege: %v", err)
		}
		t.Fatalf("make the link: %v", err)
	}
	n := countCloses(t, true)
	if _, err := CloseOwnerOnlyDir(link); err == nil {
		t.Fatal("a link was accepted as the folder to close")
	}
	if *n != 0 {
		t.Fatalf("the platform close ran %d times for a link", *n)
	}
	if ok, err := IsOwnerOnlyDir(target); err != nil || ok {
		t.Fatalf("the link's target was closed: %v %v", ok, err)
	}
}

func TestAFileIsNotClosedAsAFolder(t *testing.T) {
	f := filepath.Join(t.TempDir(), "data")
	if err := os.WriteFile(f, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	n := countCloses(t, true)
	if _, err := CloseOwnerOnlyDir(f); err == nil || *n != 0 {
		t.Fatalf("a file: err=%v closes=%d; want a refusal and no close", err, *n)
	}
}

func TestAFolderStillOpenAfterTheCloseIsSaid(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	makeOpenDir(t, dir)
	n := countCloses(t, false)
	changed, err := CloseOwnerOnlyDir(dir)
	if *n != 1 || !changed || !errors.Is(err, ErrNotOwnerOnly) {
		t.Fatalf("closes=%d changed=%v err=%v; want 1, true, ErrNotOwnerOnly", *n, changed, err)
	}
}

func TestTheFolderIsComparedOnceMoreAfterThePermissionsLand(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	makeOpenDir(t, dir)
	closes := countCloses(t, true)
	prev := settledDir
	t.Cleanup(func() { settledDir = prev })
	asked, closedWhenAsked := 0, false
	settledDir = func(h *heldDir) error {
		asked++
		closedWhenAsked, _ = h.ownerOnly()
		if *closes != 1 {
			t.Errorf("the comparison after the write was made after %d closes; want 1", *closes)
		}
		return &os.PathError{Op: "close", Path: filepath.Join(dir, "late"), Err: ErrLinkOrJunction}
	}
	changed, err := CloseOwnerOnlyDir(dir)
	if asked != 1 || !closedWhenAsked {
		t.Fatalf("the comparison after the write: made %d times, the folder closed by then: %v; want 1, true", asked, closedWhenAsked)
	}
	if !changed || !errors.Is(err, ErrLinkOrJunction) {
		t.Fatalf("changed=%v err=%v; want true and what the comparison found", changed, err)
	}

	asked = 0
	if changed, err := CloseOwnerOnlyDir(dir); changed || err != nil || asked != 0 {
		t.Fatalf("a closed folder: changed=%v err=%v comparisons=%d; want false, nil, 0", changed, err, asked)
	}
}
