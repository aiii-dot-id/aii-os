package fileperm

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

type heldReadMark interface{ HeldNotRead() bool }

func heldForR11(t *testing.T) (*heldDir, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "data")
	makeOpenDir(t, dir)
	d, err := holdDir(dir)
	if err != nil {
		t.Fatalf("control: the real holdDir: %v", err)
	}
	return d, dir
}

func closeHeldHandle(t *testing.T, d *heldDir) {
	t.Helper()
	if err := windows.CloseHandle(d.folders[0].h); err != nil {
		t.Fatalf("control: close the held handle behind the read: %v", err)
	}
	d.handles = nil
}

func assertHeldNotRead(t *testing.T, dir string, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("control: the read of the held folder did not fail")
	}

	err = fmt.Errorf("inspect %s: %w", dir, err)
	var m heldReadMark
	if !errors.As(err, &m) || !m.HeldNotRead() {
		t.Fatalf("A FAILED READ OF THE HELD FOLDER ON WINDOWS IS NOT ANSWERED AS ITS OWN CLASS: %v", err)
	}
	if errors.Is(err, ErrOwnedByAnother) || errors.Is(err, ErrChangedDuringClose) || errors.Is(err, ErrRootMoved) || errors.Is(err, ErrNameNotAsked) {
		t.Fatalf("A HELD FOLDER THAT COULD NOT BE READ WAS ANSWERED AS ANOTHER ACCOUNT'S FOLDER, A CHANGE OR THE NAME: %v", err)
	}
}

func TestAFailedReadOfTheHeldFoldersPermissionsIsItsOwnClassOnWindows(t *testing.T) {
	d, dir := heldForR11(t)
	if ok, err := d.ownerOnly(); err != nil || ok {
		d.release()
		t.Fatalf("control: the held open folder reads ok=%v err=%v; want false and no error", ok, err)
	}
	closeHeldHandle(t, d)
	_, err := d.ownerOnly()
	assertHeldNotRead(t, dir, err)
}

func TestAFailedReadOfTheHeldFoldersOwnerIsItsOwnClassOnWindows(t *testing.T) {
	d, dir := heldForR11(t)
	t.Cleanup(d.release)
	prev := ownerThrough
	t.Cleanup(func() { ownerThrough = prev })

	ownerThrough = func(windows.Handle, string) ([]*windows.SID, error) { return nil, ErrOwnedByAnother }
	err := d.close()
	var m heldReadMark
	if !errors.Is(err, ErrOwnedByAnother) || (errors.As(err, &m) && m.HeldNotRead()) {
		t.Fatalf("control: another account's folder answered %v; want ErrOwnedByAnother alone", err)
	}
	ownerThrough = func(windows.Handle, string) ([]*windows.SID, error) {
		return nil, &os.PathError{Op: "read owner", Path: dir, Err: windows.ERROR_INVALID_HANDLE}
	}
	err = d.close()
	if !errors.Is(err, windows.ERROR_INVALID_HANDLE) {
		t.Fatalf("control: the seam's error is not carried: %v", err)
	}
	assertHeldNotRead(t, dir, err)
}

func TestAFailedListingOfTheHeldFolderIsItsOwnClassOnWindows(t *testing.T) {
	d, dir := heldForR11(t)
	closeHeldHandle(t, d)
	assertHeldNotRead(t, dir, d.account())
}
