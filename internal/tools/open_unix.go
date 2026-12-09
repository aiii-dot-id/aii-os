//go:build !windows

package tools

import (
	"os"
	"syscall"
)

func openNonBlocking(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}

func openDirNoFollow(path string) (*os.File, os.FileInfo, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_DIRECTORY, 0)
	if err != nil {
		return nil, nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	if !st.IsDir() {
		f.Close()
		return nil, nil, errNotDir
	}
	return f, st, nil
}

type listDir struct {
	root *os.Root
}

func openListDir(dirPath string, dirSt os.FileInfo) (*listDir, error) {
	r, err := os.OpenRoot(dirPath)
	if err != nil {
		return nil, err
	}
	st, err := r.Stat(".")
	if err != nil || !os.SameFile(st, dirSt) {
		_ = r.Close()
		return nil, errNotDir
	}
	return &listDir{root: r}, nil
}

func (d *listDir) close() {
	if d != nil && d.root != nil {
		_ = d.root.Close()
	}
}

func (d *listDir) openEntry(_ string, name string) (*os.File, os.FileInfo, string, error) {
	lst, err := d.root.Lstat(name)
	if err != nil {
		return nil, nil, "", err
	}
	if !lst.Mode().IsRegular() {
		if lst.Mode()&os.ModeSymlink != 0 {
			st, target, ok := d.readListSymlink(name, lst)
			if !ok {
				return nil, nil, "", errNotRegular
			}
			return nil, st, target, nil
		}
		return nil, lst, "", nil
	}
	f, err := d.root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, "", err
	}
	fst, err := f.Stat()
	if err != nil || !fst.Mode().IsRegular() {
		_ = f.Close()
		if err != nil {
			return nil, nil, "", err
		}
		return nil, nil, "", errNotRegular
	}
	return f, fst, "", nil
}
