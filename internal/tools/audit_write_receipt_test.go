//go:build linux

package tools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Both paths stay inside this test's sandbox. The write should refuse a
// final-component symlink immediately; its optional receipt must not first
// follow that link and wait forever for a FIFO writer.
func TestAuditWriteReceiptDoesNotReadARefusedSymlink(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "fixture.pipe")
	link := filepath.Join(dir, "output.txt")
	if err := syscall.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(fifo, link); err != nil {
		t.Fatal(err)
	}
	reg := NewRegistry(dir, nil, Timeouts{})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	done := make(chan Result, 1)
	go func() {
		res, err := reg.Execute(ctx, "write", map[string]any{"file_path": link, "content": "replacement"})
		if err != nil {
			res.Error = err.Error()
		}
		done <- res
	}()
	var got Result
	select {
	case got = <-done:
		if !strings.Contains(got.Error, "symlink") {
			t.Fatalf("expected protected write refusal, got %+v", got)
		}
		t.Log("write refused symlink without opening the FIFO")
	case <-time.After(5 * time.Second):
		live := ctx.Err() == nil
		t.Errorf("write is still blocked in receipt read after 5 s (context live: %v)", live)
		releaseAndJoin(t, fifo, cancel, done)
		if !live {
			t.Error("the context ended before the watchdog fired")
		}
	}
	if _, err := os.Lstat(link); err != nil {
		t.Fatal(err)
	}
}

func releaseAndJoin(t *testing.T, fifo string, cancel context.CancelFunc, done <-chan Result) {
	t.Helper()
	cancel()
	released, tryRelease := false, true
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	limit := time.After(2 * time.Second)
	for {
		if tryRelease {
			fd, err := syscall.Open(fifo, syscall.O_WRONLY|syscall.O_NONBLOCK, 0600)
			switch {
			case err == nil:
				released = true
				if err = syscall.Close(fd); err != nil {
					t.Error(err)
				}
			case !errors.Is(err, syscall.ENXIO):
				t.Errorf("fixture reader cleanup failed: %v", err)
				tryRelease = false
			}
		}
		select {
		case got := <-done:
			if released {
				t.Logf("returned after a writer released the FIFO: %s", got.Error)
			} else {
				t.Logf("returned on cancel; no reader ever held the FIFO: %s", got.Error)
			}
			return
		case <-limit:
			t.Fatal("the write did not return within 2 s of its cancel and release")
		case <-tick.C:
		}
	}
}
