package browsertest

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestReadDevToolsActivePortHandoffSurvivesFirstExit(t *testing.T) {
	profile := t.TempDir()
	exited := make(chan struct{})
	close(exited)

	var alive atomic.Bool
	alive.Store(true)

	go func() {
		time.Sleep(120 * time.Millisecond)
		_ = os.WriteFile(filepath.Join(profile, "DevToolsActivePort"), []byte("43210\r\n/devtools/browser/abc-123\r\n"), 0o600)
	}()

	port, wsPath, err := ReadDevToolsActivePort(profile, exited, alive.Load, 5*time.Second)
	if err != nil {
		t.Fatalf("handoff after first process exit failed: %v", err)
	}
	if port != "43210" || wsPath != "/devtools/browser/abc-123" {
		t.Fatalf("unexpected port=%q wsPath=%q", port, wsPath)
	}
}

func TestReadDevToolsActivePortFailsPromptlyWhenGroupGone(t *testing.T) {
	t.Run("first_process_exits_with_no_descendants", func(t *testing.T) {
		profile := t.TempDir()
		exited := make(chan struct{})
		close(exited)

		t0 := time.Now()
		_, _, err := ReadDevToolsActivePort(profile, exited, func() bool { return false }, 10*time.Second)
		if err == nil {
			t.Fatal("expected error when group is gone")
		}
		if elapsed := time.Since(t0); elapsed > 2*time.Second {
			t.Fatalf("did not fail promptly when group was gone (took %s)", elapsed)
		}
	})

	t.Run("descendant_exits_after_handoff_without_publishing", func(t *testing.T) {
		profile := t.TempDir()
		exited := make(chan struct{})
		close(exited)

		var alive atomic.Bool
		alive.Store(true)
		go func() {
			time.Sleep(120 * time.Millisecond)
			alive.Store(false)
		}()

		t0 := time.Now()
		_, _, err := ReadDevToolsActivePort(profile, exited, alive.Load, 10*time.Second)
		if err == nil {
			t.Fatal("expected error when descendant exited without writing DevToolsActivePort")
		}
		if elapsed := time.Since(t0); elapsed > 2*time.Second {
			t.Fatalf("did not fail promptly after descendant exited (took %s)", elapsed)
		}
	})
}
