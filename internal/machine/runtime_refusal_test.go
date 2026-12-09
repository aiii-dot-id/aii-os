package machine

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

func TestTheRuntimeFolderRefusalsSayTheDocsWords(t *testing.T) {
	const dir = "/run/user/0"
	want := "XDG_RUNTIME_DIR names /run/user/0, which belongs to another account, so the machine service's link has no place here. XDG_RUNTIME_DIR must name this account's own runtime folder, as a login session of this account sets it."
	if got := (&AnothersRuntimeDirError{Dir: dir}).Error(); got != want {
		t.Errorf("another account's runtime folder is refused as\n%q\nwant\n%q", got, want)
	}
	const unset = "XDG_RUNTIME_DIR is not set to an absolute path, so the machine service's link has no place here"
	if got := ErrNoRuntimeDir.Error(); got != unset {
		t.Errorf("a variable not set is refused as\n%q\nwant\n%q", got, unset)
	}
}

func refusedClient(t *testing.T, dialErr error) (*Client, *atomic.Int32) {
	t.Helper()
	root := shortDir(t)
	dir := filepath.Join(root, "m")
	if err := ensureOwnerOnlyDir(dir); err != nil {
		t.Fatal(err)
	}
	slot := slotDir(t, root, "identity-0")
	var starts atomic.Int32
	c := runClient(t, ClientOptions{Dir: dir, Slot: slot, Key: newKey(t),
		Relaunch:      func() error { starts.Add(1); return nil },
		RelaunchAfter: time.Millisecond, budget: fastBudget(dir),
		dial: func(context.Context) (net.Conn, error) { return nil, dialErr }})
	return c, &starts
}

func TestALinkRefusedForARuntimeFolderOfAnotherAccountStartsNoService(t *testing.T) {
	c, starts := refusedClient(t, &AnothersRuntimeDirError{Dir: "/run/user/0"})
	s := waitState(t, c, StateDown)
	time.Sleep(500 * time.Millisecond)
	if n := starts.Load(); n != 0 {
		t.Errorf("a link refused for another account's runtime folder asked %d starts of the service; want none", n)
	}
	const reason = "XDG_RUNTIME_DIR names /run/user/0, which belongs to another account, so the machine service's link has no place here"
	if s = c.Snapshot(); s.State != StateDown || s.Error != reason || s.Failing || s.StartError != "" {
		t.Errorf("the link says %+v; want down with Error %q, not failing, no start error", s, reason)
	}
}

func TestAPlainDialFailureStillStartsTheService(t *testing.T) {
	c, starts := refusedClient(t, errors.New("connect: connection refused"))
	waitState(t, c, StateDown)
	waitFor(t, "a start of the service is asked", func() bool { return starts.Load() > 0 })
}

func TestASuccessorThatNeverTakesTheLinkIsStillSaidToHaveTimedOut(t *testing.T) {
	logs := logsink.CaptureForTest(t)
	root := shortDir(t)
	dir := filepath.Join(root, "m")
	slot := slotDir(t, root, "identity-0")
	prog := programFile(t, root)
	r := serve(t, Options{Dir: dir, Program: prog, StartupSlots: startupSlots(slot), Successor: func() error { return nil }, watchEvery: 20 * time.Millisecond})
	replaceProgram(t, prog)
	if err := r.waitEnd(t, successorWait+20*time.Second); !errors.Is(err, ErrHandover) {
		t.Fatalf("the old service must hand over: %v", err)
	}
	const said = "the newer program did not take the link within 15s; this one exits regardless"
	if !logs.Contains(said) || strings.Contains(logs.String(), "could not be checked") {
		t.Errorf("the log does not say %q alone:\n%s", said, logs.String())
	}
}
