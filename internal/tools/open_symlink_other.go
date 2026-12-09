//go:build unix && !linux && !android

package tools

import "os"

func (d *listDir) readListSymlink(name string, lst os.FileInfo) (os.FileInfo, string, bool) {
	return d.readBracketedSymlink(name, lst)
}
