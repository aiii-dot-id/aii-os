//go:build darwin && !ios

package updates

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestDarwinParsePIDPath(t *testing.T) {
	got, err := parseDarwinPIDPath([]byte("/usr/local/bin/aii\x00trailing"))
	if err != nil {
		t.Fatalf("valid NUL-terminated path failed: %v", err)
	}
	if got != "/usr/local/bin/aii" {
		t.Fatalf("got %q, want %q", got, "/usr/local/bin/aii")
	}
	if _, err := parseDarwinPIDPath([]byte{0, 'x'}); err == nil {
		t.Fatal("leading NUL must fail closed as empty path")
	}
	if _, err := parseDarwinPIDPath(nil); err == nil {
		t.Fatal("empty buffer must fail closed")
	}
	if _, err := parseDarwinPIDPath(bytes.Repeat([]byte{'a'}, 16)); err == nil {
		t.Fatal("unterminated buffer must fail closed")
	}
}

func TestDarwinRunningImageMatchesTarget(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	matched, err := osRunningImageMatchesTarget(target{exe: exe})
	if err != nil || !matched {
		t.Fatalf("current executable (%s): got (%v, %v), want (true, nil)", exe, matched, err)
	}

	other := filepath.Join(t.TempDir(), "other-binary")
	if err := os.WriteFile(other, []byte("distinct image"), 0o700); err != nil {
		t.Fatal(err)
	}
	matched, err = osRunningImageMatchesTarget(target{exe: other})
	if err != nil || matched {
		t.Fatalf("distinct file (%s): got (%v, %v), want (false, nil)", other, matched, err)
	}

	if matched, err := osRunningImageMatchesTarget(target{}); err == nil || matched {
		t.Fatalf("empty target: got (%v, %v), want (false, non-nil error)", matched, err)
	}

	if runningImageMatchesTarget != nil {
		t.Fatal("expected runningImageMatchesTarget seam to be nil")
	}
	dir := t.TempDir()
	previous := filepath.Join(dir, previousFile)
	if err := os.WriteFile(previous, []byte("keep recovery executable"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := UnsettledBesideProgram(dir); !errors.Is(err, ErrBootRecoveryPending) {
		t.Fatalf("pre-marker UnsettledBesideProgram: got %v, want %v", err, ErrBootRecoveryPending)
	}
	WriteBootMarker(dir)
	if err := UnsettledBesideProgram(dir); err != nil {
		t.Fatalf("healthy WriteBootMarker did not release recovery: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, markerFile)); err != nil {
		t.Fatalf("boot marker missing after WriteBootMarker: %v", err)
	}
	if _, err := os.Stat(previous); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("previous recovery file still present after WriteBootMarker: %v", err)
	}
}
