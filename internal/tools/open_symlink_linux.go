//go:build linux || android

package tools

import (
	"os"

	"golang.org/x/sys/unix"
)

func (d *listDir) readListSymlink(name string, _ os.FileInfo) (os.FileInfo, string, bool) {
	dirF, err := d.root.Open(".")
	if err != nil {
		return nil, "", false
	}
	defer dirF.Close()
	raw, err := dirF.SyscallConn()
	if err != nil {
		return nil, "", false
	}
	var symFD int
	var openErr error
	if err := raw.Control(func(fd uintptr) {
		symFD, openErr = unix.Openat(int(fd), name, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	}); err != nil || openErr != nil {
		return nil, "", false
	}
	f := os.NewFile(uintptr(symFD), name)
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Mode()&os.ModeSymlink == 0 {
		return nil, "", false
	}
	return st, readlinkHandle(f), true
}

func readlinkHandle(f *os.File) string {
	raw, err := f.SyscallConn()
	if err != nil {
		return ""
	}
	for size := 128; size <= 64*1024; size *= 2 {
		buf := make([]byte, size)
		var n int
		var rerr error
		if err := raw.Control(func(fd uintptr) {
			n, rerr = unix.Readlinkat(int(fd), "", buf)
		}); err != nil || rerr != nil {
			return ""
		}
		if n < len(buf) {
			return string(buf[:n])
		}
	}
	return ""
}
