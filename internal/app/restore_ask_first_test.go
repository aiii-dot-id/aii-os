package app

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/continuity"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func restoreFromFirstSnapshot(t *testing.T, f *sealedFixture, movedOn bool) {
	t.Helper()
	a := New(f.cfg)
	if err := startLiveForTest(a); err != nil {
		t.Fatal(err)
	}
	defer stopApp(t, a)
	if err := a.anchorer.CheckAndAnchor(); err != nil {
		t.Fatalf("the first anchor: %v", err)
	}
	fixtureBackupPass(t, a)
	kept := continuityDoor(a).View().Snapshots
	if len(kept) == 0 {
		t.Fatal("rig: no snapshot")
	}
	if movedOn {
		for i := 0; i < 3; i++ {
			appendFixtureEvent(t, a, f.keyPath, fmt.Sprintf("exp_after_the_snapshot_%d", i))
		}
		if err := a.anchorer.CheckAndAnchor(); err != nil {
			t.Fatalf("the anchor past the snapshot: %v", err)
		}
	}
	plan, err := continuityDoor(a).RestorePlan(continuity.SourceSnapshot, kept[0].Name)
	if err != nil {
		t.Fatal(err)
	}
	if err := continuityDoor(a).Restore(continuity.SourceSnapshot, kept[0].Name, plan.ConfirmText); err != nil {
		t.Fatal(err)
	}
}

func TestARestoreTheWitnessHasNotPassedIsConfirmedAndLivesOn(t *testing.T) {
	f := newPrivateSealedFixture(t)
	restoreFromFirstSnapshot(t, f, false)
	restored := New(f.cfg)
	if err := restored.StartEmbedded(); err != nil {
		t.Fatal(err)
	}
	defer stopApp(t, restored)
	if reason, safe := restored.SafeMode(); safe {
		t.Fatalf("a restore the witness has not passed went to SAFE: %s", reason)
	}
	rec, ok, err := restored.store.LastRestore()
	if err != nil || !ok || rec.ThroughSeq == 0 || !rec.WitnessAnswered {
		t.Fatalf("the witness's answer for the restore was not kept: %+v %v (%v)", rec, ok, err)
	}
}

func TestARestoreTheWitnessDoesNotAnswerRunsAndIsToldOnce(t *testing.T) {
	f := newPrivateSealedFixture(t)
	restoreFromFirstSnapshot(t, f, true)
	f.witness.Refuses(503, "the witness is down")
	told := func(a *App) int {
		t.Helper()
		notes, err := a.store.PageNotices()
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, m := range notes {
			if strings.Contains(m.Content, "the witness has not confirmed it yet") {
				n++
			}
		}
		return n
	}
	for start := 1; start <= 2; start++ {
		restored := New(f.cfg)
		if err := restored.StartEmbedded(); err != nil {
			t.Fatal(err)
		}
		if reason, safe := restored.SafeMode(); safe {
			stopApp(t, restored)
			t.Fatalf("start %d: a witness that does not answer put the restored identity in SAFE: %s", start, reason)
		}
		rec, ok, err := restored.store.LastRestore()
		if err != nil || !ok || rec.WitnessAnswered {
			stopApp(t, restored)
			t.Fatalf("start %d: with no answer the restore was kept as answered: %+v %v (%v)", start, rec, ok, err)
		}
		if n := told(restored); n != 1 {
			stopApp(t, restored)
			t.Fatalf("start %d: the operator was told %d times that the witness has not confirmed the restore, want once", start, n)
		}
		stopApp(t, restored)
	}
}

