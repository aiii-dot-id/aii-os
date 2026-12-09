//go:build !unix

package packagefmt

import (
	"os"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
)

func openPackageForVerify(path string) (*os.File, error) {
	if st, err := os.Stat(path); err == nil && !st.Mode().IsRegular() {
		return nil, fail(ReasonEnvelopeMalformed, "open", "%s is not a regular file (%s)", path, st.Mode().Type())
	}
	f, err := atomicfile.Open(path)
	if err != nil {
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
