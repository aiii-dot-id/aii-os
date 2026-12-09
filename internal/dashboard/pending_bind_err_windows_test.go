//go:build windows

package dashboard

import (
	"errors"
	"net"

	"golang.org/x/sys/windows"
)

func wrapAddrNotAvail() error {
	return &net.OpError{Op: "listen", Net: "tcp", Err: windows.WSAEADDRNOTAVAIL}
}

func wrapAddrInUse() error {
	return &net.OpError{Op: "listen", Net: "tcp", Err: windows.WSAEADDRINUSE}
}

func isAddrInUseErr(err error) bool {
	return errors.Is(err, windows.WSAEADDRINUSE)
}
