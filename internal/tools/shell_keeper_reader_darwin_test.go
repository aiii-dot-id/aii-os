//go:build darwin || ios

package tools

import (
	"testing"
	"time"
)

func TestTheMacsReaderSeesAnExitedKeeperByItsOwnRecord(t *testing.T) {
	k, err := startKeeperOS()
	if err != nil {
		t.Fatal(err)
	}
	reaped := false
	t.Cleanup(func() {
		if reaped {
			return
		}
		_ = k.cmd.Process.Kill()
		done := make(chan struct{})
		go func() { _ = k.cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Errorf("the keeper %d did not exit within five seconds of its kill", k.n)
		}
		_ = k.hold.Close()
	})
	if r := readGroupStrict(k.n); !r.known || !r.keeperSeen || !r.keeperLive || len(r.live) != 0 {
		t.Fatalf("a live keeper alone: %+v", r)
	}
	if err := k.cmd.Process.Kill(); err != nil {
		t.Fatalf("the keeper's own handle: %v", err)
	}
	var r groupRead
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		r = readGroupStrict(k.n)
		if !r.keeperLive {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("CONTROL mac-reader: the keeper still reads live five seconds after its kill: %+v", r)
		}
	}
	if !r.known || !r.keeperSeen || len(r.live) != 0 {
		t.Fatalf("CONTROL mac-reader: an exited keeper read as %+v; want whole, seen, not live", r)
	}
	reapKeeperOS(k)
	reaped = true
}
