//go:build darwin || ios

package tools

import (
	"os"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

func openedAt(by *os.File) (string, error) {
	raw, err := by.SyscallConn()
	if err != nil {
		return "", err
	}
	var buf [unix.PathMax]byte
	var askErr error
	if err := raw.Control(func(fd uintptr) {
		askErr = fcntlPtr(fd, unix.F_GETPATH, unsafe.Pointer(&buf[0]))
	}); err != nil {
		return "", err
	}
	runtime.KeepAlive(&buf)
	if askErr != nil {
		return "", askErr
	}
	return unix.ByteSliceToString(buf[:]), nil
}

func fcntlPtr(fd uintptr, cmd int, arg unsafe.Pointer) error {
	_, _, errno := syscall_syscall(libc_tools_fcntl_trampoline_addr, fd, uintptr(cmd), uintptr(arg))
	runtime.KeepAlive(arg)
	if errno != 0 {
		return errno
	}
	return nil
}

//go:linkname syscall_syscall syscall.syscall
func syscall_syscall(fn, a1, a2, a3 uintptr) (r1, r2 uintptr, err syscall.Errno)

var libc_tools_fcntl_trampoline_addr uintptr

//go:cgo_import_dynamic libc_tools_fcntl fcntl "/usr/lib/libSystem.B.dylib"
