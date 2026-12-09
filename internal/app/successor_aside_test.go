package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/continuity/continuitytest"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

type pageFixture struct {
	f      *sealedFixture
	a      *App
	key    []byte
	snap   []byte
	pass   []byte
	anchor func(id string)
}

func startLiveSingleAnchorForTest(a *App) error {
	return startLiveSingleAnchorWithHookForTest(a, nil)
}

func startLiveSingleAnchorWithHookForTest(a *App, beforeCancel func() error) error {
	if path := a.configSnapshot().Identity.DBPath; path != "" {
		_ = store.SeedForTest(path)
	}
	a.gate.Pause()
	resumed := false
	started := false
	cleanExit := false
	defer func() {
		if started && !cleanExit {
			if a.timeFac != nil {
				a.timeFac.Cancel("witness")
			}
			if !resumed {
				a.gate.Resume()
				resumed = true
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = a.Shutdown(ctx)
			return
		}
		if !resumed {
			a.gate.Resume()
		}
	}()
	if err := startLiveUnsettled(a); err != nil {
		return err
	}
	started = true
	var hookErr error
	if beforeCancel != nil {
		hookErr = beforeCancel()
	}
	if a.timeFac != nil {
		a.timeFac.Cancel("witness")
	}
	a.gate.Resume()
	resumed = true
	if hookErr != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cleanExit = true
		return errors.Join(hookErr, a.Shutdown(ctx))
	}
	if !settlePlugins(a, 30*time.Second) {
		stuck := inFlight(a)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cleanExit = true
		return errors.Join(fmt.Errorf("the plugins never settled: %s", strings.Join(stuck, "; ")), a.Shutdown(ctx))
	}
	cleanExit = true
	return nil
}

func newPageFixture(t *testing.T) *pageFixture {
	t.Helper()
	f := newSealedFixture(t)
	f.bootAndAnchor(t)
	a := New(f.cfg)
	if err := startLiveSingleAnchorForTest(a); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { stopApp(t, a) })
	key, err := os.ReadFile(f.keyPath)
	if err != nil {
		t.Fatal(err)
	}
	snap, _ := continuitytest.SnapshotKey(t, f.keyPath)
	p := &pageFixture{f: f, a: a, key: key, snap: snap, pass: []byte("a passphrase for the pending successor test")}
	p.anchor = func(id string) {
		t.Helper()
		appendFixtureEvent(t, a, f.keyPath, id)
		if err := a.anchorer.CheckAndAnchor(); err != nil {
			t.Fatalf("anchor %s: %v", id, err)
		}
	}
	return p
}

func (p *pageFixture) escrow(t *testing.T) []byte {
	t.Helper()
	return continuitytest.SealedWith(t, p.key, p.snap, p.pass)
}

func (p *pageFixture) check(t *testing.T, sealed []byte, why string) {
	t.Helper()
	if _, err := continuityDoor(p.a).EscrowCheck(sealed, p.pass); err != nil {
		t.Fatalf("%s: the page's check: %v", why, err)
	}
}

func (p *pageFixture) pending(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile(continuitytest.SuccessorPendingPath(p.f.keyPath))
	if err != nil {
		t.Fatalf("nothing is set aside: %v", err)
	}
	return raw
}

func (p *pageFixture) recorded(t *testing.T) []string {
	t.Helper()
	recs, err := p.a.store.SuccessorCommitments()
	if err != nil {
		t.Fatal(err)
	}
	return commitments(recs)
}

func TestAnOlderEscrowCheckedAgainLeavesTheNewerSuccessorWaiting(t *testing.T) {
	p := newPageFixture(t)
	escA, escB := p.escrow(t), p.escrow(t)

	p.check(t, escA, "A checked")
	p.anchor("exp_records_a")
	got := p.recorded(t)
	if len(got) != 1 {
		t.Fatalf("after the head that carries A the record carries %v", got)
	}
	a := got[0]

	p.check(t, escB, "B checked")
	b := p.pending(t)
	p.check(t, escA, "A checked again while B waits")
	if again := p.pending(t); !bytes.Equal(again, b) {
		t.Fatal("A CHECKED AGAIN DISPLACED B, WHICH WAS WAITING FOR THE NEXT HEAD")
	}

	p.anchor("exp_records_b")
	p.anchor("exp_after_b")
	got = p.recorded(t)
	if len(got) != 2 || got[0] != a || got[1] == a {
		t.Fatalf("the record carries %v, want A and then B once", got)
	}
	if left := besideKey(t, p.f.keyPath); len(left) != 0 {
		t.Fatalf("left beside the key once B was recorded: %v", left)
	}
}

