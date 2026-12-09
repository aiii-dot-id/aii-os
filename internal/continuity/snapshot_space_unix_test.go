//go:build !windows

package continuity

import (
	"os"
	"syscall"
)

func allocatedFSBytes(info os.FileInfo, allocUnit int64) int64 {
	if sys, ok := info.Sys().(*syscall.Stat_t); ok && sys.Blocks > 0 {
		return sys.Blocks * 512
	}
	if info.IsDir() {
		return allocBytes(1, allocUnit)
	}
	return allocBytes(info.Size(), allocUnit)
}
