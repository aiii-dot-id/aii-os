//go:build windows

package fileperm

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

type retainedScan struct {
	open   bool
	shared string
}

func retainedClosed(path string) (bool, error) {
	s, err := scanRetained(path)
	if err != nil {
		return false, err
	}
	if s.open && s.shared != "" {
		return false, &os.PathError{Op: "close", Path: s.shared, Err: ErrSharedFile}
	}
	return !s.open, nil
}

func closeRetained(path string) (bool, error) {

	s, err := scanRetained(path)
	if err != nil {
		return false, err
	}
	if !s.open {
		return false, nil
	}
	if s.shared != "" {
		return false, &os.PathError{Op: "close", Path: s.shared, Err: ErrSharedFile}
	}
	afterRetainedRead()
	return fixRetained(path)
}

var afterRetainedRead = func() {}

func scanRetained(path string) (retainedScan, error) {
	var s retainedScan
	h, info, _, err := openRetained(path, false)
	if err != nil {
		return s, err
	}
	defer windows.CloseHandle(h)
	dir := info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0
	if !dir && info.NumberOfLinks > 1 {
		s.shared = path
	}
	closed, err := closedThrough(h, path)
	if err != nil {
		return s, err
	}
	s.open = !closed
	if !dir {
		return s, nil
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return s, err
	}
	for _, e := range entries {
		sub, err := scanRetained(filepath.Join(path, e.Name()))
		if err != nil {
			return s, err
		}
		s.open = s.open || sub.open
		if s.shared == "" {
			s.shared = sub.shared
		}
	}
	return s, nil
}

var closeRetainedThrough = closeThrough

var openRetainedEntry = openRetained

func fixRetained(path string) (changed bool, err error) {
	h, info, writable, err := openRetainedEntry(path, true)
	if err != nil {
		return false, err
	}
	defer windows.CloseHandle(h)
	dir := info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0
	var errs []error
	closed, err := closedThrough(h, path)
	switch {
	case err != nil:
		errs = append(errs, err)
	case closed:
	case !writable:

		if _, oerr := ownerThrough(h, path); oerr != nil {
			errs = append(errs, fmt.Errorf("close %s to other accounts: %w", path, oerr))
		} else {
			errs = append(errs, &os.PathError{Op: "close", Path: path, Err: windows.ERROR_ACCESS_DENIED})
		}
	default:
		if err := oneNameAtTheWrite(dir, info.NumberOfLinks); err != nil {
			errs = append(errs, &os.PathError{Op: "close", Path: path, Err: err})
			break
		}
		if dir {
			if err := insideStillOwn(path); err != nil {

				return false, err
			}
		}
		if err := closeRetainedThrough(h, path, dir); err != nil {
			errs = append(errs, fmt.Errorf("close %s to other accounts: %w", path, err))
		} else {
			changed = true
		}
	}
	if dir {
		entries, err := os.ReadDir(path)
		if err != nil {
			errs = append(errs, err)
		}
		for _, e := range entries {
			sub, err := fixRetained(filepath.Join(path, e.Name()))
			changed = changed || sub
			if err != nil {
				errs = append(errs, err)
			}
		}
	}
	return changed, errors.Join(errs...)
}

func insideStillOwn(path string) error {
	s, err := scanRetained(path)
	if err != nil {
		return err
	}
	if s.shared != "" {
		return &os.PathError{Op: "close", Path: s.shared, Err: ErrSharedFile}
	}
	return nil
}

func closedThrough(h windows.Handle, path string) (bool, error) {
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return false, &os.PathError{Op: "read permissions", Path: path, Err: err}
	}
	closed, err := closedToOthersDescriptor(sd)
	if err != nil {
		return false, &os.PathError{Op: "read permissions", Path: path, Err: err}
	}
	return closed, nil
}

func openRetained(path string, fix bool) (h windows.Handle, info windows.ByHandleFileInformation, writable bool, err error) {
	h, info, writable, err = openUnfollowed(path, fix)
	if err != nil {
		return 0, info, false, err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		windows.CloseHandle(h)
		return 0, info, false, &os.PathError{Op: "open", Path: path, Err: ErrLinkOrJunction}
	}
	return h, info, writable, nil
}

