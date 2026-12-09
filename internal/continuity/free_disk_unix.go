//go:build !windows

package continuity

import (
	"fmt"
	"math"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

type volumeSpace struct {
	freeBytes int64
	allocUnit int64
	volID     string
}

func volumeSpaceAt(path string) (volumeSpace, error) {
	var fs unix.Statfs_t
	if err := unix.Statfs(path, &fs); err != nil {
		return volumeSpace{}, fmt.Errorf("statfs %s: %w", path, err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		return volumeSpace{}, fmt.Errorf("stat %s: %w", path, err)
	}
	sys, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return volumeSpace{}, fmt.Errorf("stat %s: unexpected system info %T", path, fi.Sys())
	}
	bsize := uint64(fs.Bsize)
	allocUnit := int64(fs.Bsize)
	if allocUnit < minVolumeAllocUnit {
		allocUnit = minVolumeAllocUnit
	}
	return volumeSpace{
		freeBytes: blocksToBytes(uint64(fs.Bavail), bsize),
		allocUnit: allocUnit,
		volID:     fmt.Sprintf("dev:%d", sys.Dev),
	}, nil
}

func blocksToBytes(blocks, size uint64) int64 {
	if size != 0 && blocks > math.MaxInt64/size {
		return math.MaxInt64
	}
	return int64(blocks * size)
}
