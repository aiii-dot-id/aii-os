//go:build windows

package machine

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/aiii-dot-id/aii-os/internal/install"
	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
)

// A SERVICE NOTHING CAN ASK TO STOP DOES NOT SERVE. Each of the
// service's stop-channel names is taken first by a mutex, another kind of
// object, so no event can be made under any of them. The service must end
// with an error that names the stop channel, and nothing may be left that
// unregistering would read as a running service it cannot reach: before
// this, Serve served on with no event, and an uninstall removed the
// registration of a service that was still running.
func TestAServiceThatCannotOpenItsStopChannelDoesNotServe(t *testing.T) {
	dir := filepath.Join(shortDir(t), "m")
	if err := ensureOwnerOnlyDir(dir); err != nil {
		t.Fatal(err)
	}
	for _, name := range install.StopChannelNames(dir) {
		n, err := windows.UTF16PtrFromString(name)
		if err != nil {
			t.Fatal(err)
		}
		h, err := windows.CreateMutex(nil, false, n)
		if err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			t.Logf("the name %s could not be taken as a mutex (%v); the service may open its event there", name, err)
			continue
		}
		t.Cleanup(func() { windows.CloseHandle(h) })
	}
	r := startAsync(t, Options{Dir: dir})
	err := r.waitEnd(t, 10*time.Second)
	if err == nil || !strings.Contains(err.Error(), "no stop channel could be opened") {
		t.Fatalf("a service with no stop channel ended with %v; want it to refuse to serve, naming the stop channel", err)
	}
	if found, perr := install.StopChannelPresent(dir); found {
		t.Fatalf("after it refused, the service's stop channel reads present (%v)", perr)
	}
}

// THE STOP CHANNEL OUTLIVES THE SERVICE'S CLEANUP.
// A download the store is bringing holds the service's cleanup on a latch
// the test owns: the store's writer waits for its jobs before it closes.
// Asked to stop, the service must still read as present for as long as
// that cleanup waits, so an uninstall keeps waiting rather than removing
// the registration of a service still draining; once the latch lets go,
// Serve ends and the channel is gone. Before, the event was let go as soon
// as the service's context ended, ahead of its jobs, store and link.
func TestTheStopChannelIsHeldUntilTheServiceHasLetGoOfEverything(t *testing.T) {
	root := shortDir(t)
	dir := filepath.Join(root, "m")
	slot := slotDir(t, root, "identity-0")
	if err := ensureOwnerOnlyDir(dir); err != nil {
		t.Fatal(err)
	}
	f := newFetches()
	latch, fetching, cleaning := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var once sync.Once
	f.before = func(ctx context.Context, url string, offset int64) error {
		once.Do(func() { close(fetching) })
		// The store's close cancels this context just before it waits for
		// the download (store_service.go, closeStore): that is the service's
		// cleanup begun, after the old watcher had already let the event go.
		<-ctx.Done()
		close(cleaning)
		<-latch // the cleanup waits here until the test lets it go
		return nil
	}
	r := startAsync(t, Options{Dir: dir, StartupSlots: startupSlots(slot), store: storeOptions{fetch: f.fetch, settleWait: -1}})
	t.Cleanup(func() {
		select {
		case <-latch:
		default:
			close(latch)
		}
	})
	waitLink(t, dir)
	kp := newKey(t)
	if _, err := Register(t.Context(), dir, slot, kp, "", 5*time.Second); err != nil {
		t.Fatalf("register: %v", err)
	}
	l := dialRaw(t, dir)
	if _, err := l.ask(MsgHandshake, l.signed(kp, slot, false)); err != nil {
		t.Fatalf("the handshake: %v", err)
	}
	if _, err := l.need(NeedParams{Plugin: "org.example.slow", Works: []pluginhost.StoreWork{viewWork(f.model("slow.bin", []byte("held on the latch")))}}); err != nil {
		t.Fatalf("the need: %v", err)
	}
	select {
	case <-fetching:
	case <-time.After(10 * time.Second):
		t.Fatal("the download never began")
	}
	// Asked to stop, as an uninstall asks.
	asked := false
	for _, name := range install.StopChannelNames(dir) {
		n, _ := windows.UTF16PtrFromString(name)
		if h, err := windows.OpenEvent(windows.EVENT_MODIFY_STATE, false, n); err == nil {
			serr := windows.SetEvent(h)
			windows.CloseHandle(h)
			if serr != nil {
				t.Fatalf("the stop could not be asked: %v", serr)
			}
			asked = true
			break
		}
	}
	if !asked {
		t.Fatal("rig: no stop channel could be opened to ask the stop")
	}
	select {
	case <-cleaning:
	case <-time.After(10 * time.Second):
		t.Fatal("the service's cleanup never began")
	}
	if r.done() {
		t.Fatalf("rig: Serve ended while its cleanup was held: %v", r.err)
	}
	if found, err := install.StopChannelPresent(dir); !found || err != nil {
		t.Fatalf("while the service drains its download, its stop channel reads present=%v (%v); an uninstall would remove it now", found, err)
	}
	close(latch)
	if err := r.waitEnd(t, 10*time.Second); err != nil {
		t.Fatalf("the service, once its download let go: %v", err)
	}
	if found, err := install.StopChannelPresent(dir); found || err != nil {
		t.Fatalf("after Serve ended, its stop channel reads present=%v (%v); want absent and read", found, err)
	}
}
