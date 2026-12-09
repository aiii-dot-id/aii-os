//go:build !windows

package dashboard

import (
	"os"
	"testing"
)

func openDescriptors(t *testing.T) int {
	t.Helper()
	fds, err := os.ReadDir("/dev/fd")
	if err != nil {
		t.Skipf("this system lists no /dev/fd: %v", err)
	}
	return len(fds)
}
