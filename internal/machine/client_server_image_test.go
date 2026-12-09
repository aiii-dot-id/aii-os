//go:build (linux && !android) || (darwin && !ios) || windows

package machine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestClientServerImageReadErrorRefusesDialWithoutRelaunch(t *testing.T) {
	base := "/tmp"
	if runtime.GOOS == "windows" {
		base = ""
	}
	root, err := os.MkdirTemp(base, "aiim")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	if runtime.GOOS == "linux" {
		rt := filepath.Join(root, "run")
		if err := os.Mkdir(rt, 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("XDG_RUNTIME_DIR", rt)
	}
	dir := filepath.Join(root, "m")
	slot := filepath.Join(root, "identity-0")
	if err := os.Mkdir(slot, 0o700); err != nil {
		t.Fatal(err)
	}
	kp := newKey(t)

	srvCtx, stopSrv := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() {
		served <- NewServer(Options{
			Dir:          dir,
			StartupSlots: func() ([]string, error) { return []string{slot}, nil },
		}).Serve(srvCtx)
	}()
	t.Cleanup(func() { stopSrv(); <-served })

	if _, err := Register(t.Context(), dir, slot, kp, "", 5*time.Second); err != nil {
		t.Fatalf("wait for test server: %v", err)
	}

	t.Run("read error fails closed and does not trigger relaunch", func(t *testing.T) {
		var relaunches atomic.Int32
		c := NewClient(ClientOptions{
			Dir:           dir,
			Slot:          slot,
			Key:           kp,
			PollEvery:     20 * time.Millisecond,
			RelaunchAfter: 10 * time.Millisecond,
			Relaunch: func() error {
				relaunches.Add(1)
				return nil
			},
			ServerImage: func() (string, error) {
				return "", errors.New("broken autostart registration")
			},
		})
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); c.Run(ctx) }()
		t.Cleanup(func() { cancel(); <-done })

		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			s := c.Snapshot()
			if s.State == StateDown && strings.Contains(s.Error, "broken autostart registration") {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}

		time.Sleep(50 * time.Millisecond)
		s := c.Snapshot()
		if s.State != StateDown || !strings.Contains(s.Error, "broken autostart registration") {
			t.Fatalf("expected StateDown with read error, got %+v", s)
		}
		if relaunches.Load() != 0 {
			t.Fatalf("ServerImage read error must not spend relaunch budget, got %d relaunches", relaunches.Load())
		}
	})

	t.Run("unregistered fallback empty image with nil error links cleanly", func(t *testing.T) {
		c := NewClient(ClientOptions{
			Dir:       dir,
			Slot:      slot,
			Key:       kp,
			PollEvery: 20 * time.Millisecond,
			ServerImage: func() (string, error) {
				return "", nil
			},
		})
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); c.Run(ctx) }()
		t.Cleanup(func() { cancel(); <-done })

		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if c.Snapshot().State == StateLinked {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("unregistered fallback never linked: %+v", c.Snapshot())
	})
}
