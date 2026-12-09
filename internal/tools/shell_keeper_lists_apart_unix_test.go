//go:build !windows

package tools

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestOneTestsRealJobCannotReachAnotherTestsFake(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "release")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	st := &ShellTool{timeout: 20 * time.Second, sandbox: t.TempDir()}
	st.left.sweep = time.Millisecond
	t.Cleanup(func() { _, _ = st.left.end(0) })
	run(t, st, `cat <'`+fifo+`' >/dev/null 2>&1 &`)
	if js := kept(st); len(js) != 1 || js[0].state != jobRetained {
		t.Fatalf("fixture: want one retained job, got %+v", js)
	}

	f, _ := inertJobs(t, 1)
	var mu sync.Mutex
	var foreign []int
	f.mu.Lock()
	f.onRead = func(ns []int) {
		mu.Lock()
		defer mu.Unlock()
		for _, n := range ns {
			if n < 1<<30 {
				foreign = append(foreign, n)
			}
		}
	}
	f.mu.Unlock()
	reached := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(foreign)
	}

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
			t.Fatal("fixture: the job did not open its FIFO within ten seconds")
		}
	}
	for deadline := time.Now().Add(10 * time.Second); len(kept(st)) != 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the other list did not retire its ended job within ten seconds; reads of it that reached this test's inert system: %d", reached())
		}
	}
	if n := reached(); n != 0 {
		t.Fatalf("a sweep of a list this test did not give the inert system read it %d times", n)
	}
}
