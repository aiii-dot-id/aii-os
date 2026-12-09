package fileperm

import (
	"errors"
	"unicode/utf16"
	"unsafe"
)

type listed struct {
	name   string
	folder bool
}

type fileFullDirInfo struct {
	NextEntryOffset uint32
	FileIndex       uint32
	CreationTime    int64
	LastAccessTime  int64
	LastWriteTime   int64
	ChangeTime      int64
	EndOfFile       int64
	AllocationSize  int64
	FileAttributes  uint32
	FileNameLength  uint32
	EaSize          uint32
	FileName        [1]uint16
}

const listedAsFolder = 0x10

var errBadListing = errors.New("the folder's listing is not well formed")

func listedIn(buf []uint64) ([]listed, error) {
	const nameAt = unsafe.Offsetof(fileFullDirInfo{}.FileName)
	size := uintptr(len(buf)) * 8
	if size < nameAt {
		return nil, errBadListing
	}
	base := unsafe.Pointer(unsafe.SliceData(buf))
	var out []listed
	for off := uintptr(0); ; {
		if off%8 != 0 || off > size-nameAt {
			return nil, errBadListing
		}
		e := (*fileFullDirInfo)(unsafe.Add(base, off))
		n := uintptr(e.FileNameLength)
		if n%2 != 0 || n > size-nameAt-off {
			return nil, errBadListing
		}
		if n > 0 {
			units := unsafe.Slice((*uint16)(unsafe.Add(base, off+nameAt)), n/2)
			for i, u := range units {
				if u == 0 {
					units = units[:i]
					break
				}
			}
			if name := string(utf16.Decode(units)); name != "" && name != "." && name != ".." {
				out = append(out, listed{name: name, folder: e.FileAttributes&listedAsFolder != 0})
			}
		}
		next := uintptr(e.NextEntryOffset)
		if next == 0 {
			return out, nil
		}
		if next < nameAt+n {
			return nil, errBadListing
		}
		off += next
	}
}

func openOrder(listedFolder bool) (asFolder bool) { return listedFolder }
