//go:build !windows

package atomicfile

import "os"

func NamesOf(path string) (uint64, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return 0, err
	}
	return namesOfInfo(info)
}
