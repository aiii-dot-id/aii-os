//go:build unix

package packagefmt

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
)

func openPackageForVerify(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			if st, serr := os.Stat(path); serr == nil && !st.Mode().IsRegular() {
				return nil, fail(ReasonEnvelopeMalformed, "open", "%s is not a regular file (%s)", path, st.Mode().Type())
			}
		}
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	if !st.Mode().IsRegular() {
		f.Close()
		return nil, fail(ReasonEnvelopeMalformed, "open", "%s is not a regular file (%s)", path, st.Mode().Type())
	}
	return f, nil
}
