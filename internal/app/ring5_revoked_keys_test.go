package app

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/genesis"
	"github.com/aiii-dot-id/aii-os/internal/genesis/genesistest"
	"github.com/aiii-dot-id/aii-os/internal/updates"
)

func TestABirthRefusedForARevokedRing5KeySaysItWasRevoked(t *testing.T) {
	const wantSentence = "The Ring 5 key served to this identity has been revoked by the platform: retry once the current chain is reachable."

	t.Run("wrapped typed error", func(t *testing.T) {
		a := birthApp(t, providerEntry{Name: "Local", APIType: "openai", URL: "http://127.0.0.1:1/v1", DefaultModel: "m", Default: true})
		wrapped := fmt.Errorf("Ring 5 key aiii_ring5_20260602_k14: %w", genesis.ErrRing5KeyRevoked)
		a.ring5Content, a.ring5Why = "", foundingWhy(wrapped)
		if a.ring5Why != wantSentence {
			t.Fatalf("foundingWhy = %q, want %q", a.ring5Why, wantSentence)
		}
		_, err := a.handleGenesis(context.Background(), &dashboard.GenesisRequest{Provider: "Local"})
		if err == nil {
			t.Fatal("birth succeeded without a verified Ring 5")
		}
		if !strings.Contains(err.Error(), wantSentence) {
			t.Fatalf("birth refusal %q does not carry %q", err, wantSentence)
		}
		if strings.Contains(err.Error(), "reachable?") {
			t.Fatalf("birth refusal %q fell back to reachable? hint", err)
		}
	})

	t.Run("live founding fetch keeps dashboard and refuses birth with ruled reason", func(t *testing.T) {
		ret := liveRing5Retirement(t)
		restore := genesis.AddRevokedRing5KeysForTest(ret.KeyID)
		defer restore()

		ring5URL := genesistest.Ring5Server(t)
		a := birthApp(t, providerEntry{Name: "Local", APIType: "openai", URL: "http://127.0.0.1:1/v1", DefaultModel: "m", Default: true})
		cfg := *a.cfg
		cfg.Genesis.ServerURL = ""
		cfg.Genesis.FirewallURL = ring5URL
		cfg.Genesis.BootstrapURL = ""
		a.cfg = &cfg
		a.genesisClient = genesis.NewClient("", ring5URL, "")
		a.ring5Content = ""
		a.ring5Why = ""

		a.fetchFoundingArtifacts(cfg)
		if a.ring5Content != "" {
			t.Fatal("fetchFoundingArtifacts admitted a revoked Ring 5 domain key")
		}
		if a.ring5Why != wantSentence {
			t.Fatalf("a.ring5Why = %q, want %q", a.ring5Why, wantSentence)
		}
		_, err := a.handleGenesis(context.Background(), &dashboard.GenesisRequest{Provider: "Local"})
		if err == nil || !strings.Contains(err.Error(), wantSentence) || strings.Contains(err.Error(), "reachable?") {
			t.Fatalf("birth refusal = %v, want %q without reachable?", err, wantSentence)
		}
	})
}

