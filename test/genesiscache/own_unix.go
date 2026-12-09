//go:build !windows

package main

import (
	"os"
	"syscall"
)

func openOwnedPrivateFile(path string) (*os.File, os.FileInfo, bool) {
	f, err := os.OpenFile(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, false
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0o077 != 0 {
		_ = f.Close()
		return nil, nil, false
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok || sys.Uid != uint32(os.Geteuid()) {
		_ = f.Close()
		return nil, nil, false
	}
	return f, st, true
}
