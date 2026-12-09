//go:build windows

package updates

import (
	"fmt"
	"os"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32DLL              = windows.NewLazySystemDLL("kernel32.dll")
	procGetModuleHandleW     = kernel32DLL.NewProc("GetModuleHandleW")
	procK32GetMappedFileName = kernel32DLL.NewProc("K32GetMappedFileNameW")
	procQueryDosDeviceW      = kernel32DLL.NewProc("QueryDosDeviceW")
)

func osRunningImageMatchesTarget(tgt target) (bool, error) {
	if tgt.exe == "" {
		return false, fmt.Errorf("target executable path is empty")
	}
	mod, _, err := procGetModuleHandleW.Call(0)
	if mod == 0 {
		return false, fmt.Errorf("GetModuleHandleW(nil): %w", err)
	}
	buf := make([]uint16, 32768)
	n, _, callErr := procK32GetMappedFileName.Call(
		uintptr(windows.CurrentProcess()),
		mod,
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
	)
	if n == 0 {
		return false, fmt.Errorf("K32GetMappedFileNameW: %w", callErr)
	}
	ntPath := windows.UTF16ToString(buf[:n])
	livePath := ntDevicePathToWin32(ntPath)
	liveInfo, err := os.Stat(livePath)
	if err != nil {
		return false, fmt.Errorf("stat mapped image %s: %w", livePath, err)
	}
	tgtInfo, err := os.Stat(tgt.exe)
	if err != nil {
		return false, fmt.Errorf("stat target executable %s: %w", tgt.exe, err)
	}
	return os.SameFile(liveInfo, tgtInfo), nil
}

func ntDevicePathToWin32(ntPath string) string {
	devBuf := make([]uint16, 1024)
	for drive := 'A'; drive <= 'Z'; drive++ {
		letter := string(drive) + ":"
		lp, err := syscall.UTF16PtrFromString(letter)
		if err != nil {
			continue
		}
		n, _, _ := procQueryDosDeviceW.Call(
			uintptr(unsafe.Pointer(lp)),
			uintptr(unsafe.Pointer(&devBuf[0])),
			uintptr(len(devBuf)),
		)
		if n == 0 {
			continue
		}
		prefix := windows.UTF16ToString(devBuf[:n])
		if prefix == "" {
			continue
		}
		if strings.EqualFold(ntPath, prefix) {
			return letter + `\`
		}
		if len(ntPath) > len(prefix) && strings.EqualFold(ntPath[:len(prefix)], prefix) && ntPath[len(prefix)] == '\\' {
			return letter + ntPath[len(prefix):]
		}
	}
	if strings.HasPrefix(ntPath, `\`) {
		return `\\?\GLOBALROOT` + ntPath
	}
	return ntPath
}
