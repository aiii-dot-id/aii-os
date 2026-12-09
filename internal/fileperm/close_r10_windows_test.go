package fileperm

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestTheRenameOfAHeldFolderIsRefusedOnWindows(t *testing.T) {
	tmp := t.TempDir()
	dir, gone := filepath.Join(tmp, "data"), filepath.Join(tmp, "gone")
	makeOpenDir(t, dir)
	prev := afterTheRead
	t.Cleanup(func() { afterTheRead = prev })
	tried, refused := 0, error(nil)
	afterTheRead = func() {
		if tried++; tried == 1 {
			refused = os.Rename(dir, gone)
		}
	}
	changed, err := CloseOwnerOnlyDir(dir)
	if tried == 0 {
		t.Fatalf("control: the close did not reach the comparison (changed=%v, %v)", changed, err)
	}
	if refused == nil {
		t.Fatalf("THE FOLDER WAS RENAMED WHILE THE CLOSE HELD IT: the rename was not refused (the close then answered changed=%v, %v)", changed, err)
	}
	if !errors.Is(refused, windows.ERROR_SHARING_VIOLATION) && !errors.Is(refused, windows.ERROR_ACCESS_DENIED) {
		t.Fatalf("THE RENAME OF A HELD FOLDER FAILED WITH SOMETHING OTHER THAN A SHARING REFUSAL OR ACCESS DENIED: %v", refused)
	}
	if _, serr := os.Lstat(gone); !errors.Is(serr, os.ErrNotExist) {
		t.Fatalf("something is at the name the folder was to be moved to (%v)", serr)
	}
	if !changed || err != nil {
		t.Fatalf("AFTER A RENAME THAT WAS REFUSED THE CLOSE DID NOT CLOSE THE FOLDER IT HELD: changed=%v, %v", changed, err)
	}
	if ok, rerr := IsOwnerOnlyDir(dir); rerr != nil || !ok {
		t.Fatalf("the folder does not read closed at its name (%v, %v)", ok, rerr)
	}
}
