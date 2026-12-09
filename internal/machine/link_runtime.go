package machine

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/aiii-dot-id/aii-os/internal/install"
)

var ErrNoRuntimeDir = errors.New("XDG_RUNTIME_DIR is not set to an absolute path, so the machine service's link has no place here")

var ErrAnothersRuntimeDir = errors.New("XDG_RUNTIME_DIR names a directory that belongs to another account, so the machine service's link has nowhere to lie")

const runtimeDirRule = "XDG_RUNTIME_DIR must name this account's own runtime folder, as a login session of this account sets it."

const RuntimeDirRemedy = "start the identity again with XDG_RUNTIME_DIR naming this account's own runtime folder, as a login session of this account sets it; until then this identity does not start the service"

type AnothersRuntimeDirError struct {
	Dir string
}

func (e *AnothersRuntimeDirError) Reason() string {
	return fmt.Sprintf("XDG_RUNTIME_DIR names %s, which belongs to another account, so the machine service's link has no place here", e.Dir)
}

func (e *AnothersRuntimeDirError) Error() string { return e.Reason() + ". " + runtimeDirRule }

func (e *AnothersRuntimeDirError) Is(target error) bool { return target == ErrAnothersRuntimeDir }

type RuntimeDirOwnerUnknownError struct {
	Dir string
	Err error
}

func (e *RuntimeDirOwnerUnknownError) Reason() string {
	return fmt.Sprintf("XDG_RUNTIME_DIR names %s, and who owns it could not be looked up: %v, so the machine service's link is not placed there", e.Dir, e.Err)
}

func (e *RuntimeDirOwnerUnknownError) Error() string { return e.Reason() + ". " + runtimeDirRule }

type RuntimeDirExposedError struct {
	Dir string
}

func (e *RuntimeDirExposedError) Reason() string {
	return fmt.Sprintf("XDG_RUNTIME_DIR names %s, and a folder above it can be changed by another account, so the machine service's link has no place here", e.Dir)
}

func (e *RuntimeDirExposedError) Error() string { return e.Reason() + ". " + runtimeDirRule }

func RuntimeDirRefusal(err error) (string, bool) {
	var a *AnothersRuntimeDirError
	var u *RuntimeDirOwnerUnknownError
	var x *RuntimeDirExposedError
	switch {
	case errors.As(err, &a):
		return a.Reason(), true
	case errors.As(err, &u):
		return u.Reason(), true
	case errors.As(err, &x):
		return x.Reason(), true
	}
	return "", false
}

func linkRuntimeDir(rt string, anothers func(string) bool) (string, error) {
	return linkRuntimeDirAsked(rt, func(dir string) (install.RuntimeDirAnswer, error) {
		if anothers(dir) {
			return install.RuntimeDirAnothers, nil
		}
		return install.RuntimeDirOwn, nil
	})
}

func linkRuntimeDirAsked(rt string, ask func(string) (install.RuntimeDirAnswer, error)) (string, error) {
	return linkRuntimeDirCarried(rt, func(dir string) (install.RuntimeDirAnswer, string, error) {
		answer, err := ask(dir)
		return answer, dir, err
	})
}

func linkRuntimeDirCarried(rt string, ask func(string) (install.RuntimeDirAnswer, string, error)) (string, error) {
	if !filepath.IsAbs(rt) {
		return "", ErrNoRuntimeDir
	}
	answer, dir, err := ask(rt)
	switch answer {
	case install.RuntimeDirOwn:
		if filepath.IsAbs(dir) {
			return dir, nil
		}
	case install.RuntimeDirAnothers:
		return "", &AnothersRuntimeDirError{Dir: rt}
	case install.RuntimeDirExposed:
		return "", &RuntimeDirExposedError{Dir: rt}
	}
	return "", &RuntimeDirOwnerUnknownError{Dir: rt, Err: err}
}
