//go:build windows

package app

import (
	"errors"

	"golang.org/x/sys/windows"
)

func dialRefused(err error) bool { return errors.Is(err, windows.WSAECONNREFUSED) }
