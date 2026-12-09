//go:build !windows

package fileperm

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func makeOpenDir(t *testing.T, dir string) {
	t.Helper()
	if err := os.Mkdir(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if ok, err := IsOwnerOnlyDir(dir); err != nil || ok {
		t.Fatalf("control: %s reads as closed (%v, %v); the checks below would prove nothing", dir, ok, err)
	}
}

func TestClosingAnOpenFolderMakesIt0700(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	makeOpenDir(t, dir)
	changed, err := CloseOwnerOnlyDir(dir)
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	st, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o700 {
		t.Fatalf("mode %o after closing; want 700, as a birth makes it", st.Mode().Perm())
	}
}

func TestAFolderOfAnotherAccountIsNotClosed(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("giving a folder to another account needs root")
	}
	dir := filepath.Join(t.TempDir(), "data")
	makeOpenDir(t, dir)
	if err := os.Chown(dir, 65534, 65534); err != nil {
		t.Fatal(err)
	}
	changed, err := CloseOwnerOnlyDir(dir)
	if !errors.Is(err, ErrOwnedByAnother) || changed {
		t.Fatalf("changed=%v err=%v; want false, ErrOwnedByAnother", changed, err)
	}
	st, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o750 {
		t.Fatalf("the refused folder's mode changed to %o", st.Mode().Perm())
	}
}

func TestAClosedFolderOfAnotherAccountIsRefusedNotTakenAsClosed(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("giving a folder to another account needs root")
	}
	dir := filepath.Join(t.TempDir(), "data")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(dir, 65534, 65534); err != nil {
		t.Fatal(err)
	}
	if ok, err := IsOwnerOnlyDir(dir); err != nil || !ok {
		t.Fatalf("control: the foreign 0700 folder does not read as owner-only by mode (%v, %v); the check below would prove nothing", ok, err)
	}
	changed, err := CloseOwnerOnlyDir(dir)
	if !errors.Is(err, ErrOwnedByAnother) || changed {
		t.Fatalf("changed=%v err=%v; want false, ErrOwnedByAnother", changed, err)
	}
}
