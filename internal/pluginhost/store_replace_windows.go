//go:build windows

package pluginhost

import (
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const fileRenameIgnoreReadonlyAttribute = 0x00000040

func winLongPath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	if len(abs) >= 248 && !strings.HasPrefix(abs, `\\`) {
		abs = `\\?\` + abs
	}
	return abs, nil
}

func replaceStoreFile(src, dst string) error {
	return replaceStoreFileWith(src, dst, setFileRenameInfoEx)
}

func setFileRenameInfoEx(h windows.Handle, name []uint16) error {
	const nameAt, structSize = 20, 24
	nameBytes := (len(name) - 1) * 2
	size := structSize + nameBytes
	backing := make([]uint64, (size+7)/8)
	buf := unsafe.Slice((*byte)(unsafe.Pointer(&backing[0])), len(backing)*8)
	*(*uint32)(unsafe.Pointer(&buf[0])) = windows.FILE_RENAME_REPLACE_IF_EXISTS | windows.FILE_RENAME_POSIX_SEMANTICS | fileRenameIgnoreReadonlyAttribute
	*(*uint32)(unsafe.Pointer(&buf[16])) = uint32(nameBytes)
	copy(unsafe.Slice((*uint16)(unsafe.Pointer(&buf[nameAt])), len(name)), name)
	return windows.SetFileInformationByHandle(h, windows.FileRenameInfoEx, &buf[0], uint32(size))
}

func replaceStoreFileWith(src, dst string, renameEx func(h windows.Handle, name []uint16) error) error {
	target, err := winLongPath(dst)
	if err != nil {
		return &os.LinkError{Op: "rename", Old: src, New: dst, Err: err}
	}
	source, err := winLongPath(src)
	if err != nil {
		return &os.LinkError{Op: "rename", Old: src, New: dst, Err: err}
	}
	name, err := windows.UTF16FromString(target)
	if err != nil {
		return &os.LinkError{Op: "rename", Old: src, New: dst, Err: err}
	}
	srcPtr, err := windows.UTF16PtrFromString(source)
	if err != nil {
		return &os.LinkError{Op: "rename", Old: src, New: dst, Err: err}
	}
	h, err := windows.CreateFile(srcPtr, windows.DELETE|windows.SYNCHRONIZE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return &os.LinkError{Op: "rename", Old: src, New: dst, Err: err}
	}
	defer windows.CloseHandle(h)

	if err := renameEx(h, name); err != nil {
		return &os.LinkError{Op: "rename", Old: src, New: dst, Err: err}
	}
	return nil
}
