//go:build !windows

package fileperm

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

func closeHeldDescriptorOf(t *testing.T, dir string) int {
	t.Helper()
	st, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("control: %v", err)
	}
	want := st.Sys().(*syscall.Stat_t)
	closed := 0
	for fd := 3; fd < 512; fd++ {
		var got unix.Stat_t
		if unix.Fstat(fd, &got) != nil || uint64(got.Dev) != uint64(want.Dev) || uint64(got.Ino) != uint64(want.Ino) {
			continue
		}
		if unix.Close(fd) == nil {
			closed++
		}
	}
	return closed
}

func TestAHeldFolderThatCannotBeReadBeforeTheWriteIsItsOwnClassAtBothReads(t *testing.T) {
	type heldMark interface{ HeldNotRead() bool }
	for _, c := range []struct {
		name string
		arm  func(t *testing.T, dir string, closed *int)
	}{
		{"the comparison's read of the held folder (heldDir.unchanged)", func(t *testing.T, dir string, closed *int) {
			prev := afterTheRead
			t.Cleanup(func() { afterTheRead = prev })
			afterTheRead = func() { *closed += closeHeldDescriptorOf(t, dir) }
		}},
		{"the platform step's read before its write (heldDir.close)", func(t *testing.T, dir string, closed *int) {
			prev := closeDir
			t.Cleanup(func() { closeDir = prev })
			closeDir = func(h *heldDir) error {
				if unix.Close(h.fd) == nil {
					*closed++
				}
				return prev(h)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "data")
			makeOpenDir(t, dir)
			closed := 0
			c.arm(t, dir, &closed)
			changed, err := CloseOwnerOnlyDir(dir)
			if closed != 1 {
				t.Fatalf("control: the held descriptor was closed %d times behind the close; want 1 (err=%v)", closed, err)
			}
			if changed || err == nil || !errors.Is(err, unix.EBADF) {
				t.Fatalf("control: changed=%v err=%v; want nothing written and the system's error of a descriptor that cannot be read", changed, err)
			}
			var m heldMark
			if !errors.As(err, &m) || !m.HeldNotRead() {
				t.Fatalf("A READ OF THE HELD FOLDER THAT FAILED BEFORE THE WRITE IS NOT ANSWERED AS ITS OWN CLASS: %v", err)
			}
			if errors.Is(err, ErrChangedDuringClose) || errors.Is(err, ErrRootMoved) || errors.Is(err, ErrNameNotAsked) || errors.Is(err, ErrOwnedByAnother) {
				t.Fatalf("A HELD FOLDER THAT COULD NOT BE READ WAS ANSWERED AS A CHANGE, AS THE NAME, OR AS ANOTHER ACCOUNT'S FOLDER: %v", err)
			}
			if ok, rerr := IsOwnerOnlyDir(dir); rerr != nil || ok {
				t.Fatalf("THE FOLDER WAS WRITTEN TO, OR COULD NOT BE READ AFTERWARDS: closed=%v, %v", ok, rerr)
			}
		})
	}
}
