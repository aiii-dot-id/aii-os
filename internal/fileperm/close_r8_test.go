package fileperm

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNeitherTheReadBackNorTheNameIsLostWhenBothAreReturned(t *testing.T) {
	readBack := &os.PathError{Op: "read back", Path: "the folder", Err: errors.New("refused for the test")}
	readOpen := fmt.Errorf("%w: the folder, read back through what it was closed by", ErrNotOwnerOnly)
	for _, c := range []struct {
		name string

		written   error
		unwritten bool
		back      error
		moved     bool
	}{
		{"the platform step's read back failed and the name moved", readBack, false, readBack, true},
		{"the platform step read the folder open and the name moved", readOpen, false, ErrNotOwnerOnly, true},
		{"the read back after the step did not read the required shape and the name moved", nil, true, ErrNotOwnerOnly, true},
		{"the platform step's read back failed and the name still leads there", readBack, false, readBack, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "data")
			makeOpenDir(t, dir)
			prev, prevSettled := closeDir, settledDir
			t.Cleanup(func() { closeDir, settledDir = prev, prevSettled })
			closeDir = func(h *heldDir) error {
				if c.unwritten {
					return nil
				}
				if err := prev(h); err != nil {
					t.Fatalf("control: the real platform close: %v", err)
				}
				return writtenThen(c.written)
			}
			asked := 0
			settledDir = func(*heldDir) error {
				asked++
				if !c.moved {
					return nil
				}
				return &os.PathError{Op: "close", Path: dir, Err: ErrRootMoved}
			}
			changed, err := CloseOwnerOnlyDir(dir)
			if !changed || asked != 1 {
				t.Fatalf("THE NAME WAS NOT ASKED AFTER A WRITE WHOSE READ BACK DID NOT SHOW THE FOLDER CLOSED: changed=%v, asked %d times, want true and once; err=%v", changed, asked, err)
			}
			if !errors.Is(err, c.back) {
				t.Fatalf("THE READ BACK'S OUTCOME WAS LOST: err=%v; want it to carry %v", err, c.back)
			}
			var pe *os.PathError
			if c.moved && (!errors.Is(err, ErrRootMoved) || !errors.As(err, &pe)) {
				t.Fatalf("THE NAME'S OUTCOME WAS LOST: err=%v; want it to carry ErrRootMoved as well", err)
			}
			if !c.moved && errors.Is(err, ErrRootMoved) {
				t.Fatalf("a name that still leads to the folder was said as moved: %v", err)
			}
		})
	}
}

func TestAShapeThatDidNotReadBackAfterTheWriteIsNotSaidOpenToOtherAccounts(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	makeOpenDir(t, dir)
	prev := closeDir
	t.Cleanup(func() { closeDir = prev })
	closeDir = func(*heldDir) error { return nil }
	changed, err := CloseOwnerOnlyDir(dir)
	if !changed || !errors.Is(err, ErrNotOwnerOnly) {
		t.Fatalf("control: changed=%v err=%v; want true and ErrNotOwnerOnly", changed, err)
	}
	if strings.Contains(err.Error(), "not found closed to other accounts") {
		t.Fatalf("A SHAPE THAT DID NOT READ BACK AFTER THE WRITE WAS SAID OPEN TO OTHER ACCOUNTS, WHICH WAS NOT SEEN: %v", err)
	}
	if !strings.Contains(err.Error(), "the required permissions did not read back: "+dir+", read back after closing it") {
		t.Fatalf("the answer does not say that the required permissions did not read back: %v", err)
	}
}
