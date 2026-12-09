package atomicfile

import (
	"errors"
	"fmt"
	"os"

	"github.com/aiii-dot-id/aii-os/internal/fileperm"
)

func WriteReplace(path string, data []byte, perm os.FileMode) (published bool, err error) {
	tmp, err := stage(path, data, perm)
	if err != nil {
		return false, err
	}
	published, err = replaceStaged(tmp, path)
	return published, unstage(tmp, err)
}

func WriteNew(path string, data []byte, perm os.FileMode) (published bool, err error) {
	tmp, err := stage(path, data, perm)
	if err != nil {
		return false, err
	}
	published, err = PublishNew(tmp, path)
	return published, unstage(tmp, err)
}

func stage(path string, data []byte, perm os.FileMode) (tmp string, err error) {
	f, err := fileperm.CreateTempForReplacement(path)
	if err != nil {
		return "", fmt.Errorf("create temporary file: %w", err)
	}

	created := f.Name()
	closed := false
	defer func() {
		if err == nil {
			return
		}
		if !closed {
			f.Close()
		}
		err = unstage(created, err)
	}()
	if perm&0o077 == 0 {
		if err := fileperm.RestrictToOwner(f); err != nil {
			return "", fmt.Errorf("restrict temporary file to its owner: %w", err)
		}
	}
	if err := f.Chmod(perm); err != nil {
		return "", fmt.Errorf("set temporary file mode: %w", err)
	}
	if _, err := f.Write(data); err != nil {
		return "", fmt.Errorf("write temporary file: %w", err)
	}
	if err := syncStaged(f); err != nil {
		return "", fmt.Errorf("sync temporary file: %w", err)
	}
	closed = true
	if err := f.Close(); err != nil {
		return "", fmt.Errorf("close temporary file: %w", err)
	}
	return created, nil
}

var syncStaged = (*os.File).Sync

type LeftoverError struct {
	Path string
	Err  error
}

func (e *LeftoverError) Error() string { return "remove temporary file: " + e.Err.Error() }
func (e *LeftoverError) Unwrap() error { return e.Err }

func unstage(tmp string, err error) error {
	if err == nil {
		return nil
	}
	if rerr := os.Remove(tmp); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
		return errors.Join(err, &LeftoverError{Path: tmp, Err: rerr})
	}
	return err
}
