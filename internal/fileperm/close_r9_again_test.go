//go:build !windows

package fileperm

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestAfterANameThatMovedASecondCloseGoesByWhatIsAtTheNameThen(t *testing.T) {
	for _, c := range []struct {
		name            string
		again, replaced bool
	}{
		{"the name holds at the second close and leads to another open folder", false, true},
		{"the name moves again during the second close", true, true},
		{"nothing is at the name at the second close", false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			tmp := t.TempDir()
			dir := filepath.Join(tmp, "data")
			makeOpenDir(t, dir)
			prev := afterTheRead
			t.Cleanup(func() { afterTheRead = prev })
			moves, move := 0, false
			afterTheRead = func() {
				if !move {
					return
				}
				move = false
				moves++
				if err := os.Rename(dir, filepath.Join(tmp, fmt.Sprintf("gone%d", moves))); err != nil {
					t.Fatalf("control: the folder could not be moved while it was held: %v", err)
				}
				if c.replaced {
					makeOpenDir(t, dir)
				}
			}
			move = true
			changed, err := CloseOwnerOnlyDir(dir)
			if changed || !errors.Is(err, ErrChangedDuringClose) || moves != 1 {
				t.Fatalf("control: the first close did not answer that nothing was written because the name moved: changed=%v, moves=%d, %v", changed, moves, err)
			}
			move = c.again
			changed, err = CloseOwnerOnlyDir(dir)
			switch {
			case c.again:
				if changed || !errors.Is(err, ErrChangedDuringClose) {
					t.Fatalf("WHILE THE NAME KEEPS MOVING A SECOND CLOSE DID NOT ANSWER AS THE FIRST: changed=%v, %v", changed, err)
				}
			case !c.replaced:
				if changed || !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("WITH NOTHING AT THE NAME A SECOND CLOSE DID NOT ANSWER THAT NOTHING IS THERE: changed=%v, %v", changed, err)
				}
			default:
				if ok, rerr := IsOwnerOnlyDir(dir); !changed || err != nil || rerr != nil || !ok {
					t.Fatalf("A SECOND CLOSE, WITH THE NAME HOLDING, DID NOT CLOSE WHAT IS AT THE NAME: changed=%v, %v; closed=%v, %v", changed, err, ok, rerr)
				}
			}
			if ok, rerr := IsOwnerOnlyDir(filepath.Join(tmp, "gone1")); rerr != nil || ok {
				t.Fatalf("THE FOLDER THE FIRST CLOSE HELD WAS CLOSED BY THE SECOND, OR COULD NOT BE READ: closed=%v, %v", ok, rerr)
			}
		})
	}
}
