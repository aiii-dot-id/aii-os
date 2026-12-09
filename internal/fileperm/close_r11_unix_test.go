//go:build !windows

package fileperm

import (
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestAReadOfTheHeldFolderAfterItsOwnerCheckIsItsOwnClass(t *testing.T) {
	type heldMark interface{ HeldNotRead() bool }
	dir := filepath.Join(t.TempDir(), "data")
	makeOpenDir(t, dir)
	h, err := holdDir(dir)
	if err != nil {
		t.Fatalf("control: the real holdDir: %v", err)
	}
	if ok, err := h.ownerOnly(); err != nil || ok {
		t.Fatalf("control: the held open folder reads ok=%v err=%v; want false and no error before the descriptor is closed", ok, err)
	}
	if err := unix.Close(h.fd); err != nil {
		t.Fatalf("control: close the held descriptor behind the read: %v", err)
	}
	_, err = h.ownerOnly()
	h.closedUnread = true
	if err == nil || !errors.Is(err, unix.EBADF) {
		t.Fatalf("control: err=%v; want the system's error of a descriptor that cannot be read", err)
	}

	err = fmt.Errorf("inspect %s: %w", dir, err)
	var m heldMark
	if !errors.As(err, &m) || !m.HeldNotRead() {
		t.Fatalf("A READ OF THE HELD FOLDER AFTER ITS OWNER CHECK IS NOT ANSWERED AS ITS OWN CLASS: %v", err)
	}
	if errors.Is(err, ErrOwnedByAnother) || errors.Is(err, ErrChangedDuringClose) || errors.Is(err, ErrRootMoved) || errors.Is(err, ErrNameNotAsked) {
		t.Fatalf("A HELD FOLDER THAT COULD NOT BE READ WAS ANSWERED AS ANOTHER ACCOUNT'S FOLDER, A CHANGE OR THE NAME: %v", err)
	}
}
