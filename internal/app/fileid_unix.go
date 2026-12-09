//go:build unix

package app

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"syscall"
)

func openRegularPackageFile(path string) (*os.File, fs.FileInfo, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			if st, serr := os.Stat(path); serr == nil && !st.Mode().IsRegular() {
				return nil, nil, fmt.Errorf("%s: %w (%s)", path, errNotRegularPackage, st.Mode().Type())
			}
		}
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
	s := fileStamp{
		size:      info.Size(),
		mode:      info.Mode(),
		mtimeNano: info.ModTime().UnixNano(),
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && st != nil {
		if ctime, cok := statCtimeNano(st); cok {
			s.dev = uint64(st.Dev)
			s.ino = uint64(st.Ino)
			s.nlink = uint64(st.Nlink)
			s.ctimeNano = ctime
			s.hasIdentity = true
		}
	}
	return s
}

func fileStampFromOpenFile(f *os.File, info fs.FileInfo) fileStamp {
	s := fileStampFromInfo(info)
	if s.hasIdentity {
		s.ctimeGran = fileFSCTimeGran(f)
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
	s := fileStampFromInfo(st)
	if s.hasIdentity {
		s.ctimeGran = pathFSCTimeGran(path)
	}
	return s, true, nil
}