func openUnfollowed(path string, fix bool) (h windows.Handle, info windows.ByHandleFileInformation, writable bool, err error) {
	name, err := windows.UTF16PtrFromString(longPath(path))
	if err != nil {
		return 0, info, false, &os.PathError{Op: "open", Path: path, Err: err}
	}
	open := func(access uint32) (windows.Handle, error) {
		return windows.CreateFile(name, access,
			windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING,
			windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	}
	writable = fix
	if fix {
		h, err = open(windows.READ_CONTROL | windows.WRITE_DAC)
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {

			writable = false
			h, err = open(windows.READ_CONTROL)
		}
	} else {
		h, err = open(windows.READ_CONTROL)
	}
	if err != nil {
		return 0, info, false, &os.PathError{Op: "open", Path: path, Err: err}
	}
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		windows.CloseHandle(h)
		return 0, info, false, &os.PathError{Op: "stat", Path: path, Err: err}
	}
	return h, info, writable, nil
}

func holdRetainedRoots(data, backups string) (func(), error) {
	var held []windows.Handle
	release := func() {
		for _, h := range held {
			windows.CloseHandle(h)
		}
	}
	for _, root := range []string{data, backups} {
		h, info, err := openHeld(root)
		if err != nil {
			release()
			return nil, err
		}
		held = append(held, h)
		if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
			release()
			return nil, &os.PathError{Op: "hold", Path: root, Err: errNotPlainDir}
		}
		if _, err := ownedThrough(h, root); err != nil {
			release()
			return nil, fmt.Errorf("hold %s: %w", root, err)
		}
	}
	return release, nil
}

func openHeld(root string) (h windows.Handle, info windows.ByHandleFileInformation, err error) {
	name, err := windows.UTF16PtrFromString(longPath(root))
	if err != nil {
		return 0, info, &os.PathError{Op: "open", Path: root, Err: err}
	}
	h, err = windows.CreateFile(name, heldAccess,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return 0, info, &os.PathError{Op: "open", Path: root, Err: err}
	}
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		windows.CloseHandle(h)
		return 0, info, &os.PathError{Op: "stat", Path: root, Err: err}
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		windows.CloseHandle(h)
		return 0, info, &os.PathError{Op: "open", Path: root, Err: ErrLinkOrJunction}
	}
	return h, info, nil
}

const heldAccess = windows.READ_CONTROL | windows.FILE_LIST_DIRECTORY

type fileAttributeTagInfo struct {
	FileAttributes uint32
	ReparseTag     uint32
}

const volumeNameGUID = 0x1

func junctionStaysInside(parent windows.Handle, name string, h windows.Handle, info windows.ByHandleFileInformation, root, own, path string) (string, error) {
	refused := &os.PathError{Op: "open", Path: path, Err: ErrLinkOrJunction}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return "", refused
	}
	var tag fileAttributeTagInfo
	if err := windows.GetFileInformationByHandleEx(h, windows.FileAttributeTagInfo,
		(*byte)(unsafe.Pointer(&tag)), uint32(unsafe.Sizeof(tag))); err != nil {
		return "", &os.PathError{Op: "read link", Path: path, Err: err}
	}
	if tag.ReparseTag != windows.IO_REPARSE_TAG_MOUNT_POINT {
		return "", refused
	}

	t, err := ntOpenUnder(parent, name, 0, shareAll, 0)
	if err != nil {

		return "", &os.PathError{Op: "follow link", Path: path, Err: fmt.Errorf("%w: %w", ErrUnverifiedJunction, dosError(err))}
	}
	target, err := finalPath(t, path)
	windows.CloseHandle(t)
	if err != nil {
		return "", err
	}
	if !leadsInside(root, own, target) {
		return "", refused
	}
	return target, nil
}

func finalPath(h windows.Handle, path string) (string, error) {
	buf := make([]uint16, 512)
	for {
		n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), volumeNameGUID)
		if err != nil {
			return "", &os.PathError{Op: "resolve", Path: path, Err: err}
		}
		if int(n) < len(buf) {
			return windows.UTF16ToString(buf[:n]), nil
		}
		buf = make([]uint16, n+1)
	}
}
