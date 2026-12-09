//go:build linux && !android

package tools

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestStartupWallProbeOwnsItsLauncher(t *testing.T) {
	t.Cleanup(ShellWallAsAccountForTest())
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if err := os.Symlink("/bin/true", filepath.Join(dir, "nsenter")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, line, info, want string }{
		{"unrecognized_ready", "other", "", "ended before"},
		{"missing_info", "event=walled", "", "within"},
		{"ready", "event=walled", "printf '{\"child-pid\":%d}\\n' \"$$\" >&3", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pidFile := filepath.Join(dir, "pid-"+tc.name)
			script := fmt.Sprintf("#!/bin/sh\necho \"$$\" > %q\n%s\necho '%s'\nexec /bin/sleep 5\n", pidFile, tc.info, tc.line)
			if err := os.WriteFile(filepath.Join(dir, "bwrap"), []byte(script), 0755); err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			err := ProbeShellWall(dir, ShellWallSettings{StartSeconds: 1})
			if (tc.want == "" && err != nil) || (tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want))) {
				t.Fatalf("result %v, wanted %q", err, tc.want)
			}
			if elapsed := time.Since(start); elapsed > 2500*time.Millisecond {
				t.Fatalf("probe took %v with a one-second handshake bound", elapsed)
			}
			raw, err := os.ReadFile(pidFile)
			if err != nil {
				t.Fatal(err)
			}
			pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
			if err != nil || pid <= 1 {
				t.Fatalf("invalid fixture pid %q", raw)
			}
			if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
				t.Fatalf("launcher %d was not reaped: %v", pid, err)
			}
		})
	}
}
