//go:build darwin && !ios

package continuity

import (
	"errors"
	"os"
	"syscall"

	"github.com/ebitengine/purego"
	"golang.org/x/sys/unix"
)

const snapshotStagingUnavailable = false

const dataFolderNotPrivate = "the data folder is open to other accounts, is not owned by this account, or has an access control list set on it"

func snapshotRootAccess(path string) (bool, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return false, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return false, err
	}
	if st.Mode().Perm()&0077 != 0 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return false, nil
	}
	symbol, err := purego.Dlsym(purego.RTLD_DEFAULT, "fgetattrlist")
	if err != nil {
		return false, err
	}
	var readAttrs func(int32, *unix.Attrlist, *[3]uint32, uintptr, uint32) int32
	purego.RegisterFunc(&readAttrs, symbol)
	attrs := unix.Attrlist{Bitmapcount: unix.ATTR_BIT_MAP_COUNT, Commonattr: unix.ATTR_CMN_EXTENDED_SECURITY}

	var reply [3]uint32
	if readAttrs(int32(f.Fd()), &attrs, &reply, 12, unix.FSOPT_REPORT_FULLSIZE) != 0 {
		return false, errors.New("could not verify the directory’s macOS access control list")
	}
	return reply == [3]uint32{12, 8, 0}, nil
}

func snapshotDestinationAccess(string) (bool, error) { return true, nil }
