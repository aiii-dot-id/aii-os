//go:build windows

package fileperm

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

type heldDir struct {
	path     string
	writable bool
	root     string
	seen     seenEntry

	folders []*heldFolder
	handles []windows.Handle

	trusted []*windows.SID

	nameOnly bool
}

type heldFolder struct {
	h       windows.Handle
	path    string
	own     string
	entries []heldEntry
}

type heldEntry struct {
	name   string
	path   string
	seen   seenEntry
	target string

	h     windows.Handle
	owner *windows.SID
}

const shareAll = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE

func holdDir(path string) (*heldDir, error) {
	name, err := windows.UTF16PtrFromString(longPath(path))
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	open := func(access uint32) (windows.Handle, error) {
		return windows.CreateFile(name, access,
			windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING,
			windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	}
	writable := true
	h, err := open(heldAccess | windows.WRITE_DAC)
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {

		writable = false
		h, err = open(heldAccess)
	}
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	d := &heldDir{path: path, writable: writable, handles: []windows.Handle{h}}
	var info windows.ByHandleFileInformation
	if err := heldStat(h, &info); err != nil {
		d.release()

		return nil, heldNotRead{&os.PathError{Op: "stat", Path: path, Err: err}}
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		d.release()
		return nil, &os.PathError{Op: "close", Path: path, Err: errNotPlainDir}
	}
	d.seen = seenOf(info)

	if _, err := ownerThrough(h, path); err != nil {
		d.release()
		return nil, heldRead(err)
	}
	if d.root, err = finalPath(h, path); err != nil {
		d.release()
		return nil, err
	}
	d.folders = []*heldFolder{{h: h, path: path, own: d.root}}
	return d, nil
}

var ownerThrough = ownedThrough

var (
	heldStat       = windows.GetFileInformationByHandle
	heldDescriptor = ownerOnlyDescriptor
)

func heldRead(err error) error {
	var trustee processTrusteeNotRead
	var held heldNotRead
	if errors.Is(err, ErrOwnedByAnother) || errors.As(err, &trustee) || errors.As(err, &held) {
		return err
	}
	return heldNotRead{err}
}

func (d *heldDir) release() {
	for _, h := range d.handles {
		windows.CloseHandle(h)
	}
	d.handles = nil
}

func (d *heldDir) forget() {
	for _, h := range d.handles[1:] {
		windows.CloseHandle(h)
	}
	d.handles = d.handles[:1]
	d.folders = d.folders[:1]
	d.folders[0].entries = nil
}

func (d *heldDir) settled() error {

	moved := d.stillNamed()
	if d.nameOnly {
		return moved
	}
	err := d.unchangedInside()
	if errors.Is(err, ErrChangedDuringClose) {
		d.forget()
		err = d.account()
	}
	switch {
	case moved == nil:
		return err
	case err == nil:
		return moved
	}
	return fmt.Errorf("%w; and inside the folder that was being closed: %w", moved, err)
}

func (d *heldDir) ownerOnly() (bool, error) {
	sd, err := windows.GetSecurityInfo(d.folders[0].h, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.OWNER_SECURITY_INFORMATION)
	if err != nil {

		return false, heldNotRead{&os.PathError{Op: "read permissions", Path: d.path, Err: err}}
	}
	ok, err := heldDescriptor(sd)
	if err != nil {

		return false, heldRead(&os.PathError{Op: "read permissions", Path: d.path, Err: err})
	}
	return ok, nil
}

func (d *heldDir) close() error {

	if _, err := ownerThrough(d.folders[0].h, d.path); err != nil {

		return heldRead(err)
	}
	if !d.writable {
		return &os.PathError{Op: "open", Path: d.path, Err: windows.ERROR_ACCESS_DENIED}
	}
	return closeThrough(d.folders[0].h, d.path, true)
}

func (d *heldDir) account() error {
	return d.read(d.folders[0])
}

func (d *heldDir) read(f *heldFolder) error {
	names, err := namesThrough(f.h, f.path)
	if err != nil {
		return err
	}
	for _, name := range names {
		e, sub, err := d.readEntry(f, name.name, name.folder)
		if err != nil {
			return err
		}
		f.entries = append(f.entries, e)
		if sub != nil {
			if err := d.read(sub); err != nil {
				return err
			}
		}
	}
	return nil
}

func (d *heldDir) readEntry(f *heldFolder, name string, folder bool) (e heldEntry, sub *heldFolder, err error) {
	e = heldEntry{name: name, path: filepath.Join(f.path, name)}
	own := f.own + `\` + name
	h, info, err := openUnder(f.h, name, e.path, folder)
	if err != nil {
		return e, nil, unexamined(e.path, err)
	}
	d.handles = append(d.handles, h)
	e.h = h

	if e.owner, err = d.ownEntry(h, e.path); err != nil {
		return e, nil, err
	}
	e.seen = seenOf(info)
	switch {
	case e.seen.redirect:
		e.target, err = junctionStaysInside(f.h, name, h, info, d.root, own, e.path)
		return e, nil, err
	case !e.seen.dir:
		if info.NumberOfLinks > 1 {
			return e, nil, &os.PathError{Op: "close", Path: e.path, Err: ErrSharedFile}
		}
		return e, nil, nil
	}
	sub = &heldFolder{h: h, path: e.path, own: own}
	d.folders = append(d.folders, sub)
	return e, sub, nil
}

var entryOwner = ownerSIDThrough

func ownerSIDThrough(h windows.Handle, path string) (*windows.SID, error) {
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return nil, &os.PathError{Op: "read owner", Path: path, Err: err}
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return nil, &os.PathError{Op: "read owner", Path: path, Err: err}
	}
	if owner == nil {
		return nil, nil
	}
	return owner.Copy()
}

func (d *heldDir) ownEntry(h windows.Handle, path string) (*windows.SID, error) {
	owner, err := entryOwner(h, path)
	if err != nil {
		return nil, unexamined(path, err)
	}
	if d.trusted == nil {
		if d.trusted, err = ownerOnlyTrustees(); err != nil {
			return nil, err
		}
	}
	if owner == nil || !slices.ContainsFunc(d.trusted, owner.Equals) {
		return nil, &os.PathError{Op: "close", Path: path, Err: ErrEntryOfAnother}
	}
	return owner, nil
}

func unexamined(path string, err error) error {
	if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return err
	}
	return &os.PathError{Op: "close", Path: path, Err: fmt.Errorf("%w: %w", ErrEntryUnexamined, err)}
}

func (d *heldDir) unchanged() error {
	if err := d.stillNamed(); err != nil {
		return err
	}
	return d.unchangedInside()
}

func (d *heldDir) unchangedInside() error {
	for _, f := range d.folders {
		now, err := namesThrough(f.h, f.path)
		if err != nil {
			return err
		}
		read := make([]string, len(f.entries))
		for i, e := range f.entries {
			read[i] = e.name
		}
		names := make([]string, len(now))
		for i, l := range now {
			names[i] = l.name
		}
		if name, changed := firstChangedName(read, names); changed {
			return &os.PathError{Op: "close", Path: filepath.Join(f.path, name), Err: ErrChangedDuringClose}
		}
		for _, e := range f.entries {
			if err := d.still(f, e); err != nil {
				return err
			}
		}
	}
	return nil
}

func (d *heldDir) stillNamed() error {
	name, err := windows.UTF16PtrFromString(longPath(d.path))
	if err != nil {
		return &os.PathError{Op: "open", Path: d.path, Err: err}
	}
	h, err := windows.CreateFile(name, 0, shareAll, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {

		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			return &os.PathError{Op: "close", Path: d.path, Err: fmt.Errorf("%w: %w", ErrRootMoved, err)}
		}
		return &os.PathError{Op: "open", Path: d.path, Err: fmt.Errorf("%w: %w", ErrNameNotAsked, err)}
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return &os.PathError{Op: "stat", Path: d.path, Err: fmt.Errorf("%w: %w", ErrNameNotAsked, err)}
	}
	if entryStillAsRead(d.seen, seenOf(info)) != nil {
		return &os.PathError{Op: "close", Path: d.path, Err: ErrRootMoved}
	}
	return nil
}

func (d *heldDir) still(f *heldFolder, e heldEntry) error {
	h, err := openEntry(f.h, e.name, 0, shareAll, windows.FILE_OPEN_REPARSE_POINT)
	if err != nil {
		return &os.PathError{Op: "close", Path: e.path, Err: fmt.Errorf("%w: %w", ErrChangedDuringClose, dosError(err))}
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return &os.PathError{Op: "stat", Path: e.path, Err: err}
	}
	if err := entryStillAsRead(e.seen, seenOf(info)); err != nil {
		return &os.PathError{Op: "close", Path: e.path, Err: err}
	}

	owner, err := entryOwner(e.h, e.path)
	if err != nil {
		return unexamined(e.path, err)
	}
	if owner == nil || !owner.Equals(e.owner) {
		return &os.PathError{Op: "close", Path: e.path, Err: ErrChangedDuringClose}
	}
	if !e.seen.redirect {
		return nil
	}
	target, err := junctionStaysInside(f.h, e.name, h, info, d.root, f.own+`\`+e.name, e.path)
	if err != nil {
		return err
	}
	if target != e.target {
		return &os.PathError{Op: "close", Path: e.path, Err: ErrChangedDuringClose}
	}
	return nil
}

func seenOf(info windows.ByHandleFileInformation) seenEntry {
	return seenEntry{
		volume:   info.VolumeSerialNumber,
		high:     info.FileIndexHigh,
		low:      info.FileIndexLow,
		dir:      info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0,
		redirect: info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0,
		links:    info.NumberOfLinks,
	}
}

var openEntry = ntOpenUnder

func openUnder(parent windows.Handle, name, path string, folder bool) (windows.Handle, windows.ByHandleFileInformation, error) {
	var info windows.ByHandleFileInformation
	asFolder := func() (windows.Handle, error) {
		return openEntry(parent, name, windows.FILE_LIST_DIRECTORY|windows.READ_CONTROL,
			windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, windows.FILE_DIRECTORY_FILE|windows.FILE_OPEN_REPARSE_POINT)
	}
	asFile := func() (windows.Handle, error) {
		return openEntry(parent, name, windows.READ_CONTROL, shareAll, windows.FILE_NON_DIRECTORY_FILE|windows.FILE_OPEN_REPARSE_POINT)
	}
	var h windows.Handle
	var err error
	if openOrder(folder) {
		if h, err = asFolder(); errors.Is(err, windows.STATUS_NOT_A_DIRECTORY) {
			h, err = asFile()
		}
	} else {
		if h, err = asFile(); errors.Is(err, windows.STATUS_FILE_IS_A_DIRECTORY) {
			h, err = asFolder()
		}
	}
	if err != nil {
		return 0, info, &os.PathError{Op: "open", Path: path, Err: dosError(err)}
	}
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		windows.CloseHandle(h)
		return 0, info, &os.PathError{Op: "stat", Path: path, Err: err}
	}
	return h, info, nil
}

func ntOpenUnder(parent windows.Handle, name string, access, share, options uint32) (windows.Handle, error) {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `\/`) {
		return 0, windows.ERROR_INVALID_NAME
	}
	uname, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return 0, err
	}
	oa := windows.OBJECT_ATTRIBUTES{RootDirectory: parent, ObjectName: uname, Attributes: windows.OBJ_CASE_INSENSITIVE}
	oa.Length = uint32(unsafe.Sizeof(oa))
	var iosb windows.IO_STATUS_BLOCK
	var h windows.Handle
	if err := windows.NtCreateFile(&h, access|windows.FILE_READ_ATTRIBUTES|windows.SYNCHRONIZE, &oa, &iosb, nil, 0,
		share, windows.FILE_OPEN,
		options|windows.FILE_SYNCHRONOUS_IO_NONALERT|windows.FILE_OPEN_FOR_BACKUP_INTENT, 0, 0); err != nil {
		return 0, err
	}
	return h, nil
}

func dosError(err error) error {
	var status windows.NTStatus
	if errors.As(err, &status) {
		return status.Errno()
	}
	return err
}

func namesThrough(h windows.Handle, path string) ([]listed, error) {
	var names []listed

	buf := make([]uint64, (64<<10)/8)
	class := uint32(windows.FileFullDirectoryRestartInfo)
	for {
		err := windows.GetFileInformationByHandleEx(h, class, (*byte)(unsafe.Pointer(&buf[0])), uint32(len(buf)*8))
		if errors.Is(err, windows.ERROR_NO_MORE_FILES) ||
			(class == windows.FileFullDirectoryRestartInfo && errors.Is(err, windows.ERROR_FILE_NOT_FOUND)) {

			return names, nil
		}
		if err != nil {

			return nil, heldNotRead{&os.PathError{Op: "read folder", Path: path, Err: err}}
		}
		class = windows.FileFullDirectoryInfo
		got, err := listedIn(buf)
		if err != nil {
			return nil, heldNotRead{&os.PathError{Op: "read folder", Path: path, Err: fmt.Errorf("%w: %w", windows.ERROR_INVALID_DATA, err)}}
		}
		names = append(names, got...)
	}
}
