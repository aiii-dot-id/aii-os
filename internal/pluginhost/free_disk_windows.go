//go:build windows

package pluginhost

import (
	"math"

	"golang.org/x/sys/windows"
)

func freeDiskAt(path string) (free, total int64, err error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, 0, err
	}
	var available, size, unused uint64
	if err := windows.GetDiskFreeSpaceEx(p, &available, &size, &unused); err != nil {
		return 0, 0, err
	}
	return int64(min(available, math.MaxInt64)), int64(min(size, math.MaxInt64)), nil
}
