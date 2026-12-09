//go:build !windows

package dashboard

import (
	"errors"
	"net"
	"syscall"
)

func wrapAddrNotAvail() error {
	return &net.OpError{Op: "listen", Net: "tcp", Err: syscall.EADDRNOTAVAIL}
}

func wrapAddrInUse() error {
	return &net.OpError{Op: "listen", Net: "tcp", Err: syscall.EADDRINUSE}
}

func isAddrInUseErr(err error) bool {
	return errors.Is(err, syscall.EADDRINUSE)
}
