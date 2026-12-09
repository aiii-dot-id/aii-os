//go:build darwin || ios

package app

import (
	"os"
	"syscall"
	"time"
)

func darwinFSTypeName(raw [16]int8) string {
	var b [16]byte
	n := 0
	for n < len(raw) && raw[n] != 0 {
		b[n] = byte(raw[n])
		n++
	}
	return string(b[:n])
}

func pathFSCTimeGran(path string) time.Duration {
	var sfs syscall.Statfs_t
	if err := syscall.Statfs(path, &sfs); err != nil {
		return 0
	}
	return darwinFSCTimeGran(darwinFSTypeName(sfs.Fstypename))
}

func fileFSCTimeGran(f *os.File) time.Duration {
	if f == nil {
		return 0
	}
	var sfs syscall.Statfs_t
	if err := syscall.Fstatfs(int(f.Fd()), &sfs); err != nil {
		return 0
	}
	return darwinFSCTimeGran(darwinFSTypeName(sfs.Fstypename))
}
