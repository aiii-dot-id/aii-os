package app

import (
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/tools"
)

func TestCommitConfigIntegrationPreservesRestorePublicationAndDeferredSingleBroadcast(t *testing.T) {
	dir := t.TempDir()
	cfg := defaultConfig()
	cfg.SourcePath = filepath.Join(dir, "config.json")
	cfg.Identity.LedgerPath = filepath.Join(dir, "identity.ledger")
	if _, err := saveConfig(cfg); err != nil {
		t.Fatal(err)
	}

	a := New(cfg)
	st := newAdmissionStore(t, t.TempDir())
	a.store = st
	opts, err := a.buildPluginOptions(st, tools.NewRegistry(t.TempDir(), nil, tools.Timeouts{}), nil)
	if err != nil {
		t.Fatal(err)
	}
	a.pluginOpts = opts

	var broadcasts atomic.Int64
	var ownersHeld atomic.Bool
	var broadcastsWhileOwnersHeld atomic.Int64
	a.dashboard = dashboard.New("127.0.0.1", 0, &dashboard.WSHandler{
		GetConfig: func() *dashboard.ConfigState {
			if ownersHeld.Load() {
				broadcastsWhileOwnersHeld.Add(1)
			}
			broadcasts.Add(1)
			return &dashboard.ConfigState{}
		},
	})

	orig1 := a.configSnapshot()
	errDurability := errors.New("injected post-publish durability error")
	var customPersistCalled, settle1Called bool
	published1, err1 := a.commitConfigWith(
		orig1,
		func(c *Config) { c.Timezone = "Europe/Lisbon" },
		nil,
		func() { settle1Called = true },
		func(c *Config) (bool, error) {
			customPersistCalled = true
			pub, serr := saveConfig(c)
			if serr != nil {
				return pub, serr
			}
			return true, errDurability
		},
	)
	if !customPersistCalled {
		t.Fatal("commitConfigWith did not invoke custom persist hook (H10.S23 contract broken)")
	}
	if !published1 {
		t.Fatalf("commitConfigWith returned published=false on post-publish durability error (err=%v)", err1)
	}
	if !errors.Is(err1, errDurability) {
		t.Fatalf("commitConfigWith error = %v; want %v", err1, errDurability)
	}
	if !settle1Called {
		t.Fatal("commitConfigWith did not run settle after published=true")
	}
	if got := a.configSnapshot().Timezone; got != "Europe/Lisbon" {
		t.Fatalf("live config Timezone = %q; want Europe/Lisbon", got)
	}
	if got := broadcasts.Load(); got != 1 {
		t.Fatalf("broadcasts after published commitConfigWith = %d; want 1", got)
	}

	origPreFail := a.configSnapshot()
	errPrePublish := errors.New("injected pre-publish failure")
	var settlePreFailCalled bool
	publishedPreFail, errPreFail := a.commitConfigWith(
		origPreFail,
		func(c *Config) { c.Timezone = "Pacific/Auckland" },
		nil,
		func() { settlePreFailCalled = true },
		func(*Config) (bool, error) { return false, errPrePublish },
	)
	if publishedPreFail {
		t.Fatal("pre-publish failure reported published=true")
	}
	if !errors.Is(errPreFail, errPrePublish) {
		t.Fatalf("pre-publish error = %v; want %v", errPreFail, errPrePublish)
	}
	if settlePreFailCalled {
		t.Fatal("pre-publish failure ran settle")
	}
	if got := a.configSnapshot().Timezone; got != "Europe/Lisbon" {
		t.Fatalf("pre-publish failure mutated live config Timezone to %q", got)
	}
	if got := broadcasts.Load(); got != 1 {
		t.Fatalf("pre-publish failure changed broadcast count to %d; want 1", got)
	}

	orig2 := a.configSnapshot()
	var custody2Called, rollback2Called, settle2Called bool
	type commitResult struct {
		published bool
		err       error
	}

	a.ownersMu.Lock()
	ownersHeld.Store(true)
	unlocked := false
	unlockOwners := func() {
		if !unlocked {
			ownersHeld.Store(false)
			a.ownersMu.Unlock()
			unlocked = true
		}
	}
	defer unlockOwners()

	done := make(chan commitResult, 1)
	go func() {
		pub, cerr := a.commitConfigWithRollbackNoBroadcast(
			orig2,
			func(c *Config) { c.Timezone = "America/New_York" },
			func() error { custody2Called = true; return nil },
			func() error { rollback2Called = true; return nil },
			func() { settle2Called = true },
		)
		done <- commitResult{published: pub, err: cerr}
	}()

	var res commitResult
	select {
	case res = <-done:
	case <-time.After(2 * time.Second):
		unlockOwners()
		<-done
		t.Fatal("commitConfigWithRollbackNoBroadcast blocked while ownersMu was held (H11 deferred-broadcast / lock-order contract broken)")
	}

	if !custody2Called || !settle2Called || rollback2Called {
		t.Fatalf("unexpected hook states under NoBroadcast: custody=%v settle=%v rollback=%v", custody2Called, settle2Called, rollback2Called)
	}
	if !res.published || res.err != nil {
		t.Fatalf("commitConfigWithRollbackNoBroadcast returned (%v, %v); want (true, nil)", res.published, res.err)
	}
	if got := a.configSnapshot().Timezone; got != "America/New_York" {
		t.Fatalf("live config Timezone after NoBroadcast = %q; want America/New_York", got)
	}
	if got := broadcasts.Load(); got != 1 {
		t.Fatalf("broadcasts while ownersMu still held = %d; want 1 (zero new broadcasts before unlock)", got)
	}
	if got := broadcastsWhileOwnersHeld.Load(); got != 0 {
		t.Fatalf("BroadcastConfig ran %d time(s) while ownersMu was held; want 0", got)
	}

	unlockOwners()

	if res.published {
		a.profileChanged()
	}
	if got := broadcasts.Load(); got != 2 {
		t.Fatalf("broadcasts after deferred profileChanged = %d; want 2 (1 from commitConfigWith + 1 deferred)", got)
	}
	if got := broadcastsWhileOwnersHeld.Load(); got != 0 {
		t.Fatalf("BroadcastConfig ran %d time(s) while ownersMu was held; want 0", got)
	}
}
