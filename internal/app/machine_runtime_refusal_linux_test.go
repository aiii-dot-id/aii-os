//go:build linux && !android

package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/machine"
	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
)

func TestThePageAndAWaitingPluginReadTheRuntimeFolderRefusalAndNoStartIsAsked(t *testing.T) {
	uid := os.Geteuid()
	rt := os.Getenv("AII_TEST_ROOT_OWNED_DIR")
	if !filepath.IsAbs(rt) {
		t.Skipf("NOT RUN as uid %d: AII_TEST_ROOT_OWNED_DIR names no directory of another account", uid)
	}
	st, err := os.Stat(rt)
	if err != nil {
		t.Skipf("NOT RUN as uid %d: %s cannot be asked whose it is: %v", uid, rt, err)
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok || int(sys.Uid) == uid {
		t.Skipf("NOT RUN as uid %d: %s is this account's own, so it is not another's", uid, rt)
	}
	t.Setenv("XDG_RUNTIME_DIR", rt)
	root, err := os.MkdirTemp("/tmp", "aiir")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	dir := filepath.Join(root, "m")
	slot := filepath.Join(root, "identity-0")
	if err := os.Mkdir(slot, 0o700); err != nil {
		t.Fatal(err)
	}
	kp, err := crypto.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	cfg := defaultConfig()
	cfg.Machine.Dir = dir
	a := &App{cfg: cfg}
	var starts atomic.Int32
	c := machine.NewClient(machine.ClientOptions{Dir: dir, Slot: slot, Key: kp, PollEvery: 50 * time.Millisecond,
		Relaunch: func() error { starts.Add(1); return nil }, RelaunchAfter: time.Millisecond})
	a.machine.client.Store(c)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); c.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	t.Logf("RAN as uid %d with XDG_RUNTIME_DIR=%s (owner %d), another account's", uid, rt, sys.Uid)

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) && c.Snapshot().State != machine.StateDown {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(time.Second)
	if n := starts.Load(); n != 0 {
		t.Errorf("a link refused for another account's runtime folder asked %d starts of the service; want none", n)
	}
	reason := "XDG_RUNTIME_DIR names " + rt + ", which belongs to another account, so the machine service's link has no place here"
	const remedy = "start the identity again with XDG_RUNTIME_DIR naming this account's own runtime folder, as a login session of this account sets it; until then this identity does not start the service"
	v := a.machineView()
	if v == nil || v.State != machine.StateDown || v.Reason != reason || v.Remedy != remedy || v.Failing {
		t.Errorf("the page's line is %+v;\nwant down with Reason %q\nand Remedy %q", v, reason, remedy)
	}
	var wait *pluginhost.MaterialWait
	if err := a.linkWait(t.Context(), c, machine.ErrNotLinked); !errors.As(err, &wait) || wait.Cause != reason || wait.Remedy != remedy {
		t.Errorf("a waiting plugin reads %v;\nwant Cause %q\nand Remedy %q", err, reason, remedy)
	}
}
