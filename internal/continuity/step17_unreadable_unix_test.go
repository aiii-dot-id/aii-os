//go:build !windows

package continuity

import (
	"os"
	"path/filepath"
	"testing"
)

func unreadableBackupsDir(t *testing.T) string {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("running as root (euid 0): mode 000 on the parent folder does not deny os.Lstat")
	}
	parent := filepath.Join(t.TempDir(), "unreadable")
	backups := filepath.Join(parent, BackupsDirName)
	if err := os.MkdirAll(backups, 0o700); err != nil {
		t.Fatalf("FIXTURE: mkdir %s: %v", backups, err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(parent, 0o700); err != nil {
			t.Errorf("CLEANUP: restore mode on %s: %v", parent, err)
		}
	})
	if err := os.Chmod(parent, 0o000); err != nil {
		t.Fatalf("FIXTURE: chmod 000 %s: %v", parent, err)
	}
	return backups
}