func TestAnEstablishedIdentityWaitingForRing5GoesToSafeOnARevokedKeyAndRecoversOnCurrentChain(t *testing.T) {
	const wantSentence = "The Ring 5 key served to this identity has been revoked by the platform: retry once the current chain is reachable."
	ret := liveRing5Retirement(t)

	prev := ring5RetryFirst
	t.Cleanup(func() { ring5RetryFirst = prev })
	ring5RetryFirst = 50 * time.Millisecond

	gate, open, asked := ring5Gate(t)
	dir, keyPath, ledgerPath, dbPath := recordedBy(t, "RevokedKey", nil)
	cfg := safebootConfig(t, dir, "RevokedKey", keyPath, ledgerPath, dbPath)
	cfg.Genesis.FirewallURL, cfg.Genesis.FetchAttempts, cfg.Genesis.Ring5RetrySeconds = gate, 1, 1

	// Stage 1: server answers 503 -> DEGRADED wait, keeps asking; when answered
	// with a chain signed by a revoked key, askForRing5 requests restart.
	a := New(cfg)
	if err := a.startLive(); err != nil {
		t.Fatalf("start waiting for Ring 5 failed: %v", err)
	}
	if trigger, _, _ := a.safeCause(); trigger != safeRing5Unreached {
		stopApp(t, a)
		t.Fatalf("trigger = %d, want safeRing5Unreached", trigger)
	}
	deadline := time.Now().Add(20 * time.Second)
	for asked.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if asked.Load() < 2 {
		stopApp(t, a)
		t.Fatalf("waiting start did not ask again: %d requests", asked.Load())
	}

	restore := genesis.AddRevokedRing5KeysForTest(ret.KeyID)
	open()
	for !a.restarting.Load() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	restarted := a.restarting.Load()
	stopApp(t, a)
	if !restarted {
		restore()
		t.Fatal("DEGRADED start answered with a revoked Ring 5 key did not request restart")
	}

	// Stage 2a: the next start fetches the still-revoked key chain and enters
	// SAFE with the ruled sentence, without asking again.
	b := New(cfg)
	if err := b.startLive(); err != nil {
		restore()
		t.Fatalf("restarted start on revoked Ring 5 key returned error instead of SAFE: %v", err)
	}
	reason, held := b.SafeMode()
	trigger, _, _ := b.safeCause()
	c, cerr := b.continuityState()
	before := asked.Load()
	time.Sleep(250 * time.Millisecond)
	after := asked.Load()
	bRestarting := b.restarting.Load()
	stopApp(t, b)
	if !held || trigger != safeRing5 || cerr != nil || c.Mode != "safe" {
		restore()
		t.Fatalf("restarted start on revoked Ring 5 key not in SAFE: held=%v trigger=%d mode=%q err=%v", held, trigger, c.Mode, cerr)
	}
	if !strings.Contains(reason, wantSentence) {
		restore()
		t.Fatalf("SAFE reason %q does not contain ruled sentence %q", reason, wantSentence)
	}
	if after != before || bRestarting {
		restore()
		t.Fatalf("SAFE start on revoked Ring 5 key asked again (%d -> %d) or restarted (%v)", before, after, bRestarting)
	}

	// Stage 2b: when the current unrevoked chain answers, the next start completes normally.
	restore()
	normal := New(cfg)
	if err := normal.startLive(); err != nil {
		t.Fatalf("start on current Ring 5 chain failed: %v", err)
	}
	nReason, nHeld := normal.SafeMode()
	nLive := normal.live.Load()
	stopApp(t, normal)
	if nHeld || !nLive {
		t.Fatalf("start on current Ring 5 chain did not recover to normal: held=%v live=%v reason=%q", nHeld, nLive, nReason)
	}
}

func TestARevokedRing5KeyLeavesAnArmedUpdateRollbackArmed(t *testing.T) {
	if ranWithPrivateUpdateTarget(t) {
		return
	}
	const wantSentence = "The Ring 5 key served to this identity has been revoked by the platform: retry once the current chain is reachable."
	// Found the fixture under the valid chain, before the simulated failure at boot.
	dir, keyPath, ledgerPath, dbPath := recordedBy(t, "ArmedRevokedKey", nil)
	ret := liveRing5Retirement(t)
	restore := genesis.AddRevokedRing5KeysForTest(ret.KeyID)
	defer restore()

	armedUpdate(t, dir)

	cfg := safebootConfig(t, dir, "ArmedRevokedKey", keyPath, ledgerPath, dbPath)
	cfg.Genesis.FirewallURL = genesistest.Ring5Server(t)
	cfg.Genesis.FetchAttempts = 1
	a := New(cfg)
	if err := a.startLive(); err != nil {
		t.Fatalf("startLive with armed rollback and revoked Ring 5 key failed: %v", err)
	}
	reason, held := a.SafeMode()
	trigger, _, _ := a.safeCause()
	stopApp(t, a)
	if !held || trigger != safeRing5 {
		t.Fatalf("expected safeRing5, got held=%v trigger=%d reason=%q", held, trigger, reason)
	}
	if !strings.Contains(reason, wantSentence) {
		t.Fatalf("SAFE reason %q does not contain %q", reason, wantSentence)
	}
	if !updates.RollbackArmed(dir) || fileExists(filepath.Join(dir, ".boot_completed")) {
		t.Fatalf("armed rollback was disarmed or boot marker written: armed=%v marker=%v", updates.RollbackArmed(dir), fileExists(filepath.Join(dir, ".boot_completed")))
	}
}
