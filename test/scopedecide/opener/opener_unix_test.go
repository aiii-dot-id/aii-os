//go:build unix

package opener

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestReadRefusesANamedPipeWithinItsDeadline(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.log")
	if err := syscall.Mkfifo(p, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := Read(p, Digest(strings.Repeat("0", 64)))
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "a named pipe, not a regular file") {
			t.Fatalf("a named pipe: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Read of a named pipe with no writer did not end within 2 seconds")
	}
}
