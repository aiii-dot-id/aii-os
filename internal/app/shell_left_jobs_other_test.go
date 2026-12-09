//go:build !windows && !(linux && !android)

package app

import (
	"fmt"
	"strings"
	"syscall"
	"testing"
)

func leftJobGroup(t *testing.T, output, _ string) int {
	t.Helper()
	var pid int
	if _, err := fmt.Sscan(strings.TrimSpace(output), &pid); err != nil || pid <= 1 {
		t.Fatalf("the job's pid is the first line of %q: %v", output, err)
	}
	pgid, err := syscall.Getpgid(pid)
	if err != nil {
		t.Fatalf("the job %d's group: %v", pid, err)
	}
	return pgid
}
