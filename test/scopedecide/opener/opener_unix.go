//go:build unix

package opener

import (
	"fmt"
	"os"
	"syscall"
)

func Record(g Grammar) Want { return recordWant{g} }

type fileID struct{ dev, ino uint64 }

func sameID(a, b fileID) bool { return a == b && a != (fileID{}) }

func readOnce(path string, limit int) ([]byte, fileID, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		if err == syscall.ELOOP {
			return nil, fileID{}, refuse(path, "it is a symbolic link", err)
		}
		return nil, fileID{}, refuse(path, "it cannot be opened", &os.PathError{Op: "open", Path: path, Err: err})
	}
	defer syscall.Close(fd)
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		return nil, fileID{}, refuse(path, "its type cannot be read", err)
	}
	if kind := st.Mode & syscall.S_IFMT; kind != syscall.S_IFREG {
		return nil, fileID{}, refuse(path, "it is "+kindName(uint32(kind))+", not a regular file", nil)
	}
	size := st.Size
	if err := sizeAllowed(size, limit); err != nil {
		return nil, fileID{}, refuse(path, err.Error(), nil)
	}
	buf := make([]byte, size+1)
	n := 0
	for n < len(buf) {
		m, err := syscall.Read(fd, buf[n:])
		if err == syscall.EINTR {
			continue
		}
		if err != nil {
			return nil, fileID{}, refuse(path, "it cannot be read", err)
		}
		if m == 0 {
			break
		}
		n += m
	}
	if int64(n) > size {
		return nil, fileID{}, refuse(path, "it grew while it was read", nil)
	}
	if int64(n) < size {
		return nil, fileID{}, refuse(path, fmt.Sprintf("it gave %d of its %d bytes", n, size), nil)
	}
	if testHookAfterRead != nil {
		testHookAfterRead(path)
	}
	var after syscall.Stat_t
	if err := syscall.Fstat(fd, &after); err != nil || after.Size != size {
		return nil, fileID{}, refuse(path, "its size changed while it was read", err)
	}
	return buf[:n], fileID{dev: uint64(st.Dev), ino: uint64(st.Ino)}, nil
}

func sizeAllowed(size int64, limit int) error {
	if size < 0 {
		return fmt.Errorf("its size %d cannot be read", size)
	}
	if limit >= 0 && size > int64(limit) {
		return fmt.Errorf("it is %d bytes, longer than the %d its form allows", size, limit)
	}
	if size > MaxBytes {
		return fmt.Errorf("it is %d bytes, more than the %d the opener reads", size, MaxBytes)
	}
	return nil
}

var testHookAfterRead func(path string)

func kindName(kind uint32) string {
	switch kind {
	case syscall.S_IFDIR:
		return "a folder"
	case syscall.S_IFIFO:
		return "a named pipe"
	case syscall.S_IFCHR, syscall.S_IFBLK:
		return "a device"
	case syscall.S_IFSOCK:
		return "a socket"
	case syscall.S_IFLNK:
		return "a symbolic link"
	}
	return "not a regular file"
}
