//go:build !windows

package app

import (
	"errors"
	"syscall"
)

func dialRefused(err error) bool { return errors.Is(err, syscall.ECONNREFUSED) }
