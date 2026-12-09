//go:build linux || darwin || android || ios

package dashboard

import (
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/filelock"
)

const TLSDirLockName = ""

var tlsLockContentionHook func()

func lockTLSDir(tlsDir string) (func(), error) {
	f, err := os.Open(tlsDir)
	if err != nil {
		return nil, fmt.Errorf("open tls dir %s for lock: %w", tlsDir, err)
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("stat tls dir %s for lock: %w", tlsDir, err)
	}
	if !fi.IsDir() {
		_ = f.Close()
		return nil, fmt.Errorf("tls path %s is not a directory", tlsDir)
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
