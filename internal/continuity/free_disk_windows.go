//go:build windows

package continuity

import (
	"fmt"
	"math"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var procGetDiskFreeSpaceW = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetDiskFreeSpaceW")

type volumeSpace struct {
	freeBytes int64
	allocUnit int64
	volID     string
}

func volumeSpaceAt(path string) (volumeSpace, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return volumeSpace{}, fmt.Errorf("volume path %s: %w", path, err)
	}
	var available, total, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(p, &available, &total, &totalFree); err != nil {
		return volumeSpace{}, fmt.Errorf("GetDiskFreeSpaceEx %s: %w", path, err)
	}
	volBuf := make([]uint16, max(len(path)+16, windows.MAX_PATH+1))
	if err := windows.GetVolumePathName(p, &volBuf[0], uint32(len(volBuf))); err != nil {
		return volumeSpace{}, fmt.Errorf("GetVolumePathName %s: %w", path, err)
	}
	volPath := windows.UTF16ToString(volBuf)
	var sectorsPerCluster, bytesPerSector, freeClusters, totalClusters uint32
	r1, _, callErr := procGetDiskFreeSpaceW.Call(
		uintptr(unsafe.Pointer(&volBuf[0])),
		uintptr(unsafe.Pointer(&sectorsPerCluster)),
		uintptr(unsafe.Pointer(&bytesPerSector)),
		uintptr(unsafe.Pointer(&freeClusters)),
		uintptr(unsafe.Pointer(&totalClusters)),
	)
	if r1 == 0 {
		return volumeSpace{}, fmt.Errorf("GetDiskFreeSpaceW %s: %w", volPath, callErr)
	}
	allocUnit := int64(sectorsPerCluster) * int64(bytesPerSector)
	if allocUnit < minVolumeAllocUnit {
		allocUnit = minVolumeAllocUnit
	}
	return volumeSpace{
		freeBytes: int64(min(available, math.MaxInt64)),
		allocUnit: allocUnit,
		volID:     strings.ToLower(volPath),
	}, nil
}
