//go:build windows

package fileperm

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func aNameTheSystemRefuses(t *testing.T, dir string) (string, error) {
	t.Helper()
	bad := filepath.Join(filepath.Dir(dir), "da*ta")
	name, err := windows.UTF16PtrFromString(longPath(bad))
	if err != nil {
		t.Fatal(err)
	}
	h, serr := windows.CreateFile(name, 0, shareAll, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if serr == nil {
		windows.CloseHandle(h)
	}
	if serr == nil || errors.Is(serr, windows.ERROR_FILE_NOT_FOUND) || errors.Is(serr, windows.ERROR_PATH_NOT_FOUND) {
		t.Fatalf("control: the decoy name %s did not make the case: opening it answered %v, and the test needs an error that is neither file-not-found nor path-not-found", bad, serr)
	}
	return bad, serr
}

func TestANameThatCouldNotBeAskedIsNotSaidAsMoved(t *testing.T) {
	t.Run("asked of the held folder", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "data")
		makeOpenDir(t, dir)
		h, err := holdDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer h.release()
		if err := h.stillNamed(); err != nil {
			t.Fatalf("control: the name as it was held does not lead to the held folder: %v", err)
		}
		bad, serr := aNameTheSystemRefuses(t, dir)
		h.path = bad
		err = h.stillNamed()
		if err == nil || errors.Is(err, ErrRootMoved) || errors.Is(err, ErrChangedDuringClose) {
			t.Fatalf("A NAME THAT COULD NOT BE ASKED (%v) WAS SAID AS MOVED OR CHANGED: %v", serr, err)
		}
		if !errors.Is(err, serr) || !strings.Contains(err.Error(), "could not be checked to see whether it still leads") {
			t.Fatalf("the answer does not carry the system's error %v and that the name could not be asked: %v", serr, err)
		}
	})
	t.Run("after the write", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "data")
		makeOpenDir(t, dir)
		bad, serr := aNameTheSystemRefuses(t, dir)
		prev := closeDir
		t.Cleanup(func() { closeDir = prev })
		closeDir = func(h *heldDir) error {
			err := prev(h)
			h.path = bad
			return err
		}
		changed, err := CloseOwnerOnlyDir(dir)
		if !changed || err == nil || errors.Is(err, ErrRootMoved) {
			t.Fatalf("AFTER THE WRITE A NAME THAT COULD NOT BE ASKED (%v) WAS SAID AS MOVED, OR NOT SAID: changed=%v err=%v; want true and an error that is not ErrRootMoved", serr, changed, err)
		}

		if !errors.Is(err, ErrNameNotAsked) || !errors.Is(err, serr) {
			t.Fatalf("the answer does not carry ErrNameNotAsked and the system's error %v: %v", serr, err)
		}
		type notShown interface{ ReadBackNotShown() bool }
		var m notShown
		if errors.As(err, &m) && m.ReadBackNotShown() {
			t.Fatalf("A NAME THAT COULD NOT BE ASKED AFTER A GOOD READ BACK IS SAID AS A READ BACK THAT WAS NOT SHOWN: %v", err)
		}
		if ok, err := IsOwnerOnlyDir(dir); err != nil || !ok {
			t.Fatalf("control: the folder is not closed (%v, %v)", ok, err)
		}
	})
	t.Run("a name that is not there is still said as moved", func(t *testing.T) {
		name, first, _ := throughAJunction(t)
		prev := closeDir
		t.Cleanup(func() { closeDir = prev })
		closeDir = func(h *heldDir) error {
			err := prev(h)
			if rerr := os.Remove(filepath.Dir(name)); rerr != nil {
				t.Fatalf("take the junction away: %v", rerr)
			}
			return err
		}
		changed, err := CloseOwnerOnlyDir(name)
		if !changed || !errors.Is(err, ErrRootMoved) {
			t.Fatalf("changed=%v err=%v; want true and ErrRootMoved: the name is not there", changed, err)
		}
		if ok, err := IsOwnerOnlyDir(first); err != nil || !ok {
			t.Fatalf("control: the folder that was held is not closed (%v, %v)", ok, err)
		}
	})
}

func TestTheNameIsAskedAfterAWriteWhoseReadBackFailed(t *testing.T) {
	name, first, second := throughAJunction(t)
	outside := t.TempDir()
	readBack := &os.PathError{Op: "read back", Path: name, Err: errors.New("refused for the test")}
	prev := closeDir
	t.Cleanup(func() { closeDir = prev })
	closeDir = func(h *heldDir) error {
		if err := prev(h); err != nil {
			t.Fatalf("control: the real platform close: %v", err)
		}
		leadTo(t, filepath.Dir(name), filepath.Dir(second))
		junctionTo(t, filepath.Join(first, "late"), outside)
		return writtenThen(readBack)
	}
	changed, err := CloseOwnerOnlyDir(name)
	if !changed || !errors.Is(err, readBack) {
		t.Fatalf("THE READ BACK'S OUTCOME WAS LOST: changed=%v err=%v; want true and %v", changed, err, readBack)
	}
	var pe *os.PathError
	if !errors.Is(err, ErrRootMoved) || !errors.As(err, &pe) {
		t.Fatalf("THE NAME WAS NOT ASKED AFTER A WRITE WHOSE READ BACK FAILED: err=%v; want it to carry ErrRootMoved as well", err)
	}
	if errors.Is(err, ErrLinkOrJunction) {
		t.Fatalf("what is inside was compared again although the read back did not show the folder closed: %v", err)
	}
	if ok, err := IsOwnerOnlyDir(first); err != nil || !ok {
		t.Fatalf("control: the folder that was held is not closed (%v, %v)", ok, err)
	}
}
