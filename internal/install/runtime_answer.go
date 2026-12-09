package install

import (
	"io/fs"
	"path/filepath"
)

type RuntimeDirAnswer int

const (
	RuntimeDirOwn RuntimeDirAnswer = iota

	RuntimeDirAnothers

	RuntimeDirNotLookedUp

	RuntimeDirExposed
)

func runtimeDirAnswerOf(rt string, euid uint32, owner func(string) (uint32, error), resolve func(string) (string, error), above func(string) (uint32, fs.FileMode, error)) (RuntimeDirAnswer, error) {
	answer, _, err := runtimeDirResolvedOf(rt, euid, owner, resolve, above)
	return answer, err
}

func runtimeDirResolvedOf(rt string, euid uint32, owner func(string) (uint32, error), resolve func(string) (string, error), above func(string) (uint32, fs.FileMode, error)) (RuntimeDirAnswer, string, error) {
	uid, err := owner(rt)
	if err != nil {
		return RuntimeDirNotLookedUp, "", err
	}
	if uid != euid {
		return RuntimeDirAnothers, "", nil
	}
	real, err := resolve(rt)
	if err != nil {
		return RuntimeDirNotLookedUp, "", err
	}

	if _, mode, err := above(real); err != nil {
		return RuntimeDirNotLookedUp, "", err
	} else if !mode.IsDir() || (mode.Perm()&0o022 != 0 && mode&fs.ModeSticky == 0) {
		return RuntimeDirExposed, "", nil
	}
	if answer, err := runtimeDirAncestry(filepath.Dir(real), euid, above); answer != RuntimeDirOwn {
		return answer, "", err
	}
	spelled := filepath.Clean(rt)
	uid, mode, err := above(spelled)
	if err != nil {
		return RuntimeDirNotLookedUp, "", err
	}
	if mode&fs.ModeSymlink != 0 && uid != 0 && uid != euid {
		return RuntimeDirExposed, "", nil
	}
	if answer, err := runtimeDirAncestry(filepath.Dir(spelled), euid, above); answer != RuntimeDirOwn {
		return answer, "", err
	}
	return RuntimeDirOwn, real, nil
}

func runtimeDirAncestry(dir string, euid uint32, above func(string) (uint32, fs.FileMode, error)) (RuntimeDirAnswer, error) {
	for d := dir; ; d = filepath.Dir(d) {
		uid, mode, err := above(d)
		if err != nil {
			return RuntimeDirNotLookedUp, err
		}
		if uid != 0 && uid != euid {
			return RuntimeDirExposed, nil
		}
		if mode&fs.ModeSymlink == 0 && mode.Perm()&0o022 != 0 && mode&fs.ModeSticky == 0 {
			return RuntimeDirExposed, nil
		}
		if filepath.Dir(d) == d {
			break
		}
	}
	return RuntimeDirOwn, nil
}
