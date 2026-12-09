//go:build windows

package atomicfile

import "os"

func SyncDir(string) error { return nil }

func SyncRoot(root *os.Root) error {
	if root == nil {
		return os.ErrInvalid
	}
	return nil
}
