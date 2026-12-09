package fileperm

import (
	"errors"
	"io/fs"
	"path/filepath"

	"golang.org/x/sys/windows"
)

type CoverError struct {
	Path string
	Err  error
}

func (e *CoverError) Error() string { return e.Path + ": " + e.Err.Error() }
func (e *CoverError) Unwrap() error { return e.Err }

var ErrNotCovered = errors.New("its label does not stop a read from low integrity, even after it was written")

func CoverTree(root string) (entries int, err error) {
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return &CoverError{Path: path, Err: werr}
		}
		if path == root {
			return nil
		}
		entries++
		link, cerr := coverOne(path)
		if cerr != nil {
			return &CoverError{Path: path, Err: cerr}
		}
		if link && d.IsDir() {
			return fs.SkipDir
		}
		return nil
	})
	return entries, err
}

func coverOne(path string) (link bool, err error) {
	h, err := openForLabel(path, windows.READ_CONTROL)
	if err != nil {
		return false, err
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return false, err
	}
	link = info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
	dir := info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0
	if !dir && !link && info.NumberOfLinks > 1 {
		return link, ErrSeveralNames
	}
	cur, err := labelOfHandle(h)
	if err != nil {
		return link, err
	}
	if DeniesLowRead(cur) {
		return link, nil
	}

	hw, err := openForLabel(path, windows.READ_CONTROL|windows.WRITE_OWNER)
	if err != nil {
		return link, err
	}
	defer windows.CloseHandle(hw)
	if err := setLabelHandle(hw, labelInheritedSDDL(LabelKept, dir && !link)); err != nil {
		return link, err
	}
	cur, err = labelOfHandle(hw)
	if err != nil {
		return link, err
	}
	if !DeniesLowRead(cur) {
		return link, ErrNotCovered
	}
	return link, nil
}
