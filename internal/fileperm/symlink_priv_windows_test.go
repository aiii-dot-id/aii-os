//go:build windows

package fileperm

import (
	"errors"
	"syscall"
)

const winErrPrivilegeNotHeld syscall.Errno = 1314

func isWindowsSymlinkPrivilegeNotHeld(err error) bool {
	return errors.Is(err, winErrPrivilegeNotHeld)
}
