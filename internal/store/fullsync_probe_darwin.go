//go:build darwin || ios

package store

import (
	"fmt"
	"os"
	"syscall"
)

func probeFullSync(path string) (err error) {
	dir, err := probeDir(path)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".fullsync-probe-*")
	if err != nil {
		return fmt.Errorf("make the test file: %w", err)
	}
	defer func() {
		cerr := f.Close()
		rerr := os.Remove(f.Name())
		if err == nil && cerr != nil {
			err = fmt.Errorf("close the test file: %w", cerr)
		}
		if err == nil && rerr != nil {
			err = fmt.Errorf("remove the test file: %w", rerr)
		}
	}()
	if _, err := f.Write([]byte{0}); err != nil {
		return fmt.Errorf("write the test file: %w", err)
	}
	if _, _, errno := syscall.Syscall(syscall.SYS_FCNTL, f.Fd(), syscall.F_FULLFSYNC, 0); errno != 0 {
		return &fullSyncRefused{errno}
	}
	return nil
}