func TestAHeadWaitsForThePagesReadAndWrite(t *testing.T) {
	p := newPageFixture(t)
	escA, escB := p.escrow(t), p.escrow(t)
	p.check(t, escA, "A checked")
	p.anchor("exp_records_a")

	reached, release := make(chan struct{}), make(chan struct{})
	p.a.successor.afterRead = func() {
		close(reached)
		<-release
	}
	checked := make(chan error, 1)
	go func() {
		_, err := continuityDoor(p.a).EscrowCheck(escB, p.pass)
		checked <- err
	}()
	select {
	case <-reached:
	case err := <-checked:
		t.Fatalf("the check ended without reading the record under the hold: %v", err)
	case <-time.After(2 * time.Minute):
		t.Fatal("the check never read the record")
	}
	p.a.successor.afterRead = nil

	arrived, once := make(chan struct{}), sync.Once{}
	p.a.successor.beforeLock = func() { once.Do(func() { close(arrived) }) }
	appendFixtureEvent(t, p.a, p.f.keyPath, "exp_while_held")
	anchored := make(chan error, 1)
	go func() { anchored <- p.a.anchorer.CheckAndAnchor() }()
	select {
	case <-arrived:
	case err := <-anchored:
		close(release)
		t.Fatalf("the anchor ended without minting (%v)", err)
	case <-time.After(2 * time.Minute):
		close(release)
		t.Fatal("the anchor's mint never arrived at the hold")
	}
	select {
	case err := <-anchored:
		close(release)
		t.Fatalf("A HEAD WAS MINTED BETWEEN THE PAGE'S READ AND ITS WRITE (anchor: %v)", err)
	case <-time.After(2 * time.Second):
	}
	close(release)
	if err := <-checked; err != nil {
		t.Fatalf("the held check: %v", err)
	}
	if err := <-anchored; err != nil {
		t.Fatalf("the anchor that waited: %v", err)
	}
	got := p.recorded(t)
	if len(got) != 2 || got[0] == got[1] {
		t.Fatalf("the record carries %v, want A and then B, once each", got)
	}
	if left := besideKey(t, p.f.keyPath); len(left) != 0 {
		t.Fatalf("left beside the key once B was recorded: %v", left)
	}
}

type materializeRefuses struct{ eventProjection }

func (materializeRefuses) Materialize(*ledger.Event) error {
	return errors.New("test: the projection refuses the head")
}

func TestAHeldRecordSetsNoSuccessorAside(t *testing.T) {
	p := newPageFixture(t)
	escA := p.escrow(t)
	p.check(t, escA, "A checked")

	c := continuitytest.SuccessorKey(t)
	waited := make(chan error, 1)
	p.a.successor.afterTake = func() {
		p.a.successor.afterTake = nil
		p.a.door.mu.Lock()
		p.a.door.st = materializeRefuses{p.a.door.st}
		p.a.door.mu.Unlock()
		go func() {
			_, err := p.a.successor.setAside(c)
			waited <- err
		}()
	}
	appendFixtureEvent(t, p.a, p.f.keyPath, "exp_head_that_fails")
	_ = p.a.anchorer.CheckAndAnchor()
	if reason, safe := p.a.SafeMode(); !safe || !strings.Contains(reason, "did not materialize") {
		t.Fatalf("rig: the head's failed projection did not enter SAFE: %q", reason)
	}
	if err := <-waited; !errors.Is(err, errSuccessorRecordHeld) {
		t.Fatalf("the setting aside after the held record: %v, want it refused as held", err)
	}

	if _, err := os.Lstat(continuitytest.SuccessorPendingPath(p.f.keyPath)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("A HELD RECORD TOOK A SUCCESSOR ASIDE (%v)", err)
	}
}

