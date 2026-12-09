//go:build !windows

package fileperm

func isWindowsSymlinkPrivilegeNotHeld(error) bool { return false }
