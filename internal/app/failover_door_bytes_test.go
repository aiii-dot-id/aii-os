package app

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func calledFrom(fn string) bool {
	pc := make([]uintptr, 64)
	frames := runtime.CallersFrames(pc[:runtime.Callers(2, pc)])
	for {
		f, more := frames.Next()
		if strings.HasSuffix(f.Function, ".(*App)."+fn) {
			return true
		}
		if !more {
			return false
		}
	}
}

type reloadHold struct {
	held      atomic.Int32
	mu        sync.Mutex
	by        map[string]int
	first     chan struct{}
	firstOnce sync.Once
	releaseCh chan struct{}
	relOnce   sync.Once
}

func newReloadHold(t *testing.T) *reloadHold {
	h := &reloadHold{by: map[string]int{}, first: make(chan struct{}), releaseCh: make(chan struct{})}
	t.Cleanup(h.release)
	return h
}

func (h *reloadHold) release() { h.relOnce.Do(func() { close(h.releaseCh) }) }

func (h *reloadHold) hold() {
	who := "look"
	switch {
	case calledFrom("watchConfig"):
		who = "watcher"
	case calledFrom("reloadConfig"):
		who = "edit-reload"
	}
	h.mu.Lock()
	h.by[who]++
	h.mu.Unlock()
	h.held.Add(1)
	h.firstOnce.Do(func() { close(h.first) })
	<-h.releaseCh
}

func holdReloadMoves(t *testing.T, a *App, door func()) *reloadHold {
	t.Helper()
	h := newReloadHold(t)

	a.failoverStep = func(s string) {
		if s != "before-apply" {
			return
		}
		if calledFrom("applyOrRetryFailover") {
			h.hold()
			return
		}
		if door != nil && calledFrom("applyFailoverTicket") {
			door()
		}
	}
	return h
}

func failoverTicketsSettled(a *App, pending uint64) bool {
	a.cfgMu.RLock()
	pub := a.failoverPubSeq
	a.cfgMu.RUnlock()
	a.failover.mu.Lock()
	applied := a.failover.appliedSeq
	a.failover.mu.Unlock()
	return applied >= pub || pub == pending
}

func (h *reloadHold) lookAndJoin(t *testing.T, a *App, pending uint64) int32 {
	t.Helper()
	looked := make(chan struct{})
	go func() {
		defer close(looked)
		a.reload(false)
	}()
	wait := time.NewTimer(30 * time.Second)
	defer wait.Stop()
	select {
	case <-h.first:
	case <-looked:
	case <-wait.C:
		t.Fatal("rig: the reload neither ended nor reached a held move within 30s")
	}
	h.release()
	select {
	case <-looked:
	case <-wait.C:
		t.Fatal("rig: the reload did not end within 30s")
	}
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for !failoverTicketsSettled(a, pending) {
		select {
		case <-tick.C:
		case <-wait.C:
			t.Fatal("rig: a failover ticket minted was not applied within 30s")
		}
	}
	return h.held.Load()
}

func (h *reloadHold) whose() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return fmt.Sprintf("look=%d watcher=%d edit-reload=%d", h.by["look"], h.by["watcher"], h.by["edit-reload"])
}

func waitForGenFrom(a *App, gen uint64, bound time.Duration) {
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	deadline := time.NewTimer(bound)
	defer deadline.Stop()
	for failoverGen(a) == gen {
		select {
		case <-tick.C:
		case <-deadline.C:
			return
		}
	}
}

