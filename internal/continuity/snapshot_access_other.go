//go:build !darwin && !windows

package continuity

import (
	"os"
	"syscall"
)

const snapshotStagingUnavailable = false

const dataFolderNotPrivate = "the data folder is open to other accounts or is not owned by this account"

func snapshotRootAccess(path string) (bool, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return false, err
	}
	return st.IsDir() && st.Mode().Perm()&0077 == 0 && st.Sys().(*syscall.Stat_t).Uid == uint32(os.Geteuid()), nil
}

func snapshotDestinationAccess(string) (bool, error) { return true, nil }
