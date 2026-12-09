package app

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/cognitive"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

// The alarm only needs to enter its handler. Child handlers stay inside
// theirs until the test releases them, like children waiting on their model.
type queueCapacityHandlers struct {
	entered chan string
	release chan struct{}
	alarm   chan struct{}
}

func (h *queueCapacityHandlers) WorkKinds() []string {
	return []string{store.SubagentWorkKind, "alarm.*"}
}

func (h *queueCapacityHandlers) RunWork(ctx context.Context, w *store.WorkItem) error {
	if w.Kind == "alarm.timers" {
		close(h.alarm)
		return nil
	}
	h.entered <- w.ID
	select {
	case <-h.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestADueAlarmStartsWhileAllDefaultChildSlotsAreHeld(t *testing.T) {
	cfg := readConfigFile(t, "{}")
	limit := cfg.Agency.MaxParallelSubagents
	q, err := store.New(filepath.Join(t.TempDir(), "queue.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	a := &App{store: q}
	a.applyAgency(*cfg)
	executor := cognitive.NewExecutor(q)
	executor.SetWorkers(cfg.Agency.QueueWorkers)
	h := &queueCapacityHandlers{
		entered: make(chan string, limit+1),
		release: make(chan struct{}, 1),
		alarm:   make(chan struct{}),
	}
	executor.RegisterHandler(h)
	executor.Start(t.Context())
	defer executor.Stop()
	releaseAll := sync.OnceFunc(func() { close(h.release) })
	defer releaseAll()
	enqueue := func(kind string, priority int) string {
		t.Helper()
		id, err := executor.Enqueue(kind, "{}", "", "test", priority, 0, 60000)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	waitChild := func() string {
		t.Helper()
		select {
		case id := <-h.entered:
			return id
		case <-time.After(5 * time.Second):
			t.Fatal("a queued child never entered its handler")
			return ""
		}
	}
	for range limit {
		id := enqueue(store.SubagentWorkKind, 5)
		if got := waitChild(); got != id {
			t.Fatalf("unexpected child %q, expected %q", got, id)
		}
	}
	extra := enqueue(store.SubagentWorkKind, 5)
	enqueue("alarm.timers", 1)
	select {
	case <-h.alarm:
	case <-time.After(3 * time.Second):
		h.release <- struct{}{}
		select {
		case <-h.alarm:
			t.Fatal("the due alarm only started after a child returned its worker")
		case <-time.After(5 * time.Second):
			t.Fatal("the alarm failed to start even after a child returned its worker")
		}
	}
	var state string
	if err := q.DB().QueryRow("SELECT state FROM work_queue WHERE id = ?", extra).Scan(&state); err != nil || state != "PENDING" {
		t.Fatalf("extra child while all slots held: state %q, err %v", state, err)
	}
	releaseAll()
	if got := waitChild(); got != extra {
		t.Fatalf("expected queued child %q after release, got %q", extra, got)
	}
	executor.Stop()
	var unfinished int
	if err := q.DB().QueryRow("SELECT count(*) FROM work_queue WHERE state != 'DONE'").Scan(&unfinished); err != nil || unfinished != 0 {
		t.Fatalf("queue after workers stopped: %d unfinished, err %v", unfinished, err)
	}
}
