//go:build !windows

package test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

const octalDiagnostic = "value too great for base"

func octalAfterHolder(finish func(), h *reapHolder, output *lockedBuffer) error {
	finish()
	select {
	case <-h.done:
	default:
		return errors.New("the holder's output is not whole: its Wait has not returned")
	}
	if text := output.String(); strings.Contains(text, octalDiagnostic) {
		return fmt.Errorf("the grace was read as octal:\n%s", text)
	}
	return nil
}

func TestAHeldRunsLateDiagnosticFailsTheCheckMadeAfterItsHolderEnds(t *testing.T) {
	dir := t.TempDir()
	fifo, written := filepath.Join(dir, "release"), filepath.Join(dir, "written")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	var output lockedBuffer
	h, skip := startHeld(t, heldOptions{dir: dir, env: os.Environ(), out: &output},
		"sh", "-c", `( read _ < "$0"; echo "`+octalDiagnostic+`"; : > "$1" ) & exit 0`, fifo, written)
	if skip != "" {
		t.Skip(skip)
	}
	var once sync.Once
	finish := func() {
		once.Do(func() {
			reapFixture(t, h)
			if err := h.close(); err != nil {
				t.Errorf("the holder did not end cleanly: %v", err)
			}
		})
	}
	t.Cleanup(finish)

	select {
	case c := <-h.exit:
		if c != 0 {
			t.Fatalf("fixture: the run failed: exit status %d\n%s", c, output.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("fixture: the run did not exit within ten seconds")
	}
	if strings.Contains(output.String(), octalDiagnostic) {
		t.Fatal("fixture: the diagnostic was in the output at the run's exit")
	}
	release := func() {

		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
			w, err := os.OpenFile(fifo, os.O_WRONLY|syscall.O_NONBLOCK, 0)
			if err == nil {
				_ = w.Close()
				break
			}
			if !errors.Is(err, syscall.ENXIO) {
				t.Fatalf("fixture: the FIFO's write end: %v", err)
			}
			if time.Now().After(deadline) {
				t.Fatal("fixture: the run's process did not open its FIFO within ten seconds")
			}
		}
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
			if _, err := os.Stat(written); err == nil {
				return
			}
			if time.Now().After(deadline) {
				t.Fatal("fixture: the run's process did not write within ten seconds of its release")
			}
		}
	}

	err := octalAfterHolder(func() { release(); finish() }, h, &output)
	if err == nil || !strings.Contains(err.Error(), "read as octal") {
		t.Fatalf("the check made after the holder ended did not reject a diagnostic written as it ended: %v", err)
	}
}
