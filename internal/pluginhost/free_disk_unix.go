//go:build (linux && !android) || (darwin && !ios)

package pluginhost

import (
	"math"

	"golang.org/x/sys/unix"
)

func freeDiskAt(path string) (free, total int64, err error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return 0, 0, err
	}
	return bytesOf(uint64(st.Bavail), uint64(st.Bsize)), bytesOf(uint64(st.Blocks), uint64(st.Bsize)), nil
}

func bytesOf(blocks, size uint64) int64 {
	if size != 0 && blocks > math.MaxInt64/size {
		return math.MaxInt64
	}
	return int64(blocks * size)
}
