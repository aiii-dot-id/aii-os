package fileperm

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

var ErrNotOwnerOnly = errors.New("the directory was not found closed to other accounts")

func EnsureOwnerOnlyDir(dir string) error {
	st, err := os.Stat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		if err := MkdirOwnerOnly(dir); err != nil && !errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("create %s: %w", dir, err)
		}
		st, err = os.Stat(dir)
	}
	if err != nil {
		return fmt.Errorf("inspect %s: %w", dir, err)
	}
	if !st.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}
	ok, err := IsOwnerOnlyDir(dir)
	if err != nil {
		return fmt.Errorf("inspect %s: %w", dir, err)
	}
	if !ok {
		return fmt.Errorf("%w: %s", ErrNotOwnerOnly, dir)
	}
	return nil
}

var ErrOwnedByAnother = errors.New("the directory belongs to another account")

var ErrRootMoved error = rootMoved{}

type rootMoved struct{}

func (rootMoved) Error() string { return "no longer leads to the folder that was held" }

func (rootMoved) Is(target error) bool { return target == ErrChangedDuringClose }

var errShapeNotReadBack error = shapeNotReadBack{}

type shapeNotReadBack struct{}

func (shapeNotReadBack) Error() string { return "the required permissions did not read back" }

func (shapeNotReadBack) Is(target error) bool { return target == ErrNotOwnerOnly }

var ErrNameNotAsked = errors.New("could not be checked to see whether it still leads to the folder that was being closed")

type heldNotRead struct{ err error }

func (e heldNotRead) Error() string { return e.err.Error() }

func (e heldNotRead) Unwrap() error { return e.err }

func (heldNotRead) HeldNotRead() bool { return true }

type inspectionNotFinished struct{ err error }

func (e inspectionNotFinished) Error() string { return e.err.Error() }

func (e inspectionNotFinished) Unwrap() error { return e.err }

func (inspectionNotFinished) InspectionNotFinished() bool { return true }

func insideApart(found error) error {
	name, inside := splitFound(found)
	if inside == nil || entryFound(inside) {
		return found
	}
	inside = inspectionNotFinished{inside}
	if name == nil {
		return inside
	}
	return fmt.Errorf("%w; and inside the folder that was being closed: %w", name, inside)
}

func splitFound(found error) (name, inside error) {
	if found == nil {
		return nil, nil
	}
	isName := func(err error) bool {
		return errors.Is(err, ErrRootMoved) || errors.Is(err, ErrNameNotAsked)
	}
	if u, ok := found.(interface{ Unwrap() []error }); ok {
		if parts := u.Unwrap(); len(parts) == 2 && isName(parts[0]) {
			return parts[0], parts[1]
		}
	}
	if isName(found) {
		return found, nil
	}
	return nil, found
}

func entryFound(err error) bool {
	if err == nil {
		return false
	}
	if pe, ok := err.(*os.PathError); ok {
		for _, class := range []error{ErrLinkOrJunction, ErrSharedFile, ErrEntryOfAnother, ErrEntryUnexamined} {
			if errors.Is(pe.Err, class) {
				return true
			}
		}
	}
	switch u := err.(type) {
	case interface{ Unwrap() error }:
		return entryFound(u.Unwrap())
	case interface{ Unwrap() []error }:
		for _, e := range u.Unwrap() {
			if entryFound(e) {
				return true
			}
		}
	}
	return false
}

type readBackNotShown struct{ err error }

func (e readBackNotShown) Error() string { return e.err.Error() }

func (e readBackNotShown) Unwrap() error { return e.err }

func (readBackNotShown) ReadBackNotShown() bool { return true }

type afterTheWrite struct{ err error }

func (e afterTheWrite) Error() string { return e.err.Error() }

func (e afterTheWrite) Unwrap() error { return e.err }

func writtenThen(err error) error { return afterTheWrite{err} }

var ErrEntryOfAnother = errors.New("belongs to another account")

