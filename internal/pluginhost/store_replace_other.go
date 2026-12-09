//go:build (linux && !android) || (darwin && !ios)

package pluginhost

import "os"

func replaceStoreFile(src, dst string) error {
	return os.Rename(src, dst)
}