func TestAReloadOfAProviderEditsOwnBytesKeepsWhatAFailureFound(t *testing.T) {
	first := newFakeProvider(t, "A", "fake-a", func(p *fakeProvider) { p.down = true })
	gamma := newFakeProvider(t, "C", "fake-c")
	app := failoverHost(t, first, []*fakeProvider{gamma}, listing(gamma))
	ensureSaveableFailoverHostConfig(t, app)
	app.failoverMoved(app.configSnapshot(), true)
	app.reload(false)
	path := app.providersPath()
	var toldBeforeMove atomic.Bool
	h := holdReloadMoves(t, app, func() {
		data, err := os.ReadFile(path)
		app.failover.mu.Lock()
		told := app.failover.providers
		app.failover.mu.Unlock()
		toldBeforeMove.Store(err == nil && told == sha256.Sum256(data))
	})

	keyC2 := "FailoverDoorOwnBytesC2" + strings.Repeat("d", 14)
	if err := app.changeProviders("C", setProviderAPIKey("C", keyC2)); err != nil {
		t.Fatalf("rig: the provider edit failed: %v", err)
	}
	gen := failoverGen(app)
	failingTurn(t, app, "first question")
	held := h.lookAndJoin(t, app, 0)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := app.acquireTurn(ctx); err != nil {
		t.Fatalf("rig: acquire turn for settle: %v", err)
	}
	app.failoverSettle(ctx, app.configSnapshot())
	app.releaseTurn()

	if !toldBeforeMove.Load() {
		t.Errorf("the provider edit had not told the failover the sum of the bytes it published before its own move of the generation")
	}
	if got := failoverGen(app); got != gen {
		t.Errorf("a reload of the bytes the provider edit had published moved the failover generation again (%d, then %d; %d reload move(s) held: %s)", gen, got, held, h.whose())
	}
	if inUse := app.failoverInUse(); inUse == nil || inUse.entry.Name != "C" {
		t.Errorf("what the failure found was dropped: after a reload of the edit's own bytes the turns are not on C, and the next turn asks A again")
	}
}

func TestAReloadOfAnActivatedProviderEditsOwnBytesMovesNothingMore(t *testing.T) {
	first := newFakeProvider(t, "A", "fake-a")
	gamma := newFakeProvider(t, "C", "fake-c")
	app := failoverHost(t, first, []*fakeProvider{gamma}, listing(gamma))
	ensureSaveableFailoverHostConfig(t, app)
	app.failoverMoved(app.configSnapshot(), true)
	app.reload(false)
	h := holdReloadMoves(t, app, nil)
	var activated atomic.Bool
	app.providerChangeDecided = func(persisted bool) { activated.Store(!persisted) }
	genBefore := failoverGen(app)
	app.cfgMu.RLock()
	resetBefore := app.failoverResetSeq
	app.cfgMu.RUnlock()

	if err := app.changeProviders("A", setProviderAPIKey("A", "FailoverDoorActivatedA2"+strings.Repeat("f", 14))); err != nil {
		t.Fatalf("rig: the edit of the first choice failed: %v", err)
	}
	if !activated.Load() {
		t.Fatal("rig: the edit of the first choice was persisted, not proved and activated")
	}
	gen := failoverGen(app)
	app.cfgMu.RLock()
	resetAfter := app.failoverResetSeq
	app.cfgMu.RUnlock()
	if gen != genBefore+1 || resetAfter <= resetBefore {
		t.Errorf("the activated edit's own move is not one reset move (generation %d, then %d; reset ticket %d, then %d)", genBefore, gen, resetBefore, resetAfter)
	}

	held := h.lookAndJoin(t, app, 0)
	if got := failoverGen(app); held > 0 || got != gen {
		t.Errorf("a reload of the bytes the activated edit had published moved the failover generation again (%d, then %d; %d reload move(s) held: %s)", gen, got, held, h.whose())
	}
}

func TestAnOutsideWriteOfOtherProviderBytesStillMovesTheFailoverGeneration(t *testing.T) {
	first := newFakeProvider(t, "A", "fake-a", func(p *fakeProvider) { p.down = true })
	gamma := newFakeProvider(t, "C", "fake-c")
	app := failoverHost(t, first, []*fakeProvider{gamma}, listing(gamma))
	ensureSaveableFailoverHostConfig(t, app)
	app.failoverMoved(app.configSnapshot(), true)
	app.reload(false)
	if err := app.changeProviders("C", setProviderAPIKey("C", "FailoverDoorOutsideC2"+strings.Repeat("e", 14))); err != nil {
		t.Fatalf("rig: the provider edit failed: %v", err)
	}
	app.reload(false)
	gen := failoverGen(app)
	path := app.providersPath()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	app.reload(false)

	waitForGenFrom(app, gen, 10*time.Second)
	if failoverGen(app) == gen {
		t.Errorf("a write of other bytes to providers.json did not move the failover generation")
	}
}