func TestAPageCheckWhoseKeyIsNotSetAsideSaysSo(t *testing.T) {
	p := newPageFixture(t)
	held := false
	p.a.successor.held = func() bool { return held }
	refused := func(sealed []byte, why, aside string) {
		t.Helper()
		held = true
		defer func() { held = false }()
		view, err := continuityDoor(p.a).EscrowCheck(sealed, p.pass)
		if err != nil {
			t.Fatalf("%s: the check: %v", why, err)
		}
		if view.Successor == nil || view.Successor.Checked != "not_set_aside" || view.Successor.SetAside != aside {
			t.Fatalf("%s: the reply says %+v, want this check's key said as not set aside, and set aside %q", why, view.Successor, aside)
		}
	}
	refused(p.escrow(t), "an empty slot", "none")
	if _, err := os.Lstat(continuitytest.SuccessorPendingPath(p.f.keyPath)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refused setting aside left a file (%v)", err)
	}

	esc := p.escrow(t)
	p.check(t, esc, "the file checked")
	waiting := p.pending(t)
	refused(esc, "the same file checked again", "waiting")
	if again := p.pending(t); !bytes.Equal(again, waiting) {
		t.Fatal("a refused check moved the key the first check set aside")
	}
}

func TestReplacingTheSuccessorIsANewEscrowFileFromThePage(t *testing.T) {
	p := newPageFixture(t)
	door := continuityDoor(p.a)
	escA := p.escrow(t)
	p.check(t, escA, "A checked")
	p.anchor("exp_records_a")
	p.anchor("exp_witnesses_a")
	if r := door.View().Successor.Record; r != "witnessed" {
		t.Fatalf("A carried and covered: the record is %q, want witnessed", r)
	}

	escB, _, err := door.EscrowCreate(p.pass)
	if err != nil {
		t.Fatalf("the page did not make a new escrow file: %v", err)
	}
	p.check(t, escB, "B, made by the page, checked")
	p.anchor("exp_records_b")
	if recs := p.recorded(t); len(recs) != 2 {
		t.Fatalf("the record carries %v, want A then B", recs)
	}
	if r := door.View().Successor.Record; r != "recorded" {
		t.Fatalf("B carried and not yet covered by a receipt: the record is %q, want recorded", r)
	}
	p.anchor("exp_witnesses_b")
	if r := door.View().Successor.Record; r != "witnessed" {
		t.Fatalf("B covered by a later receipt: the record is %q, want witnessed", r)
	}

	checked := func(sealed []byte, why string) string {
		t.Helper()
		v, err := door.EscrowCheck(sealed, p.pass)
		if err != nil || v.Successor == nil {
			t.Fatalf("%s: %v %+v", why, err, v.Successor)
		}
		return v.Successor.Checked
	}
	if c := checked(escA, "A checked again"); c != "recorded_not_in_force" {
		t.Fatalf("A checked again after B: %q, want recorded_not_in_force", c)
	}
	if c := checked(escB, "B checked again"); c != "in_force" {
		t.Fatalf("B checked again: %q, want in_force", c)
	}
}

func (p *pageFixture) restartedFrom(t *testing.T) *App {
	t.Helper()
	return p.restart(t, p.a)
}

func (p *pageFixture) restart(t *testing.T, a *App) *App {
	t.Helper()
	stopApp(t, a)
	cfg, err := ReadConfig(p.f.cfg.SourcePath)
	if err != nil {
		t.Fatalf("the saved configuration: %v", err)
	}
	next := New(cfg)
	if err := startLiveForTest(next); err != nil {
		t.Fatalf("restart: %v", err)
	}
	t.Cleanup(func() { stopApp(t, next) })
	return next
}

func TestTheSuccessorLinesFollowTheWitnessInForce(t *testing.T) {
	p := newPageFixture(t)
	p.check(t, p.escrow(t), "A checked")
	p.anchor("exp_records_a")
	if r := continuityDoor(p.a).View().Successor.Record; r != "recorded" {
		t.Fatalf("fixture: A carried and not yet covered reads %q, want recorded", r)
	}
	if _, err := p.a.applyConfigChange(map[string]any{"witness.url": ""}); err != nil {
		t.Fatalf("clearing witness.url: %v", err)
	}
	if r := continuityDoor(p.a).View().Successor.Record; r != "recorded" {
		t.Fatalf("before the restart the witness still anchors, yet the record line is %q", r)
	}
	a := p.restartedFrom(t)
	door := continuityDoor(a)
	if r := door.View().Successor.Record; r != "recorded_no_witness" {
		t.Fatalf("after the restart no witness will confirm A, yet the record line is %q", r)
	}
	v, err := door.EscrowCheck(p.escrow(t), p.pass)
	if err != nil {
		t.Fatalf("B checked: %v", err)
	}
	if v.Successor == nil || v.Successor.SetAside != "no_witness" {
		t.Fatalf("with no witness in force a key set aside reads %+v: no witnessed record will carry it", v.Successor)
	}

}

