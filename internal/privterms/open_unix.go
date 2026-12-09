//go:build !windows

package privterms

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

var errWorktreeDir = errors.New("directory entry")

func openWorktreeRegular(rootFS *os.Root, nativeRel, displayRel string) (f *os.File, isSymlink bool, err error) {
	info, err := rootFS.Lstat(nativeRel)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, os.ErrNotExist
		}
		return nil, false, fmt.Errorf("refused: lstat %s: %w", displayRel, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, true, nil
	}
	if info.IsDir() {
		return nil, false, errWorktreeDir
	}
	if !info.Mode().IsRegular() {
		return nil, false, fmt.Errorf("refused: non-regular file %s (mode %s)", displayRel, info.Mode())
	}
	f, err = rootFS.OpenFile(nativeRel, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, os.ErrNotExist
		}
		return nil, false, fmt.Errorf("refused: open %s: %w", displayRel, err)
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, false, fmt.Errorf("refused: stat %s: %w", displayRel, err)
	}
	if !st.Mode().IsRegular() {
		_ = f.Close()
		return nil, false, fmt.Errorf("refused: non-regular file %s (mode %s)", displayRel, st.Mode())
	}
	if !os.SameFile(info, st) {
		_ = f.Close()
		return nil, false, fmt.Errorf("refused: path identity changed while opening %s", displayRel)
	}
	return f, false, nil
}
