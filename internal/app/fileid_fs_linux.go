//go:build linux || android

package app

import (
	"os"
	"syscall"
	"time"
)

func pathFSCTimeGran(path string) time.Duration {
	var sfs syscall.Statfs_t
	if err := syscall.Statfs(path, &sfs); err != nil {
		return 0
	}
	return linuxFSCTimeGran(uint64(sfs.Type))
}

func fileFSCTimeGran(f *os.File) time.Duration {
	if f == nil {
		return 0
	}
	var sfs syscall.Statfs_t
	if err := syscall.Fstatfs(int(f.Fd()), &sfs); err != nil {
		return 0
	}
	return linuxFSCTimeGran(uint64(sfs.Type))
}