func TestAHomeThatGainsAWitnessIsToldSoOnlyOnceItAnchors(t *testing.T) {
	p := newPageFixture(t)
	p.check(t, p.escrow(t), "A checked")
	p.anchor("exp_records_a")
	if _, err := p.a.applyConfigChange(map[string]any{"witness.url": ""}); err != nil {
		t.Fatalf("clearing witness.url: %v", err)
	}
	a := p.restartedFrom(t)
	door := continuityDoor(a)
	if _, err := door.EscrowCheck(p.escrow(t), p.pass); err != nil {
		t.Fatalf("B checked: %v", err)
	}
	if _, err := a.applyConfigChange(map[string]any{"witness.url": p.f.witness.URL()}); err != nil {
		t.Fatalf("setting witness.url: %v", err)
	}
	if sv := door.View().Successor; sv.Record != "recorded_no_witness" || sv.SetAside != "no_witness" {
		t.Fatalf("before the restart no witness anchors, yet the page reads %+v", sv)
	}
	door = continuityDoor(p.restart(t, a))
	sv := door.View().Successor
	if (sv.Record != "recorded" && sv.Record != "witnessed") || (sv.SetAside != "waiting" && sv.SetAside != "none") {
		t.Fatalf("after the restart the witness anchors, yet the page reads %+v", sv)
	}
}

func TestAnOlderFileWithNoWitnessInForceIsNotSentToAWitness(t *testing.T) {
	p := newPageFixture(t)
	escA := p.escrow(t)
	p.check(t, escA, "A checked")
	p.anchor("exp_records_a")
	p.anchor("exp_witnesses_a")
	p.check(t, p.escrow(t), "B checked")
	p.anchor("exp_records_b")
	p.anchor("exp_witnesses_b")
	if _, err := p.a.applyConfigChange(map[string]any{"witness.url": ""}); err != nil {
		t.Fatalf("clearing witness.url: %v", err)
	}
	door := continuityDoor(p.restartedFrom(t))
	if r := door.View().Successor.Record; r != "witnessed" {
		t.Fatalf("B covered before the witness was cleared reads %q, want witnessed", r)
	}
	v, err := door.EscrowCheck(escA, p.pass)
	if err != nil || v.Successor == nil {
		t.Fatalf("A checked again: %v %+v", err, v.Successor)
	}
	if v.Successor.Checked != "not_in_force_no_witness" {
		t.Fatalf("A checked again with no witness in force reads %q, want not_in_force_no_witness", v.Successor.Checked)
	}
}

