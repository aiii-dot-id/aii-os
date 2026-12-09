//go:build !windows

package fileperm

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestANameThatMovedBeforeTheWriteIsToldFromAChangeInsideOnUnix(t *testing.T) {
	for _, c := range []struct {
		name string

		move     func(t *testing.T, tmp, parent, dir string) string
		notAsked bool
		passes   int
	}{
		{"the name is gone", func(t *testing.T, tmp, parent, dir string) string {
			gone := filepath.Join(tmp, "gone")
			if err := os.Rename(dir, gone); err != nil {
				t.Fatal(err)
			}
			return gone
		}, false, closePasses},
		{"another folder is at the name", func(t *testing.T, tmp, parent, dir string) string {
			gone := filepath.Join(tmp, "gone")
			if err := os.Rename(dir, gone); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			return gone
		}, false, closePasses},
		{"the name could not be asked", func(t *testing.T, tmp, parent, dir string) string {

			gone := filepath.Join(tmp, "gone")
			if err := os.Rename(parent, gone); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Base(parent), parent); err != nil {
				t.Fatal(err)
			}
			return filepath.Join(gone, "data")
		}, true, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			tmp := t.TempDir()
			parent := filepath.Join(tmp, "p")
			dir := filepath.Join(parent, "data")
			if err := os.Mkdir(parent, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			prev := afterTheRead
			t.Cleanup(func() { afterTheRead = prev })
			passes, held := 0, ""
			afterTheRead = func() {
				if passes++; passes == 1 {
					held = c.move(t, tmp, parent, dir)
				}
			}
			changed, err := CloseOwnerOnlyDir(dir)
			if changed || err == nil || held == "" {
				t.Fatalf("control: changed=%v err=%v held=%q; want nothing written and an error", changed, err, held)
			}
			if c.notAsked {
				if !errors.Is(err, ErrNameNotAsked) || errors.Is(err, ErrChangedDuringClose) || errors.Is(err, ErrRootMoved) {
					t.Fatalf("A NAME THAT COULD NOT BE ASKED BEFORE THE WRITE WAS SAID AS A CHANGE OR AS MOVED, OR NOT SAID AS NOT ASKED: %v", err)
				}
			} else if !errors.Is(err, ErrRootMoved) {
				t.Fatalf("A NAME THAT MOVED BEFORE THE WRITE WAS NOT SAID AS MOVED, SO THE START SAYS IT AS SOMETHING INSIDE THAT CHANGED: %v", err)
			}
			if passes != c.passes {
				t.Fatalf("the folder was read %d times; want %d (a name that could not be asked is not read again)", passes, c.passes)
			}
			st, serr := os.Stat(held)
			if serr != nil || st.Mode().Perm() != 0o755 {
				t.Fatalf("THE FOLDER THAT WAS HELD WAS WRITTEN TO, OR IS NOT WHERE THE TEST PUT IT: %v, %v", st, serr)
			}
		})
	}
}
