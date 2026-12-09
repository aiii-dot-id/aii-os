//go:build !windows

package browsertest

import (
	"fmt"
	"os"
)

func IsReparseOrSymlink(path string) (bool, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, os.ErrNotExist
		}
		return false, err
	}
	return fi.Mode()&os.ModeSymlink != 0, nil
}

func CurrentWindowsTokenProfile() (WindowsTokenProfile, error) {
	return WindowsTokenProfile{}, fmt.Errorf("Windows process token lookup is unavailable on non-Windows hosts")
}

func KnownProfileFolders() (map[string]string, error) { return nil, nil }
