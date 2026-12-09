package fileperm

import "path/filepath"

func StagingPrefix(path string) string {
	return "." + filepath.Base(path) + ".tmp-"
}
