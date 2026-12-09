package fileperm

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAWriteThatHappenedBeforeItsReadBackFailedIsAnsweredAsChanged(t *testing.T) {
	for _, c := range []struct {
		name    string
		written bool
		failed  error
	}{
		{"the read back failed", true, &os.PathError{Op: "read back", Path: "the folder", Err: errors.New("refused for the test")}},
		{"the read back read the folder open", true, fmt.Errorf("%w: the folder, read back through what it was closed by", ErrNotOwnerOnly)},
		{"the write itself failed", false, &os.PathError{Op: "chmod", Path: "the folder", Err: errors.New("refused for the test")}},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "data")
			makeOpenDir(t, dir)
			prev, prevSettled := closeDir, settledDir
			t.Cleanup(func() { closeDir, settledDir = prev, prevSettled })
			closeDir = func(h *heldDir) error {
				if !c.written {
					return c.failed
				}
				if err := prev(h); err != nil {
					t.Fatalf("control: the real platform close: %v", err)
				}
				return writtenThen(c.failed)
			}
			compared := 0
			settledDir = func(h *heldDir) error { compared++; return prevSettled(h) }
			changed, err := CloseOwnerOnlyDir(dir)

			asked := 0
			if c.written {
				asked = 1
			}
			if !errors.Is(err, c.failed) || compared != asked {
				t.Fatalf("changed=%v err=%v comparisons after the write=%d; want the platform step's error and %d", changed, err, compared, asked)
			}
			closed, rerr := IsOwnerOnlyDir(dir)
			if rerr != nil || closed != c.written {
				t.Fatalf("control: the folder reads closed=%v (%v); want %v", closed, rerr, c.written)
			}
			if !c.written {
				if changed || !strings.HasPrefix(err.Error(), "close "+dir+" to other accounts: ") {
					t.Fatalf("changed=%v err=%v; want false and an error of the close: nothing was written", changed, err)
				}
				return
			}
			if !changed {
				t.Fatalf("A FOLDER WHOSE PERMISSIONS WERE WRITTEN WAS ANSWERED AS LEFT AS IT WAS (changed=false, err=%v)", err)
			}
			if !strings.HasPrefix(err.Error(), "read back "+dir+" after closing it: ") {
				t.Fatalf("err=%v; want it said as a read back after the close", err)
			}
		})
	}
}

func TestANameThatNoLongerLeadsToTheHeldFolderIsAClassOfItsOwn(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	makeOpenDir(t, dir)
	moved := &os.PathError{Op: "close", Path: dir, Err: ErrRootMoved}
	inside := &os.PathError{Op: "close", Path: filepath.Join(dir, "late"), Err: ErrChangedDuringClose}
	if !errors.Is(moved, ErrRootMoved) || !errors.Is(moved, ErrChangedDuringClose) {
		t.Fatalf("%v: want it both ErrRootMoved and ErrChangedDuringClose", moved)
	}
	if errors.Is(inside, ErrRootMoved) {
		t.Fatalf("AN ENTRY INSIDE THAT CHANGED WAS SAID AS A NAME THAT LEADS ELSEWHERE: %v", inside)
	}
	if got := moved.Error(); got != "close "+dir+": no longer leads to the folder that was held" {
		t.Fatalf("said as %q", got)
	}
	prev := settledDir
	t.Cleanup(func() { settledDir = prev })
	settledDir = func(h *heldDir) error { return moved }
	changed, err := CloseOwnerOnlyDir(dir)
	if !changed || !errors.Is(err, ErrRootMoved) {
		t.Fatalf("changed=%v err=%v; want true and ErrRootMoved", changed, err)
	}
	if closed, rerr := IsOwnerOnlyDir(dir); rerr != nil || !closed {
		t.Fatalf("control: the held folder does not read closed (%v, %v)", closed, rerr)
	}
}
