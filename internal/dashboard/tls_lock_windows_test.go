//go:build windows

package dashboard

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/filelock"
)

func TestLockTLSDirWindowsUsesFilesystemLockAndLeavesParentClean(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "parent")
	tlsDir := filepath.Join(parent, "tls")
	if err := os.MkdirAll(tlsDir, 0o700); err != nil {
		t.Fatal(err)
	}

	unlock, err := lockTLSDir(tlsDir)
	if err != nil {
		t.Fatalf("lockTLSDir: %v", err)
	}

	if matches, _ := filepath.Glob(filepath.Join(parent, ".*.lock")); len(matches) != 0 {
		unlock()
		t.Fatalf("unexpected lock files in parent directory: %v", matches)
	}

	lockPath := filepath.Join(tlsDir, ".tls.lock")
	probe, err := os.OpenFile(lockPath, os.O_RDWR, 0)
	if err != nil {
		unlock()
		t.Fatalf("open %s for probe: %v", lockPath, err)
	}
	if err := filelock.Lock(probe); !errors.Is(err, filelock.ErrHeld) {
		_ = probe.Close()
		unlock()
		t.Fatalf("probe filelock.Lock while lockTLSDir held: got %v, want ErrHeld", err)
	}

	unlock()

	if err := filelock.Lock(probe); err != nil {
		_ = probe.Close()
		t.Fatalf("probe filelock.Lock after unlock: %v", err)
	}
	_ = probe.Close()

	unlock2, err := lockTLSDir(tlsDir)
	if err != nil {
		t.Fatalf("second lockTLSDir after release: %v", err)
	}
	unlock2()
}
