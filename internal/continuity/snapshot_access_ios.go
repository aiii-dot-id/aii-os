//go:build ios

package continuity

import "errors"

const snapshotStagingUnavailable = true

const dataFolderNotPrivate = "the data folder is open to other accounts or is not owned by this account"

func snapshotRootAccess(string) (bool, error) {
	return false, errors.New("snapshot capture requires a verified private root on ios")
}

func snapshotDestinationAccess(string) (bool, error) { return true, nil }
