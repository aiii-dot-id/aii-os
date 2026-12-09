//go:build windows

package continuity

import "os"

func allocatedFSBytes(info os.FileInfo, allocUnit int64) int64 {
	if info.IsDir() {
		return allocBytes(1, allocUnit)
	}
	return allocBytes(info.Size(), allocUnit)
}
