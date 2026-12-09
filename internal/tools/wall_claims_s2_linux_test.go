//go:build linux && !android

package tools

import "testing"

func TestLinuxShellWallFloorClauseByUID(t *testing.T) {
	wantNonRoot := "Your shell runs behind bubblewrap, which restricts file access and has no network rule"
	if got := shellWallFloorClauseForUID(1000); got != wantNonRoot {
		t.Fatalf("non-root clause = %q, want %q", got, wantNonRoot)
	}
	wantRoot := "Because this identity runs as root on Linux, your shell has no operating-system wall (only the best-effort command-text check) and no network rule"
	if got := shellWallFloorClauseForUID(0); got != wantRoot {
		t.Fatalf("root clause = %q, want %q", got, wantRoot)
	}
}
