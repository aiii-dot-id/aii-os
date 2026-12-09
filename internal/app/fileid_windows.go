//go:build windows

package app

import (
	"fmt"
	"io/fs"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
)

type winFileBasicInfo struct {
	CreationTime   int64
	LastAccessTime int64
	LastWriteTime  int64
	ChangeTime     int64
	FileAttributes uint32
	_              uint32
}

func openRegularPackageFile(path string) (*os.File, fs.FileInfo, error) {
	if st, err := os.Stat(path); err == nil && !st.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("%s: %w (%s)", path, errNotRegularPackage, st.Mode().Type())
	}
	f, err := atomicfile.Open(path)
	if err != nil {
		return nil, nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	if !st.Mode().IsRegular() {
		f.Close()
		return nil, nil, fmt.Errorf("%s: %w (%s)", path, errNotRegularPackage, st.Mode().Type())
	}
	return f, st, nil
}

func fileStampFromInfo(info fs.FileInfo) fileStamp {
	return fileStamp{
		size:      info.Size(),
		mode:      info.Mode(),
		mtimeNano: info.ModTime().UnixNano(),
	}
}

func finalDOSPathForHandle(h windows.Handle) (string, error) {
	buf := make([]uint16, 260)
	for {
		n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0)
		if err != nil {
			return "", err
		}
		if int(n) < len(buf) {
			return windows.UTF16ToString(buf[:n]), nil
		}
		if n > 32768 {
			return "", fmt.Errorf("final path length %d exceeds limit", n)
		}
		buf = make([]uint16, n+1)
	}
}

func fileStampFromHandle(h windows.Handle, mode fs.FileMode) (fileStamp, bool, error) {
	var bh windows.ByHandleFileInformation
	bhErr := windows.GetFileInformationByHandle(h, &bh)
	if bhErr != nil {
		return windowsFileStampFromMetadata(0, 0, 0, 0, 0, mode, 0, 0, 0, bhErr, nil, "", nil, "", nil, 0)
	}
	size := (int64(bh.FileSizeHigh) << 32) | int64(bh.FileSizeLow)
	var basic winFileBasicInfo
	basicErr := windows.GetFileInformationByHandleEx(
		h,
		windows.FileBasicInfo,
		(*byte)(unsafe.Pointer(&basic)),
		uint32(unsafe.Sizeof(basic)),
	)
	var ctimeNano int64
	if basicErr == nil && basic.ChangeTime > 0 {
		ct := uint64(basic.ChangeTime)
		ft := windows.Filetime{
			LowDateTime:  uint32(ct),
			HighDateTime: uint32(ct >> 32),
		}
		ctimeNano = ft.Nanoseconds()
	}
	var fsNameBuf [64]uint16
	volErr := windows.GetVolumeInformationByHandle(h, nil, 0, nil, nil, nil, &fsNameBuf[0], uint32(len(fsNameBuf)))
	var fsName string
	if volErr == nil {
		fsName = windows.UTF16ToString(fsNameBuf[:])
	}
	finalPath, finalErr := finalDOSPathForHandle(h)
	var driveType uint32
	if finalErr == nil {
		if root, ok := windowsVolumeRootFromFinalPath(finalPath); ok {
			if rootPtr, rerr := windows.UTF16PtrFromString(root); rerr == nil {
				driveType = windows.GetDriveType(rootPtr)
			}
		}
	}
	return windowsFileStampFromMetadata(
		bh.VolumeSerialNumber,
		bh.FileIndexHigh,
		bh.FileIndexLow,
		bh.NumberOfLinks,
		size,
		mode,
		bh.LastWriteTime.Nanoseconds(),
		ctimeNano,
		bh.FileAttributes,
		nil,
		basicErr,
		fsName,
		volErr,
		finalPath,
		finalErr,
		driveType,
	)
}

func fileStampFromOpenFile(f *os.File, info fs.FileInfo) fileStamp {
	s, regular, err := fileStampFromHandle(windows.Handle(f.Fd()), info.Mode())
	if err != nil || !regular {
		return fileStampFromInfo(info)
	}
	return s
}

func statSiblingPath(path string) (fileStamp, bool, error) {
	st, err := os.Stat(path)
	if err != nil {
		return fileStamp{}, false, err
	}
	if !st.Mode().IsRegular() {
		return fileStamp{}, false, nil
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return fileStamp{}, false, err
	}
	h, err := windows.CreateFile(
		p,
		windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		return fileStamp{}, false, err
	}
	defer windows.CloseHandle(h)
	return fileStampFromHandle(h, st.Mode())
}