var ErrEntryUnexamined = errors.New("this account may not examine it")

var errNotPlainDir = errors.New("not a plain directory")

var closeDir = (*heldDir).close

var afterTheRead = func() {}

const closePasses = 3

func readUntilUnchanged(h *heldDir) error {
	for pass := 1; ; pass++ {
		if err := h.account(); err != nil {
			return err
		}
		afterTheRead()
		err := h.unchanged()
		if err == nil || pass == closePasses || !errors.Is(err, ErrChangedDuringClose) {
			return err
		}
		h.forget()
	}
}

var settledDir = (*heldDir).settled

func CloseOwnerOnlyDir(dir string) (changed bool, err error) {
	st, err := os.Lstat(dir)
	if err != nil {
		return false, fmt.Errorf("inspect %s: %w", dir, err)
	}
	if !st.IsDir() {
		return false, fmt.Errorf("%s is not a directory (%s)", dir, st.Mode().Type())
	}

	if !ownedByThisAccount(st) {
		return false, fmt.Errorf("%w: %s", ErrOwnedByAnother, dir)
	}
	h, err := holdDir(dir)
	if err != nil {
		return false, fmt.Errorf("inspect %s: %w", dir, err)
	}
	defer h.release()
	ok, err := h.ownerOnly()
	if err != nil {
		return false, fmt.Errorf("inspect %s: %w", dir, err)
	}
	if ok {
		return false, nil
	}

	if err := readUntilUnchanged(h); err != nil {
		return false, fmt.Errorf("close %s to other accounts: %w", dir, err)
	}
	werr := closeDir(h)
	if werr != nil && !errors.As(werr, new(afterTheWrite)) {
		return false, fmt.Errorf("close %s to other accounts: %w", dir, werr)
	}

	var back error
	if werr != nil {
		back = fmt.Errorf("read back %s after closing it: %w", dir, werr)
	} else if ok, rerr := h.ownerOnly(); rerr != nil {
		back = fmt.Errorf("read back %s after closing it: %w", dir, rerr)
	} else if !ok {
		back = fmt.Errorf("%w: %s, read back after closing it", errShapeNotReadBack, dir)
	}

	h.nameOnly = back != nil
	if back != nil {

		back = readBackNotShown{back}
	}

	found := insideApart(settledDir(h))
	switch {
	case back == nil && found == nil:
		return true, nil
	case back == nil && errors.Is(found, ErrNameNotAsked):

		return true, fmt.Errorf("after %s was closed and its permissions read back: %w", dir, found)
	case back == nil:
		return true, fmt.Errorf("read back %s after closing it: %w", dir, found)
	case found == nil:
		return true, back
	}

	return true, fmt.Errorf("%w; and of the name it was opened by: %w", back, found)
}

func MkdirOwnerOnlyIfAbsent(dir string) error {
	return mkdirOwnerOnlyIfAbsent(dir, MkdirOwnerOnly)
}

func mkdirOwnerOnlyIfAbsent(dir string, createDir func(string) error) error {
	if dir == "" || dir == "." {
		return nil
	}
	clean := filepath.Clean(dir)

	var missing []string
	cur := clean
	for {
		st, err := os.Stat(cur)
		if err == nil {
			if !st.IsDir() {
				return fmt.Errorf("%s is not a directory", cur)
			}
			break
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("inspect %s: %w", cur, err)
		}
		missing = append(missing, cur)
		parent := filepath.Dir(cur)
		if parent == cur {
			return fmt.Errorf("inspect %s: %w", cur, err)
		}
		cur = parent
	}

	for i := len(missing) - 1; i >= 0; i-- {
		target := missing[i]
		if err := createDir(target); err != nil {
			if errors.Is(err, fs.ErrExist) {
				return fmt.Errorf("create %s: appeared unexpectedly during creation: %w", target, err)
			}
			return fmt.Errorf("create %s: %w", target, err)
		}
	}
	return nil
}