func TestARestoreRecordThatDoesNotReadIsSaidOnce(t *testing.T) {
	f := newPrivateSealedFixture(t)
	restoreFromFirstSnapshot(t, f, true)
	f.witness.Refuses(503, "the witness is down")
	first := New(f.cfg)
	if err := first.StartEmbedded(); err != nil {
		t.Fatal(err)
	}
	unreadNotes := func(a *App) int {
		t.Helper()
		notes, err := a.store.PageNotices()
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, m := range notes {
			if strings.Contains(m.Content, "record of its last restore could not be read") {
				n++
			}
		}
		return n
	}
	if n := unreadNotes(first); n != 0 {
		stopApp(t, first)
		t.Fatalf("a restore whose record reads was said not to read (%d)", n)
	}
	var kept string
	if err := first.store.DB().QueryRow(`SELECT value FROM runtime_meta WHERE key = ?`, store.RestoreKey).Scan(&kept); err != nil {
		stopApp(t, first)
		t.Fatal(err)
	}
	if _, err := first.store.DB().Exec(`UPDATE runtime_meta SET value = 'not a restore' WHERE key = ?`, store.RestoreKey); err != nil {
		stopApp(t, first)
		t.Fatal(err)
	}
	stopApp(t, first)
	for start := 1; start <= 2; start++ {
		again := New(f.cfg)
		if err := again.StartEmbedded(); err != nil {
			t.Fatal(err)
		}
		if reason, safe := again.SafeMode(); safe {
			stopApp(t, again)
			t.Fatalf("start %d: a restore record that does not read put the identity in SAFE: %s", start, reason)
		}
		if n := unreadNotes(again); n != 1 {
			stopApp(t, again)
			t.Fatalf("start %d: the operator was told %d times that the restore's record does not read, want once", start, n)
		}
		if again.anchorer.RestoreAskUnanswered() {
			stopApp(t, again)
			t.Fatalf("start %d: an ask was armed for a restore whose record does not read", start)
		}
		if start == 2 {
			var rec store.Restore
			if err := json.Unmarshal([]byte(kept), &rec); err != nil || rec.ThroughSeq == 0 {
				stopApp(t, again)
				t.Fatalf("rig: the kept restore value names no restored entry: %v", err)
			}

			f.witness.Refuses(0, "")
			appendFixtureEvent(t, again, f.keyPath, "exp_while_the_restore_does_not_read")
			before := len(f.witness.AskedOrdinals())
			again.witnessPass(t.Context(), again.anchorer)
			if got := f.witness.AskedOrdinals()[before:]; len(got) != 0 {
				stopApp(t, again)
				t.Fatalf("A BOOKMARK LEFT WHILE THE RESTORE'S RECORD DOES NOT READ: %v", got)
			}
			if reason, safe := again.SafeMode(); safe {
				stopApp(t, again)
				t.Fatalf("held anchoring put the identity in SAFE: %s", reason)
			}

			if _, err := again.store.DB().Exec(`UPDATE runtime_meta SET value = ? WHERE key = ?`, kept, store.RestoreKey); err != nil {
				stopApp(t, again)
				t.Fatal(err)
			}

			f.witness.Refuses(503, "the witness is down")
			again.witnessPass(t.Context(), again.anchorer)
			if !again.anchorer.RestoreAskUnanswered() {
				stopApp(t, again)
				t.Fatal("THE RETRY DID NOT HAND THE ASK TO THE ANCHORER: it holds no unanswered ask about the restored entry")
			}

			again.restoreAsk.mu.Lock()
			spent, armed, about := again.restoreAsk.retry == nil, again.restoreAsk.asked, again.restoreAsk.about
			again.restoreAsk.mu.Unlock()
			if !spent || armed != restoreUnanswered || about.ThroughSeq != rec.ThroughSeq || about.ThroughHash != rec.ThroughHash {
				stopApp(t, again)
				t.Fatalf("THE RETRY DID NOT ARM THE ASK: spent %v, armed %d, about %+v, want the restore through %d", spent, armed, about, rec.ThroughSeq)
			}
			f.witness.Refuses(0, "")
			again.witnessPass(t.Context(), again.anchorer)
			asked := f.witness.AskedOrdinals()[before:]
			if len(asked) == 0 || asked[0] != int64(rec.ThroughSeq) {
				stopApp(t, again)
				t.Fatalf("the first bookmark after the record read again was not the restored entry %d: %v", rec.ThroughSeq, asked)
			}
			if reason, safe := again.SafeMode(); !safe || !strings.Contains(reason, "rollback") {
				stopApp(t, again)
				t.Fatalf("the witness refused the owed ask and the identity is not SAFE on it: %q", reason)
			}
		}
		stopApp(t, again)
	}
}

