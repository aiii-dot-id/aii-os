//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/filelock"
)

const (
	destLockName    = ".aii-setup.lock"
	destLockTimeout = 30 * time.Second
)

func acquireDestLock(dest string, wait time.Duration, onContended func()) (func(), error) {
	lockPath := filepath.Join(dest, destLockName)
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open destination lock %s: %w", lockPath, err)
	}
	deadline := time.Now().Add(wait)
	for {
		err := filelock.Lock(f)
		if err == nil {
			var once sync.Once
			return func() {
				once.Do(func() { _ = f.Close() })
			}, nil
		}
		if !errors.Is(err, filelock.ErrHeld) {
			_ = f.Close()
			return nil, fmt.Errorf("lock destination %s: %w", dest, err)
		}
		if onContended != nil {
			onContended()
		}
		if !time.Now().Before(deadline) {
			_ = f.Close()
			return nil, fmt.Errorf("another AII OS setup is already modifying %s: %w", dest, err)
		}
		time.Sleep(25 * time.Millisecond)
	}
}
