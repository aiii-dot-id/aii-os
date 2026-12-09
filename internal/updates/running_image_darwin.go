//go:build darwin && !ios

package updates

import (
	"bytes"
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

const (
	darwinSysProcInfo         = 336
	darwinProcInfoCallPIDInfo = 2
	darwinProcPIDPathInfo     = 11
	darwinProcPIDPathMaxSize  = 4096
)

func parseDarwinPIDPath(buf []byte) (string, error) {
	nul := bytes.IndexByte(buf, 0)
	if nul < 0 {
		return "", fmt.Errorf("proc_pidpath returned unterminated path")
	}
	if nul == 0 {
		return "", fmt.Errorf("proc_pidpath returned empty path")
	}
	return string(buf[:nul]), nil
}

func osRunningImageMatchesTarget(tgt target) (bool, error) {
	if tgt.exe == "" {
		return false, fmt.Errorf("target executable path is empty")
	}
	var buf [darwinProcPIDPathMaxSize]byte
	_, _, errno := syscall.Syscall6(
		darwinSysProcInfo,
		darwinProcInfoCallPIDInfo,
		uintptr(os.Getpid()),
		darwinProcPIDPathInfo,
		0,
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
	)
	if errno != 0 {
		return false, fmt.Errorf("proc_pidpath: %w", errno)
	}
	livePath, err := parseDarwinPIDPath(buf[:])
	if err != nil {
		return false, err
	}
	liveInfo, err := os.Stat(livePath)
	if err != nil {
		return false, fmt.Errorf("stat live image %s: %w", livePath, err)
	}
	tgtInfo, err := os.Stat(tgt.exe)
	if err != nil {
		return false, fmt.Errorf("stat target executable %s: %w", tgt.exe, err)
	}
	return os.SameFile(liveInfo, tgtInfo), nil
}