func TestARestoreSettledThisStartIsAskedAboutWhenItsRecordDoesNotReadBack(t *testing.T) {
	f := newPrivateSealedFixture(t)
	restoreFromFirstSnapshot(t, f, true)
	restored := New(f.cfg)
	var settledThrough uint64
	restored.continuity.RestoreStep = func(step string) {
		if step != "settled" {
			return
		}
		if rec, ok, err := restored.store.LastRestore(); err == nil && ok {
			settledThrough = rec.ThroughSeq
		}
		if _, err := restored.store.DB().Exec(`UPDATE runtime_meta SET value = 'not a restore' WHERE key = ?`, store.RestoreKey); err != nil {
			t.Errorf("rig: the restore value could not be made unreadable: %v", err)
		}
	}
	before := len(f.witness.AskedOrdinals())
	err := restored.StartEmbedded()
	restored.continuity.RestoreStep = nil
	if err != nil {
		t.Fatal(err)
	}
	defer stopApp(t, restored)
	if settledThrough == 0 {
		t.Fatal("rig: the settlement recorded no restored entry")
	}
	if _, _, err := restored.store.LastRestore(); err == nil {
		t.Fatal("rig: the restore value still reads")
	}
	asked := f.witness.AskedOrdinals()[before:]
	if len(asked) != 1 || asked[0] != int64(settledThrough) {
		t.Fatalf("the start that settled the restore asked the witness %v, want once about the entry it settled, %d", asked, settledThrough)
	}
	if reason, safe := restored.SafeMode(); !safe || !strings.Contains(reason, "rollback") {
		t.Fatalf("the witness refused the settled entry and the start is not held SAFE on it: %q", reason)
	}
}

func TestRestoreAskRetryLeafLockHoldsConcurrentPass(t *testing.T) {
	const waitLimit = 5 * time.Second
	var state restoreAskState
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan bool, 1)
	workerDone := make(chan struct{})
	var releaseOnce sync.Once
	unfreeze := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(func() {
		unfreeze()
		timer := time.NewTimer(waitLimit)
		defer timer.Stop()
		select {
		case <-workerDone:
		case <-timer.C:
		}
	})

	var calls atomic.Int32
	state.setRetry(func() bool {
		calls.Add(1)

		state.record(restoreUnanswered, store.Restore{ThroughSeq: 7}, nil)
		close(entered)
		<-release
		return true
	})

	go func() {
		defer close(workerDone)
		done <- state.tryRetry()
	}()

	enterTimer := time.NewTimer(waitLimit)
	defer enterTimer.Stop()
	select {
	case <-entered:
	case <-enterTimer.C:
		t.Fatal("retry callback deadlocked or did not reach entered (possible lock regression on restoreAsk.mu)")
	}

	concurrent := make(chan bool, 1)
	go func() {
		concurrent <- state.tryRetry()
	}()
	concTimer := time.NewTimer(waitLimit)
	defer concTimer.Stop()
	select {
	case held := <-concurrent:
		if !held {
			t.Fatal("concurrent pass must hold anchoring while retry is in flight")
		}
	case <-concTimer.C:
		t.Fatal("concurrent tryRetry blocked while retry was in flight (possible lock regression on restoreAsk.mu)")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("retry invoked %d times concurrently, want 1", got)
	}
	asked, about, _ := state.snapshot()
	if asked != restoreUnanswered || about.ThroughSeq != 7 {
		t.Fatalf("snapshot during retry = (%d, %d), want (%d, 7)", asked, about.ThroughSeq, restoreUnanswered)
	}

	unfreeze()
	doneTimer := time.NewTimer(waitLimit)
	defer doneTimer.Stop()
	var firstHeld bool
	select {
	case firstHeld = <-done:
	case <-doneTimer.C:
		t.Fatal("in-flight tryRetry did not return after release")
	}
	if firstHeld {
		t.Fatal("pass whose retry succeeded must release the unread-restore bookmark gate")
	}
	if held := state.tryRetry(); held {
		t.Fatal("subsequent pass after completed retry must not hold anchoring")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("retry invoked %d times after completion, want 1", got)
	}
}
