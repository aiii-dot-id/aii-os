package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/genesis"
	"github.com/aiii-dot-id/aii-os/internal/genesis/genesistest"
)

func TestRing5ObservedBoundAtBootBirthAndDegradedRecovery(t *testing.T) {
	ring5URL := genesistest.Ring5Server(t)

	t.Run("boot fails closed on corrupt ring5-observed.json and stays clean on baseline", func(t *testing.T) {
		dir, keyPath, ledgerPath, dbPath := recordedBy(t, "ObservedBoot", nil)
		cfg := safebootConfig(t, dir, "ObservedBoot", keyPath, ledgerPath, dbPath)
		cfg.Genesis.FirewallURL, cfg.Genesis.FetchAttempts = ring5URL, 1

		sidecar := filepath.Join(dir, genesis.Ring5ObservedFileName)
		if err := os.WriteFile(sidecar, []byte(`{"schema_version":1,"observations":[`), 0o600); err != nil {
			t.Fatal(err)
		}

		a := New(cfg)
		if err := a.startLive(); err != nil {
			t.Fatalf("boot with corrupt sidecar returned error instead of SAFE: %v", err)
		}
		reason, held := a.SafeMode()
		trigger, _, _ := a.safeCause()
		stopApp(t, a)
		if !held || trigger != safeRing5 || !strings.Contains(reason, genesis.Ring5ObservedFileName) {
			t.Fatalf("corrupt sidecar boot: held=%v trigger=%d reason=%q", held, trigger, reason)
		}

		if err := os.Remove(sidecar); err != nil {
			t.Fatal(err)
		}
		b := New(cfg)
		if err := b.startLive(); err != nil {
			t.Fatalf("clean baseline boot failed: %v", err)
		}
		bHeld := false
		if _, held := b.SafeMode(); held {
			bHeld = true
		}
		bLive := b.live.Load()
		stopApp(t, b)
		if bHeld || !bLive {
			t.Fatalf("clean baseline boot did not go live: held=%v live=%v", bHeld, bLive)
		}
		if _, err := os.Stat(sidecar); !os.IsNotExist(err) {
			t.Fatalf("baseline boot unexpectedly created %s: %v", sidecar, err)
		}
	})

	t.Run("birth refuses when ring5-observed.json fails verification before commit", func(t *testing.T) {
		a := birthApp(t, providerEntry{Name: "Local", APIType: "openai", URL: "http://127.0.0.1:1/v1", DefaultModel: "m", Default: true})
		cfg := *a.cfg
		cfg.Genesis.ServerURL = ""
		cfg.Genesis.FirewallURL = ring5URL
		cfg.Genesis.BootstrapURL = ""
		cfg.Genesis.FetchAttempts = 1
		a.cfg = &cfg
		a.ring5Content = ""
		a.ring5Why = ""

		dir := filepath.Dir(cfg.Identity.LedgerPath)
		sidecar := filepath.Join(dir, genesis.Ring5ObservedFileName)
		if err := os.WriteFile(sidecar, []byte(`{"schema_version":99,"observations":[]}`), 0o600); err != nil {
			t.Fatal(err)
		}

		a.genesisClient = cfg.Genesis.clientForDataDir(a.lifetime(), ring5ObservedDirFor(cfg))
		_, _ = a.foundingArtifacts.fetchMissing(a.lifetime(), cfg)
		if a.ring5Content != "" {
			t.Fatal("birth founding fetch admitted Ring 5 despite corrupt ring5-observed.json")
		}
		if !strings.Contains(a.ring5Why, genesis.Ring5ObservedFileName) {
			t.Fatalf("a.ring5Why = %q, want mention of %s", a.ring5Why, genesis.Ring5ObservedFileName)
		}
		if _, err := a.handleGenesis(context.Background(), &dashboard.GenesisRequest{Provider: "Local"}); err == nil {
			t.Fatal("birth committed despite Ring 5 sidecar verification failure")
		}
	})

	t.Run("degraded Ring 5 recovery binds dataDir sidecar and transitions to SAFE on refusal", func(t *testing.T) {
		prev := ring5RetryFirst
		t.Cleanup(func() { ring5RetryFirst = prev })
		ring5RetryFirst = 50 * time.Millisecond

		gate, open, asked := ring5Gate(t)
		dir, keyPath, ledgerPath, dbPath := recordedBy(t, "ObservedWait", nil)
		cfg := safebootConfig(t, dir, "ObservedWait", keyPath, ledgerPath, dbPath)
		cfg.Genesis.FirewallURL, cfg.Genesis.FetchAttempts, cfg.Genesis.Ring5RetrySeconds = gate, 1, 1

		a := New(cfg)
		if err := a.startLive(); err != nil {
			t.Fatalf("degraded start failed: %v", err)
		}
		if trigger, _, _ := a.safeCause(); trigger != safeRing5Unreached {
			stopApp(t, a)
			t.Fatalf("trigger = %d, want safeRing5Unreached", trigger)
		}

		deadline := time.Now().Add(15 * time.Second)
		for asked.Load() < 2 && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		if asked.Load() < 2 {
			stopApp(t, a)
			t.Fatalf("waiting start did not retry Ring 5: %d requests", asked.Load())
		}

		sidecar := filepath.Join(dir, genesis.Ring5ObservedFileName)
		if err := os.WriteFile(sidecar, []byte(`{"schema_version":1,"observations":[],"extra":true}`), 0o600); err != nil {
			stopApp(t, a)
			t.Fatal(err)
		}
		open()
		for !a.restarting.Load() && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		restarted := a.restarting.Load()
		stopApp(t, a)
		if !restarted {
			t.Fatal("DEGRADED recovery did not restart when ring5-observed.json failed verification")
		}

		b := New(cfg)
		if err := b.startLive(); err != nil {
			t.Fatalf("restarted boot failed: %v", err)
		}
		reason, held := b.SafeMode()
		trigger, _, _ := b.safeCause()
		stopApp(t, b)
		if !held || trigger != safeRing5 || !strings.Contains(reason, genesis.Ring5ObservedFileName) {
			t.Fatalf("restarted boot after corrupt sidecar: held=%v trigger=%d reason=%q", held, trigger, reason)
		}
	})
}
