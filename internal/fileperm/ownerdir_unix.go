//go:build !windows

package fileperm

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

func MkdirOwnerOnly(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.Mkdir(path, 0o700)
}

func IsOwnerOnlyDir(path string) (bool, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return false, err
	}
	return fi.IsDir() && fi.Mode().Perm()&0o077 == 0, nil
}

type heldDir struct {
	path string
	fd   int

	closedUnread bool

	nameOnly bool
}

func holdDir(path string) (*heldDir, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.EACCES) {

		var st unix.Stat_t
		if lerr := unix.Lstat(path, &st); lerr == nil && st.Mode&unix.S_IFMT == unix.S_IFDIR &&
			int(st.Uid) == os.Geteuid() && st.Mode&0o077 == 0 {
			return &heldDir{path: path, fd: -1, closedUnread: true}, nil
		}
	}
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	d := &heldDir{path: path, fd: fd}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		d.release()

		return nil, heldNotRead{&os.PathError{Op: "stat", Path: path, Err: err}}
	}
	if int(st.Uid) != os.Geteuid() {
		d.release()
		return nil, ErrOwnedByAnother
	}
	return d, nil
}

func (d *heldDir) release() {
	if !d.closedUnread {
		unix.Close(d.fd)
	}
}

func (d *heldDir) ownerOnly() (bool, error) {
	if d.closedUnread {
		return true, nil
	}
	var st unix.Stat_t
	if err := unix.Fstat(d.fd, &st); err != nil {

		return false, heldNotRead{&os.PathError{Op: "stat", Path: d.path, Err: err}}
	}
	return st.Mode&0o077 == 0, nil
}

func (d *heldDir) account() error { return nil }

func (d *heldDir) forget() {}

func (d *heldDir) settled() error { return nil }

func (d *heldDir) unchanged() error {
	var held, named unix.Stat_t
	if err := unix.Fstat(d.fd, &held); err != nil {

		return heldNotRead{&os.PathError{Op: "stat", Path: d.path, Err: err}}
	}
	if err := unix.Lstat(d.path, &named); err != nil {
		if errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ENOTDIR) {
			return &os.PathError{Op: "close", Path: d.path, Err: fmt.Errorf("%w: %w", ErrRootMoved, err)}
		}
		return &os.PathError{Op: "stat", Path: d.path, Err: fmt.Errorf("%w: %w", ErrNameNotAsked, err)}
	}
	if held.Dev != named.Dev || held.Ino != named.Ino {
		return &os.PathError{Op: "close", Path: d.path, Err: ErrRootMoved}
	}
	return nil
}

func (d *heldDir) close() error {
	path, fd := d.path, d.fd
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {

		return heldNotRead{&os.PathError{Op: "stat", Path: path, Err: err}}
	}
	if int(st.Uid) != os.Geteuid() {
		return ErrOwnedByAnother
	}
	if err := unix.Fchmod(fd, 0o700); err != nil {
		return &os.PathError{Op: "chmod", Path: path, Err: err}
	}

	if err := unix.Fstat(fd, &st); err != nil {
		return writtenThen(&os.PathError{Op: "read back", Path: path, Err: err})
	}
	if st.Mode&0o7777 != 0o700 || int(st.Uid) != os.Geteuid() {
		return writtenThen(fmt.Errorf("%w: %s, read back through the descriptor it was closed by (mode %o)", errShapeNotReadBack, path, st.Mode&0o7777))
	}
	return nil
}

func ownedByThisAccount(st os.FileInfo) bool {
	sys, ok := st.Sys().(*syscall.Stat_t)
	return ok && int(sys.Uid) == os.Geteuid()
}
