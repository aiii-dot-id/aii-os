//go:build !windows

package dashboard

import (
	"os"
	"testing"
)

func unreadableForTest(t *testing.T, path string, restoreMode os.FileMode) (restore func()) {
	t.Helper()
	if err := os.Chmod(path, 0o000); err != nil {
		t.Fatal(err)
	}
	restore = func() { _ = os.Chmod(path, restoreMode) }
	t.Cleanup(restore)
	return restore
}

func unwritableDirForTest(t *testing.T, dir string) (restore func()) {
	t.Helper()
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	restore = func() { _ = os.Chmod(dir, 0o700) }
	t.Cleanup(restore)
	return restore
}
