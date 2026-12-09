//go:build windows

package dashboard

import (
	"errors"

	"golang.org/x/sys/windows"
)

func isAddrNotAvail(err error) bool {
	return errors.Is(err, windows.WSAEADDRNOTAVAIL)
}

func AddrNotAvailableErrorForTest() error {
	return windows.WSAEADDRNOTAVAIL
}