func TestSingleAnchorFixtureParksOverdueWitnessTimerUntilCancelled(t *testing.T) {
	f := newSealedFixture(t)
	f.bootAndAnchor(t)

	a := New(f.cfg)
	var parkedFired atomic.Int32
	if err := startLiveSingleAnchorWithHookForTest(a, func() error {
		if !a.gate.Paused() {
			return errors.New("a.gate must stay paused until after witness is cancelled")
		}
		a.timeFac.Every("witness", time.Millisecond, func() { parkedFired.Add(1) })
		time.Sleep(50 * time.Millisecond)
		if got := parkedFired.Load(); got != 0 {
			return fmt.Errorf("overdue witness timer fired %d time(s) while parked before Cancel", got)
		}
		return nil
	}); err != nil {
		t.Fatalf("single-anchor start: %v", err)
	}
	t.Cleanup(func() { stopApp(t, a) })
	time.Sleep(50 * time.Millisecond)
	if got := parkedFired.Load(); got != 0 {
		t.Fatalf("cancelled witness timer fired %d time(s) after Resume", got)
	}
	before := f.witness.BookmarksSeen()
	appendFixtureEvent(t, a, f.keyPath, "exp_single_anchor_control")
	if err := a.anchorer.CheckAndAnchor(); err != nil {
		t.Fatalf("direct CheckAndAnchor: %v", err)
	}
	if got := f.witness.BookmarksSeen() - before; got != 1 {
		t.Fatalf("direct CheckAndAnchor sent %d bookmarks, want exactly 1", got)
	}

	f2 := newSealedFixture(t)
	f2.bootAndAnchor(t)
	a2 := New(f2.cfg)
	if err := startLiveUnsettled(a2); err != nil {
		t.Fatalf("unparked start: %v", err)
	}
	t.Cleanup(func() { stopApp(t, a2) })
	var unparkedFired atomic.Int32
	a2.timeFac.Every("witness", time.Millisecond, func() { unparkedFired.Add(1) })
	deadline := time.Now().Add(2 * time.Second)
	for unparkedFired.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	a2.timeFac.Cancel("witness")
	if unparkedFired.Load() == 0 {
		t.Fatal("control failed: unparked overdue witness timer did not fire before Cancel")
	}

	checkHookFailureTeardown := func(app *App, gotErr, wantHookErr error) error {
		if !errors.Is(gotErr, wantHookErr) {
			return fmt.Errorf("returned %v, want %v", gotErr, wantHookErr)
		}
		var pending *ShutdownPending
		if errors.As(gotErr, &pending) {
			return fmt.Errorf("returned ShutdownPending alongside hook error: %v", gotErr)
		}
		if gotErr.Error() != wantHookErr.Error() {
			return fmt.Errorf("returned joined error %q alongside hook error %q", gotErr.Error(), wantHookErr.Error())
		}
		if app.stopDone == nil {
			return errors.New("app.stopDone is nil (Shutdown never started)")
		}
		select {
		case <-app.stopDone:
		default:
			return errors.New("app.stopDone was not closed when helper returned")
		}
		if app.stopErr != nil {
			return fmt.Errorf("app.stopErr = %v, want nil", app.stopErr)
		}
		return nil
	}

	f3 := newSealedFixture(t)
	f3.bootAndAnchor(t)
	a3 := New(f3.cfg)
	var failedHookFired atomic.Int32
	errForced := errors.New("forced hook failure")
	gotErr := startLiveSingleAnchorWithHookForTest(a3, func() error {
		a3.timeFac.Every("witness", time.Millisecond, func() { failedHookFired.Add(1) })
		return errForced
	})
	if cerr := checkHookFailureTeardown(a3, gotErr, errForced); cerr != nil {
		t.Fatalf("forced hook failure teardown check: %v", cerr)
	}
	if a3.gate.Paused() {
		t.Fatal("a.gate remained paused after forced hook failure")
	}
	time.Sleep(50 * time.Millisecond)
	if got := failedHookFired.Load(); got != 0 {
		t.Fatalf("witness timer fired %d time(s) after forced hook failure", got)
	}
	a3After := New(f3.cfg)
	if err := startLiveSingleAnchorForTest(a3After); err != nil {
		t.Fatalf("re-booting identity after forced hook failure shutdown: %v", err)
	}
	stopApp(t, a3After)

	delayed := &App{stopDone: make(chan struct{})}
	if err := checkHookFailureTeardown(delayed, errors.Join(errForced, &ShutdownPending{Cause: context.DeadlineExceeded}), errForced); err == nil {
		t.Fatal("control failed: checkHookFailureTeardown accepted ShutdownPending with open stopDone")
	}
	if err := checkHookFailureTeardown(delayed, errForced, errForced); err == nil {
		t.Fatal("control failed: checkHookFailureTeardown accepted unclosed stopDone")
	}
	failedStop := &App{stopDone: make(chan struct{}), stopErr: errors.New("injected stop error")}
	close(failedStop.stopDone)
	if err := checkHookFailureTeardown(failedStop, errors.Join(errForced, failedStop.stopErr), errForced); err == nil {
		t.Fatal("control failed: checkHookFailureTeardown accepted joined stop error")
	}
	if err := checkHookFailureTeardown(failedStop, errForced, errForced); err == nil {
		t.Fatal("control failed: checkHookFailureTeardown accepted non-nil stopErr")
	}
}
