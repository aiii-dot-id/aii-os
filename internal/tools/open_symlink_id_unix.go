//go:build unix && !darwin && !freebsd && !netbsd

package tools

import (
	"os"
	"syscall"
)

func symlinkIdentity(st os.FileInfo) (symlinkID, bool) {
	if st == nil {
		return symlinkID{}, false
	}
	raw, ok := st.Sys().(*syscall.Stat_t)
	if !ok || raw == nil {
		return symlinkID{}, false
	}
	return symlinkID{
		dev:       uint64(raw.Dev),
		ino:       uint64(raw.Ino),
		ctimeSec:  int64(raw.Ctim.Sec),
		ctimeNsec: int64(raw.Ctim.Nsec),
		hasBirth:  false,
		mode:      uint32(raw.Mode),
		size:      int64(raw.Size),
	}, true
}
