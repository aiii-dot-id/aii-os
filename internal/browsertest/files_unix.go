//go:build !windows

package browsertest

import (
	"fmt"
	"sync"
	"syscall"
)

const OpenFiles = 65536

func RaiseOpenFiles() string { return raiseOpenFiles() }

var raiseOpenFiles = sync.OnceValue(func() string {
	var limit syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &limit); err != nil {
		return fmt.Sprintf("the limit on a browser's open files could not be read: %v", err)
	}
	limit.Cur = max(limit.Cur, min(OpenFiles, limit.Max))
	if err := syscall.Setrlimit(syscall.RLIMIT_NOFILE, &limit); err != nil {
		return fmt.Sprintf("the limit on a browser's open files could not be set: %v", err)
	}
	if limit.Cur < OpenFiles {
		return fmt.Sprintf("a browser may hold only %d open files", limit.Cur)
	}
	return ""
})
