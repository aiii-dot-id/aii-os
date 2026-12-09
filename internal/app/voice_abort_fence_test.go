package app

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/audio"
)

func TestAnAbortReachesTheEngineWhileAReplyIsOnItsWayToAPage(t *testing.T) {
	a := newVoiceApp(t)
	e := &fakeEngineSession{}
	h := &voiceHandle{id: "vs-fence", v: e, b: &audio.Binding{InputHandle: "in-vs-fence"}, done: make(chan struct{}), drained: make(chan struct{})}
	var mu sync.Mutex
	var order []string
	note := func(s string) { mu.Lock(); order = append(order, s); mu.Unlock() }
	h.hush = func(string) { note("hush") }
	a.voiceSessions.Store(h.id, h)
	gen := h.gen.Load()

	h.admit.Lock()
	delivered := make(chan struct{})

	start := time.Now()
	closed := make(chan error, 1)
	go func() { closed <- h.Close(context.Background(), "abort") }()

	var reached time.Duration
	deadline := time.After(3 * time.Second)
	for asked := false; !asked; {
		e.mu.Lock()
		asked = len(e.closed) > 0
		e.mu.Unlock()
		if asked {
			reached = time.Since(start)
			break
		}
		select {
		case <-deadline:
			h.admit.Unlock()
			<-closed
			t.Fatal("THE ABORT WAITED BEHIND THE DELIVERY: the engine was not asked while a reply held the admit lock")
		case <-time.After(5 * time.Millisecond):
		}
	}
	t.Logf("the abort reached the engine %v after it was asked, with a delivery holding the lock", reached)
	if !h.closing.Load() {
		t.Fatal("the fence is not set: a reply could still be admitted")
	}
	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("the abort: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("THE CALLER WAITED BEHIND THE DELIVERY")
	}

	note("delivered")
	close(delivered)
	h.admit.Unlock()
	waitFor := time.After(3 * time.Second)
	for {
		mu.Lock()
		n := len(order)
		mu.Unlock()
		if n == 2 {
			break
		}
		select {
		case <-waitFor:
			t.Fatalf("the hush never came after the delivery: %v", order)
		case <-time.After(5 * time.Millisecond):
		}
	}
	if order[0] != "delivered" || order[1] != "hush" {
		t.Fatalf("the hush overtook the delivery it must stop: %v", order)
	}
	if h.gen.Load() == gen {
		t.Fatal("the generation did not move once the lock was free")
	}
}

func TestAnAbortDoesNotWaitForItsHush(t *testing.T) {
	a := newVoiceApp(t)
	e := &fakeEngineSession{}
	h := &voiceHandle{id: "vs-hush", v: e, b: &audio.Binding{InputHandle: "in-vs-hush"}, done: make(chan struct{}), drained: make(chan struct{})}
	release, hushed := make(chan struct{}), make(chan struct{})
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	t.Cleanup(free)
	h.hush = func(string) { <-release; close(hushed) }
	a.voiceSessions.Store(h.id, h)
	gen := h.gen.Load()

	closed := make(chan error, 1)
	go func() { closed <- h.Close(context.Background(), "abort") }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("the abort: %v", err)
		}
	case <-time.After(3 * time.Second):
		free()
		t.Fatal("THE CALLER WAITED FOR THE HUSH: a slow page held the abort")
	}
	e.mu.Lock()
	asked := len(e.closed) > 0
	e.mu.Unlock()
	if !asked {
		t.Fatal("the engine was not asked while the hush was stalled")
	}
	if h.gen.Load() == gen {
		t.Fatal("the generation did not move with the lock free")
	}
	select {
	case <-hushed:
		t.Fatal("the hush ran before it was released")
	default:
	}
	free()
	select {
	case <-hushed:
	case <-time.After(3 * time.Second):
		t.Fatal("the hush never came")
	}
}

func TestAnAbortDuringStopLeavesNoHushUnjoined(t *testing.T) {
	for _, held := range []bool{false, true} {
		name := "the admit lock free"
		if held {
			name = "a delivery holding the admit lock"
		}
		t.Run(name, func(t *testing.T) {
			a := newVoiceApp(t)
			e := &fakeEngineSession{}
			h := &voiceHandle{id: "vs-stop", v: e, b: &audio.Binding{InputHandle: "in-vs-stop"}, done: make(chan struct{}), drained: make(chan struct{})}
			h.bg = a.runBackground
			entered, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			free := func() { once.Do(func() { close(release) }) }
			t.Cleanup(free)
			h.hush = func(string) { close(entered); <-release }
			a.voiceSessions.Store(h.id, h)
			a.bgMu.Lock()
			a.stopping = true
			a.bgMu.Unlock()
			if held {
				h.admit.Lock()
			}
			closed := make(chan error, 1)
			go func() { closed <- h.Close(context.Background(), "abort") }()
			asked := func() bool { e.mu.Lock(); defer e.mu.Unlock(); return len(e.closed) > 0 }
			for deadline := time.Now().Add(3 * time.Second); !asked(); time.Sleep(5 * time.Millisecond) {
				if time.Now().After(deadline) {
					if held {
						h.admit.Unlock()
					}
					t.Fatal("THE ABORT DID NOT ASK THE ENGINE during stop")
				}
			}
			if held {

				select {
				case <-closed:
					h.admit.Unlock()
					t.Fatal("AN UNJOINED HUSH: Close returned while a delivery it must hush after still held the lock")
				case <-time.After(200 * time.Millisecond):
				}
				h.admit.Unlock()
			}
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("the hush never came")
			}
			select {
			case <-closed:
				t.Fatal("AN UNJOINED HUSH: Close returned while the hush it must own was still blocked")
			case <-time.After(200 * time.Millisecond):
			}
			free()
			select {
			case err := <-closed:
				if err != nil {
					t.Fatalf("the abort: %v", err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("the abort did not return once its hush was released")
			}
		})
	}
}

func TestAnAbortsHushIsJoinedWhereStopWaits(t *testing.T) {
	a := newVoiceApp(t)
	e := &fakeEngineSession{}
	h := &voiceHandle{id: "vs-join", v: e, b: &audio.Binding{InputHandle: "in-vs-join"}, done: make(chan struct{}), drained: make(chan struct{})}
	h.bg = a.runBackground
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	t.Cleanup(free)
	h.hush = func(string) { close(entered); <-release }
	a.voiceSessions.Store(h.id, h)
	if err := h.Close(context.Background(), "abort"); err != nil {
		t.Fatalf("the abort: %v", err)
	}
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("the hush never came")
	}
	joined := make(chan struct{})
	go func() { a.bgWG.Wait(); close(joined) }()
	select {
	case <-joined:
		t.Fatal("THE HUSH IS NOT JOINED: stop's wait for background work ended while the hush was still running")
	case <-time.After(200 * time.Millisecond):
	}
	free()
	select {
	case <-joined:
	case <-time.After(3 * time.Second):
		t.Fatal("stop's wait did not end once the hush did")
	}
}
