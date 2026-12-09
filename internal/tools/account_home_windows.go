//go:build windows

package tools

import (
	"os/user"

	"golang.org/x/sys/windows"
)

const AccountHomeWarningScope = "windows"

func defaultAccountHomeDir() (string, error) {
	u, err := user.Current()
	if err != nil {
		return "", err
	}
	return u.HomeDir, nil
}

func defaultWindowsVolumeLocality(path string) windowsVolumeKind {
	if path == "" {
		return windowsVolumeUnknown
	}
	if isWindowsRemotePath(path) {
		return windowsVolumeRemote
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return windowsVolumeUnknown
	}
	bufLen := uint32(len(path) + 16)
	if bufLen < 260 {
		bufLen = 260
	}
	buf := make([]uint16, bufLen)
	if err := windows.GetVolumePathName(p, &buf[0], bufLen); err != nil {
		return windowsVolumeUnknown
	}
	switch windows.GetDriveType(&buf[0]) {
	case windows.DRIVE_FIXED:
		return windowsVolumeLocal
	case windows.DRIVE_REMOTE:
		return windowsVolumeRemote
	default:
		return windowsVolumeUnknown
	}
}
