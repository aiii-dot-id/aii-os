//go:build linux && !android

package install

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

var runtimeDirOwner = func(dir string) (uid uint32, err error) {
	st, err := os.Stat(dir)
	if err != nil {
		return 0, err
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, errors.New("the stat names no owner")
	}
	return sys.Uid, nil
}

func AnothersRuntimeDir(rt string) bool { return anothersRuntimeDir(rt) }

func runtimeDirAbove(dir string) (uint32, fs.FileMode, error) {
	st, err := os.Lstat(dir)
	if err != nil {
		return 0, 0, err
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, errors.New("the stat names no owner")
	}
	return sys.Uid, st.Mode(), nil
}

func RuntimeDirOwnership(rt string) (RuntimeDirAnswer, error) {
	answer, _, err := RuntimeDirResolved(rt)
	return answer, err
}

func RuntimeDirResolved(rt string) (RuntimeDirAnswer, string, error) {
	return runtimeDirResolvedOf(rt, uint32(os.Geteuid()), runtimeDirOwner, filepath.EvalSymlinks, runtimeDirAbove)
}
