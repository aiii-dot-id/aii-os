//go:build windows

package dashboard

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/filelock"
)

const tlsDirLockName = ".tls.lock"

const TLSDirLockName = tlsDirLockName

var tlsLockContentionHook func()

func lockTLSDir(tlsDir string) (func(), error) {
	fi, err := os.Stat(tlsDir)
	if err != nil {
		return nil, fmt.Errorf("stat tls dir %s for lock: %w", tlsDir, err)
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("tls path %s is not a directory", tlsDir)
	}
	lockPath := filepath.Join(tlsDir, tlsDirLockName)
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open tls lock %s: %w", lockPath, err)
	}
	deadline := time.Now().Add(30 * time.Second)
	wait := 5 * time.Millisecond
	for {
		err := filelock.Lock(f)
		if err == nil {
			return func() { _ = f.Close() }, nil
		}
		if !errors.Is(err, filelock.ErrHeld) {
			_ = f.Close()
			return nil, fmt.Errorf("lock tls dir %s: %w", tlsDir, err)
		}
		if tlsLockContentionHook != nil {
			tlsLockContentionHook()
		}
		if time.Now().After(deadline) {
			_ = f.Close()
			return nil, fmt.Errorf("lock tls dir %s: timed out waiting for lock: %w", tlsDir, err)
		}
		time.Sleep(wait)
		if wait < 50*time.Millisecond {
			wait *= 2
		}
	}
}
