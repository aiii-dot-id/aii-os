package continuity

import "github.com/aiii-dot-id/aii-os/internal/fileperm"

const snapshotStagingUnavailable = false

const dataFolderNotPrivate = "the data folder does not have the protected permissions backups need: its permissions must not come from its parent folder, must admit no one but this account, SYSTEM and Administrators, one of whom must own it, and must give this account access that passes to the files and folders inside it"

func snapshotRootAccess(path string) (bool, error) { return fileperm.IsOwnerOnlyDir(path) }

func snapshotDestinationAccess(path string) (bool, error) { return fileperm.IsClosedToOthers(path) }
