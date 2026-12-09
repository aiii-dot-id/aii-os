//go:build darwin && !ios

package tools

import "os/user"

const AccountHomeWarningScope = "darwin"

func defaultAccountHomeDir() (string, error) {
	u, err := user.Current()
	if err != nil {
		return "", err
	}
	return u.HomeDir, nil
}

func defaultWindowsVolumeLocality(string) windowsVolumeKind {
	return windowsVolumeUnknown
}
