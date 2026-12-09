package fileperm

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func heldMarked(dir string, err error) bool {
	err = fmt.Errorf("inspect %s: %w", dir, err)
	var m interface{ HeldNotRead() bool }
	return errors.As(err, &m) && m.HeldNotRead()
}

func trusteeMarked(err error) bool {
	var m interface{ ProcessTrusteeNotRead() bool }
	return errors.As(err, &m) && m.ProcessTrusteeNotRead()
}

func openDirForR12(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "data")
	makeOpenDir(t, dir)
	return dir
}

func TestAFailedStatOfTheHeldHandleIsItsOwnClassOnWindows(t *testing.T) {
	dir := openDirForR12(t)
	prev := heldStat
	t.Cleanup(func() { heldStat = prev })
	heldStat = func(windows.Handle, *windows.ByHandleFileInformation) error { return windows.ERROR_INVALID_HANDLE }
	d, err := holdDir(dir)
	if d != nil {
		d.release()
	}
	if err == nil || !errors.Is(err, windows.ERROR_INVALID_HANDLE) {
		t.Fatalf("control: the seam's stat error is not what holdDir answered: %v", err)
	}
	if !heldMarked(dir, err) {
		t.Fatalf("A FAILED READ OF THE HELD FOLDER ON WINDOWS IS NOT ANSWERED AS ITS OWN CLASS (holdDir's stat of the held handle, heldir_windows.go:94-97 on r11): %v", err)
	}
	if errors.Is(err, ErrOwnedByAnother) || trusteeMarked(err) {
		t.Fatalf("holdDir's failed stat was answered as another account's folder or as the process's own trustee: %v", err)
	}
}

func TestAFailedFirstOwnerReadOfTheHeldFolderIsItsOwnClassOnWindows(t *testing.T) {
	dir := openDirForR12(t)
	prev := ownerThrough
	t.Cleanup(func() { ownerThrough = prev })
	ownerThrough = func(windows.Handle, string) ([]*windows.SID, error) {
		return nil, &os.PathError{Op: "read owner", Path: dir, Err: windows.ERROR_ACCESS_DENIED}
	}
	d, err := holdDir(dir)
	if d != nil {
		d.release()
	}
	if err == nil || !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Fatalf("control: the seam's owner-read error is not what holdDir answered: %v", err)
	}
	if !heldMarked(dir, err) {
		t.Fatalf("A FAILED READ OF THE HELD FOLDER ON WINDOWS IS NOT ANSWERED AS ITS OWN CLASS (holdDir's first owner read, heldir_windows.go:106-108 on r11): %v", err)
	}
	if errors.Is(err, ErrOwnedByAnother) || trusteeMarked(err) {
		t.Fatalf("holdDir's failed owner read was answered as another account's folder or as the process's own trustee: %v", err)
	}
}

func TestAFailedOwnerReadInTheCloseThroughTheHandleIsItsOwnClassOnWindows(t *testing.T) {
	dir := openDirForR12(t)
	d, err := holdDir(dir)
	if err != nil {
		t.Fatalf("control: the real holdDir: %v", err)
	}
	prev := ownerThrough
	t.Cleanup(func() { ownerThrough = prev })
	var first error
	ownerThrough = func(h windows.Handle, path string) ([]*windows.SID, error) {

		trusted, err := ownedThrough(h, path)
		first = err
		windows.CloseHandle(h)
		return trusted, err
	}
	err = d.close()
	d.handles = nil
	if first != nil {
		t.Fatalf("control: heldDir.close's own owner read failed before closeThrough was reached: %v", first)
	}
	if err == nil || !errors.Is(err, windows.ERROR_INVALID_HANDLE) {
		t.Fatalf("control: closeThrough's owner read on the closed handle did not fail as expected: %v", err)
	}
	var wrote afterTheWrite
	if errors.As(err, &wrote) {
		t.Fatalf("control: the answer says the permissions were written: %v", err)
	}
	if !heldMarked(dir, err) {
		t.Fatalf("A FAILED READ OF THE HELD FOLDER ON WINDOWS IS NOT ANSWERED AS ITS OWN CLASS (closeThrough's owner read, ownerdir_windows.go:141-143 on r11): %v", err)
	}
	if errors.Is(err, ErrOwnedByAnother) || trusteeMarked(err) {
		t.Fatalf("closeThrough's failed owner read was answered as another account's folder or as the process's own trustee: %v", err)
	}
}

