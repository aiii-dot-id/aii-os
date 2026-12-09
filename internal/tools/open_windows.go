//go:build windows

package tools

import (
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func openNonBlocking(path string) (*os.File, error) {
	return os.Open(path)
}

func openDirNoFollow(path string) (*os.File, os.FileInfo, error) {
	lst, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if lst.Mode()&os.ModeSymlink != 0 || lst.Mode()&os.ModeIrregular != 0 || !lst.IsDir() {
		return nil, nil, errNotDir
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	st, err := f.Stat()
	if err != nil || !st.IsDir() || !os.SameFile(lst, st) {
		f.Close()
		return nil, nil, errNotDir
	}
	return f, st, nil
}

type listDir struct {
	dirSt os.FileInfo
}

func openListDir(_ string, dirSt os.FileInfo) (*listDir, error) {
	return &listDir{dirSt: dirSt}, nil
}

func (d *listDir) close() {}

func (d *listDir) openEntry(path, _ string) (*os.File, os.FileInfo, string, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, nil, "", &fs.PathError{Op: "open", Path: path, Err: err}
	}
	h, err := windows.CreateFile(
		p,
		windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		return nil, nil, "", &fs.PathError{Op: "open", Path: path, Err: err}
	}
	f := os.NewFile(uintptr(h), path)
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, "", err
	}
	if d != nil && d.dirSt != nil {
		at, aerr := openedAt(f)
		if aerr != nil {
			_ = f.Close()
			return nil, nil, "", aerr
		}
		pinfo, perr := os.Stat(filepath.Dir(at))
		if perr != nil || !os.SameFile(pinfo, d.dirSt) {
			_ = f.Close()
			return nil, nil, "", errNotDir
		}
	}
	if !st.Mode().IsRegular() {
		_ = f.Close()
		return nil, st, "", nil
	}
	return f, st, "", nil
}
