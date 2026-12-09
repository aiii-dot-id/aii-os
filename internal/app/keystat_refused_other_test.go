//go:build !windows

package app

import (
	"os"
	"path/filepath"
	"testing"
)

func keyStatRefused(t *testing.T, dir, name string) string {
	t.Helper()
	if err := os.WriteFile(dir, []byte("not-a-dir"), 0o600); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, name)
}
