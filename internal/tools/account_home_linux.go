//go:build linux && !android

package tools

import "os"

const AccountHomeWarningScope = "linux"

func defaultAccountHomeDir() (string, error) {
	f, err := os.Open("/etc/passwd")
	if err != nil {
		return "", err
	}
	defer f.Close()
	return accountHomeFromPasswd(f, os.Getuid())
}

func defaultWindowsVolumeLocality(string) windowsVolumeKind {
	return windowsVolumeUnknown
}
