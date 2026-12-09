//go:build !windows

package dashboard

import (
	"errors"
	"syscall"
)

func isAddrNotAvail(err error) bool {
	return errors.Is(err, syscall.EADDRNOTAVAIL)
}

func AddrNotAvailableErrorForTest() error {
	return syscall.EADDRNOTAVAIL
}
