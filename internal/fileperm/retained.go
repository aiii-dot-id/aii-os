package fileperm

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

var ErrLinkOrJunction = errors.New("a link or a junction, which is never followed")

var ErrSharedFile = errors.New("is a file that also has another file name")

func CloseRetainedToOthers(path string) (changed bool, err error) {
	return closeRetained(path)
}

func RetainedClosedToOthers(path string) (bool, error) {
	return retainedClosed(path)
}

func HoldRetainedRoots(data, backups string) (release func(), err error) {
	return holdRetainedRoots(data, backups)
}

func leadsInside(root, own, target string) bool {
	under := func(dir, name string) bool {
		return len(name) > len(dir)+1 && name[:len(dir)] == dir && name[len(dir)] == '\\'
	}
	underFold := func(dir, name string) bool {
		return len(name) > len(dir)+1 && strings.EqualFold(name[:len(dir)], dir) && name[len(dir)] == '\\'
	}
	if root == "" || !under(root, target) {
		return false
	}
	return !strings.EqualFold(own, target) && !underFold(target, own)
}

var ErrChangedDuringClose = errors.New("changed after it was read and before the folder was closed")

var ErrUnverifiedJunction error = unverifiedJunction{}

type unverifiedJunction struct{}

func (unverifiedJunction) Error() string {
	return "a junction that could not be followed, so where it leads could not be verified"
}

func (unverifiedJunction) Is(target error) bool { return target == ErrLinkOrJunction }

type seenEntry struct {
	volume, high, low uint32
	dir, redirect     bool
	links             uint32
}

func entryStillAsRead(read, now seenEntry) error {
	if read.volume != now.volume || read.high != now.high || read.low != now.low ||
		read.dir != now.dir || read.redirect != now.redirect {
		return ErrChangedDuringClose
	}
	if !now.dir && !now.redirect && now.links > 1 {
		return fmt.Errorf("%w: %w", ErrChangedDuringClose, ErrSharedFile)
	}
	return nil
}

func firstChangedName(read, now []string) (name string, changed bool) {
	a, b := slices.Sorted(slices.Values(read)), slices.Sorted(slices.Values(now))
	for i := 0; i < len(a) || i < len(b); i++ {
		switch {
		case i >= len(a):
			return b[i], true
		case i >= len(b):
			return a[i], true
		case a[i] != b[i]:
			return min(a[i], b[i]), true
		}
	}
	return "", false
}

func oneNameAtTheWrite(dir bool, links uint32) error {
	if !dir && links > 1 {
		return ErrSharedFile
	}
	return nil
}
