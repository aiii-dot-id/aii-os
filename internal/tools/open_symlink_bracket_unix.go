//go:build unix

package tools

import "os"

type symlinkID struct {
	dev       uint64
	ino       uint64
	ctimeSec  int64
	ctimeNsec int64
	hasBirth  bool
	birthSec  int64
	birthNsec int64
	mode      uint32
	size      int64
}

var bracketSymlinkHook func(phase, name string)

func (d *listDir) readBracketedSymlink(name string, lst os.FileInfo) (os.FileInfo, string, bool) {
	if lst == nil || lst.Mode()&os.ModeSymlink == 0 {
		return nil, "", false
	}
	id1, ok1 := symlinkIdentity(lst)
	if !ok1 {
		return lst, "", true
	}
	if hook := bracketSymlinkHook; hook != nil {
		hook("before_readlink", name)
	}
	target, err := d.root.Readlink(name)
	if err != nil {
		return lst, "", true
	}
	if hook := bracketSymlinkHook; hook != nil {
		hook("after_readlink", name)
	}
	lst2, err := d.root.Lstat(name)
	if err != nil || lst2.Mode()&os.ModeSymlink == 0 {
		return lst, "", true
	}
	id2, ok2 := symlinkIdentity(lst2)
	if !ok2 || id1 != id2 || !lst.ModTime().Equal(lst2.ModTime()) {
		return lst, "", true
	}
	return lst, target, true
}