func TestAFailedReadingOfTheHeldFoldersDescriptorIsItsOwnClassOnWindows(t *testing.T) {
	dir := openDirForR12(t)
	d, err := holdDir(dir)
	if err != nil {
		t.Fatalf("control: the real holdDir: %v", err)
	}
	t.Cleanup(d.release)
	if ok, err := d.ownerOnly(); err != nil || ok {
		t.Fatalf("control: the held open folder reads ok=%v err=%v; want false and no error", ok, err)
	}
	prev := heldDescriptor
	t.Cleanup(func() { heldDescriptor = prev })
	interp := errors.New("the descriptor could not be interpreted, for the test")
	heldDescriptor = func(*windows.SECURITY_DESCRIPTOR) (bool, error) { return false, interp }
	_, err = d.ownerOnly()
	if !errors.Is(err, interp) {
		t.Fatalf("control: the seam's interpretation error is not what ownerOnly answered: %v", err)
	}
	if !heldMarked(dir, err) {
		t.Fatalf("A FAILED READ OF THE HELD FOLDER ON WINDOWS IS NOT ANSWERED AS ITS OWN CLASS (ownerOnly's interpretation of the descriptor, heldir_windows.go:187 on r11): %v", err)
	}
	if errors.Is(err, ErrOwnedByAnother) || trusteeMarked(err) {
		t.Fatalf("ownerOnly's failed interpretation was answered as another account's folder or as the process's own trustee: %v", err)
	}
}

func TestAnotherAccountsFolderKeepsItsClassAtTheFirstOwnerReadOnWindows(t *testing.T) {
	dir := openDirForR12(t)
	prev := ownerThrough
	t.Cleanup(func() { ownerThrough = prev })
	ownerThrough = func(windows.Handle, string) ([]*windows.SID, error) { return nil, ErrOwnedByAnother }
	d, err := holdDir(dir)
	if d != nil {
		d.release()
	}
	if !errors.Is(err, ErrOwnedByAnother) {
		t.Fatalf("ANOTHER ACCOUNT'S FOLDER LOST ITS CLASS AT holdDir's FIRST OWNER READ: %v", err)
	}
	if heldMarked(dir, err) || trusteeMarked(err) {
		t.Fatalf("ANOTHER ACCOUNT'S FOLDER WAS MARKED AS A FAILED READ OR AS THE PROCESS'S OWN TRUSTEE: %v", err)
	}
}

func failProcessUser(t *testing.T) error {
	t.Helper()
	prev := processUser
	t.Cleanup(func() { processUser = prev })
	failed := errors.New("the process's own account could not be read, for the test")
	processUser = func() (*windows.Tokenuser, error) { return nil, failed }
	return failed
}

func TestTheProcessesOwnTrusteeNotReadAtTheHoldIsItsOwnClassOnWindows(t *testing.T) {
	dir := openDirForR12(t)
	failed := failProcessUser(t)
	d, err := holdDir(dir)
	if d != nil {
		d.release()
	}
	if !errors.Is(err, failed) {
		t.Fatalf("control: the seam's error is not what holdDir answered: %v", err)
	}
	if heldMarked(dir, err) || errors.Is(err, ErrOwnedByAnother) {
		t.Fatalf("THE PROCESS'S OWN TRUSTEE NOT READ WAS ANSWERED AS A FAILED READ OF THE HELD FOLDER OR AS ANOTHER ACCOUNT'S FOLDER (holdDir): %v", err)
	}
	if !trusteeMarked(err) {
		t.Fatalf("THE PROCESS'S OWN TRUSTEE NOT READ IS NOT ANSWERED AS ITS OWN CLASS (holdDir's first owner read, heldir_windows.go:106-108 on r11): %v", err)
	}
}

func TestTheProcessesOwnTrusteeNotReadInTheCloseIsItsOwnClassOnWindows(t *testing.T) {
	dir := openDirForR12(t)
	d, err := holdDir(dir)
	if err != nil {
		t.Fatalf("control: the real holdDir: %v", err)
	}
	t.Cleanup(d.release)
	failed := failProcessUser(t)
	err = d.close()
	if !errors.Is(err, failed) {
		t.Fatalf("control: the seam's error is not what heldDir.close answered: %v", err)
	}
	if heldMarked(dir, err) || errors.Is(err, ErrOwnedByAnother) {
		t.Fatalf("THE PROCESS'S OWN TRUSTEE NOT READ WAS ANSWERED AS A FAILED READ OF THE HELD FOLDER OR AS ANOTHER ACCOUNT'S FOLDER (heldDir.close, heldir_windows.go:198-205 on r11): %v", err)
	}
	if !trusteeMarked(err) {
		t.Fatalf("THE PROCESS'S OWN TRUSTEE NOT READ IS NOT ANSWERED AS ITS OWN CLASS (heldDir.close): %v", err)
	}
}
