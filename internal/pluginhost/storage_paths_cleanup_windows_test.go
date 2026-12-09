//go:build windows

package pluginhost

import (
	"errors"

	"golang.org/x/sys/windows"
)

func renameRefusedBySharingViolation(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}
