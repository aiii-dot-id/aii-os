//go:build android || ios

package tools

const AccountHomeWarningScope = "neutral"

func defaultAccountHomeDir() (string, error) {
	return "", errAccountHomeUnavailable
}

func defaultWindowsVolumeLocality(string) windowsVolumeKind {
	return windowsVolumeUnknown
}
