package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/genesis"
	"github.com/aiii-dot-id/aii-os/internal/genesis/genesistest"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

func retargetAliasAfterClaim(t *testing.T, linkDir, decoyDir string) *bool {
	t.Helper()
	var retargeted bool
	prev := startupClaimStep
	t.Cleanup(func() { startupClaimStep = prev })
	startupClaimStep = func(step string) {
		if step != "afterClaim" || retargeted {
			return
		}
		if err := os.Remove(linkDir); err != nil {
			t.Errorf("remove alias %s: %v", linkDir, err)
			return
		}
		if err := os.Symlink(decoyDir, linkDir); err != nil {
			t.Errorf("retarget alias %s -> %s: %v", linkDir, decoyDir, err)
			return
		}
		retargeted = true
	}
	return &retargeted
}

func TestRing5ObservedBindsClaimedLedgerDirAcrossStartupPaths(t *testing.T) {
	ring5URL := genesistest.Ring5Server(t)

	t.Run("boot_uses_claimed_ledger_dir_not_retargeted_alias", func(t *testing.T) {
		t.Run("corrupt_sidecar_in_claimed_dir_still_refuses_after_alias_moves_to_clean_decoy", func(t *testing.T) {
			realDir, _, _, _ := recordedBy(t, "ClaimedBootCorrupt", nil)
			if err := os.WriteFile(filepath.Join(realDir, genesis.Ring5ObservedFileName), []byte(`{"schema_version":1,"observations":[`), 0o600); err != nil {
				t.Fatal(err)
			}
			home := t.TempDir()
			decoyDir := t.TempDir()
			linkDir := filepath.Join(t.TempDir(), "data-link")
			if err := os.Symlink(realDir, linkDir); err != nil {
				t.Skipf("symlink creation unavailable: %v", err)
			}

			cfg := safebootConfig(
				t,
				home,
				"ClaimedBootCorrupt",
				filepath.Join(linkDir, "identity.sec"),
				filepath.Join(linkDir, "ledger.jsonl"),
				filepath.Join(linkDir, "aii.db"),
			)
			cfg.Genesis.FirewallURL, cfg.Genesis.FetchAttempts = ring5URL, 1

			retargeted := retargetAliasAfterClaim(t, linkDir, decoyDir)
			a := New(cfg)
			if err := a.startLive(); err != nil {
				t.Fatalf("startLive returned error instead of SAFE: %v", err)
			}
			reason, held := a.SafeMode()
			trigger, _, _ := a.safeCause()
			stopApp(t, a)
			if !*retargeted {
				t.Fatal("startupClaimStep did not retarget alias after claimStartup")
			}
			if !held || trigger != safeRing5 || !strings.Contains(reason, genesis.Ring5ObservedFileName) {
				t.Fatalf("boot missed corrupt sidecar in claimed dir after alias retarget: held=%v trigger=%d reason=%q", held, trigger, reason)
			}
		})

		t.Run("corrupt_sidecar_in_decoy_dir_does_not_poison_clean_claimed_boot", func(t *testing.T) {
			realDir, _, _, _ := recordedBy(t, "ClaimedBootClean", nil)
			home := t.TempDir()
			decoyDir := t.TempDir()
			if err := os.WriteFile(filepath.Join(decoyDir, genesis.Ring5ObservedFileName), []byte(`{"schema_version":1,"observations":[`), 0o600); err != nil {
				t.Fatal(err)
			}
			linkDir := filepath.Join(t.TempDir(), "data-link")
			if err := os.Symlink(realDir, linkDir); err != nil {
				t.Skipf("symlink creation unavailable: %v", err)
			}

			cfg := safebootConfig(
				t,
				home,
				"ClaimedBootClean",
				filepath.Join(linkDir, "identity.sec"),
				filepath.Join(linkDir, "ledger.jsonl"),
				filepath.Join(linkDir, "aii.db"),
			)
			cfg.Genesis.FirewallURL, cfg.Genesis.FetchAttempts = ring5URL, 1

			retargeted := retargetAliasAfterClaim(t, linkDir, decoyDir)
			a := New(cfg)
			if err := a.startLive(); err != nil {
				t.Fatalf("clean claimed startLive failed: %v", err)
			}
			reason, held := a.SafeMode()
			live := a.live.Load()
			stopApp(t, a)
			if !*retargeted {
				t.Fatal("startupClaimStep did not retarget alias after claimStartup")
			}
			if held || !live {
				t.Fatalf("boot read decoy dir sidecar after alias retarget: held=%v live=%v reason=%q", held, live, reason)
			}
		})
	})

	t.Run("firstboot_ceremony_uses_claimed_ledger_dir_not_retargeted_alias", func(t *testing.T) {
		t.Run("corrupt_sidecar_in_claimed_dir_refuses_ring5_after_alias_moves_to_clean_decoy", func(t *testing.T) {
			holdRing5AsksOff(t)
			realDir := t.TempDir()
			if err := os.WriteFile(filepath.Join(realDir, genesis.Ring5ObservedFileName), []byte(`{"schema_version":99,"observations":[]}`), 0o600); err != nil {
				t.Fatal(err)
			}
			home := t.TempDir()
			decoyDir := t.TempDir()
			linkDir := filepath.Join(t.TempDir(), "data-link")
			if err := os.Symlink(realDir, linkDir); err != nil {
				t.Skipf("symlink creation unavailable: %v", err)
			}

			cfg := defaultConfig()
			cfg.SourcePath = filepath.Join(home, "config.json")
			cfg.Identity = IdentityConfig{
				KeyPath:    filepath.Join(linkDir, "identity.sec"),
				LedgerPath: filepath.Join(linkDir, "ledger.jsonl"),
				DBPath:     filepath.Join(linkDir, "aii.db"),
			}
			cfg.Dashboard.Port = 0
			cfg.Tools.CWD = home
			cfg.Logs.Dir = filepath.Join(home, "log")
			cfg.Witness.URL = ""
			cfg.Certificate.ServerURL = "none"
			cfg.Genesis = GenesisConfig{
				ServerURL:     "",
				FirewallURL:   ring5URL,
				BootstrapURL:  "",
				FetchAttempts: 1,
			}

			retargeted := retargetAliasAfterClaim(t, linkDir, decoyDir)
			a := New(cfg)
			if err := a.startFirstboot(); err != nil {
				t.Fatalf("startFirstboot failed: %v", err)
			}
			stopApp(t, a)
			if !*retargeted {
				t.Fatal("startupClaimStep did not retarget alias after claimStartup")
			}
			founding := a.currentFounding()
			if founding.ring5Content != "" {
				t.Fatal("firstboot admitted Ring 5 despite corrupt ring5-observed.json in claimed dir")
			}
			if !strings.Contains(founding.ring5Why, genesis.Ring5ObservedFileName) {
				t.Fatalf("firstboot ring5Why = %q, want mention of %s", founding.ring5Why, genesis.Ring5ObservedFileName)
			}
		})

		t.Run("corrupt_sidecar_in_decoy_dir_does_not_poison_clean_claimed_firstboot", func(t *testing.T) {
			holdRing5AsksOff(t)
			realDir := t.TempDir()
			home := t.TempDir()
			decoyDir := t.TempDir()
			if err := os.WriteFile(filepath.Join(decoyDir, genesis.Ring5ObservedFileName), []byte(`{"schema_version":99,"observations":[]}`), 0o600); err != nil {
				t.Fatal(err)
			}
			linkDir := filepath.Join(t.TempDir(), "data-link")
			if err := os.Symlink(realDir, linkDir); err != nil {
				t.Skipf("symlink creation unavailable: %v", err)
			}

			cfg := defaultConfig()
			cfg.SourcePath = filepath.Join(home, "config.json")
			cfg.Identity = IdentityConfig{
				KeyPath:    filepath.Join(linkDir, "identity.sec"),
				LedgerPath: filepath.Join(linkDir, "ledger.jsonl"),
				DBPath:     filepath.Join(linkDir, "aii.db"),
			}
			cfg.Dashboard.Port = 0
			cfg.Tools.CWD = home
			cfg.Logs.Dir = filepath.Join(home, "log")
			cfg.Witness.URL = ""
			cfg.Certificate.ServerURL = "none"
			cfg.Genesis = GenesisConfig{
				ServerURL:     "",
				FirewallURL:   ring5URL,
				BootstrapURL:  "",
				FetchAttempts: 1,
			}

			retargeted := retargetAliasAfterClaim(t, linkDir, decoyDir)
			a := New(cfg)
			if err := a.startFirstboot(); err != nil {
				t.Fatalf("startFirstboot failed: %v", err)
			}
			stopApp(t, a)
			if !*retargeted {
				t.Fatal("startupClaimStep did not retarget alias after claimStartup")
			}
			founding := a.currentFounding()
			if founding.ring5Content == "" || founding.ring5Why != "" {
				t.Fatalf("firstboot read decoy dir sidecar after alias retarget: ring5Len=%d ring5Why=%q", len(founding.ring5Content), founding.ring5Why)
			}
		})
	})

	t.Run("degraded_ring5_wait_uses_claimed_ledger_dir_not_retargeted_alias", func(t *testing.T) {
		t.Run("corrupt_sidecar_in_claimed_dir_refuses_recovery_after_alias_moves_to_clean_decoy", func(t *testing.T) {
			prev := ring5RetryFirst
			t.Cleanup(func() { ring5RetryFirst = prev })
			ring5RetryFirst = 50 * time.Millisecond

			gate, open, asked := ring5Gate(t)
			realDir, _, _, _ := recordedBy(t, "ClaimedWaitCorrupt", nil)
			home := t.TempDir()
			decoyDir := t.TempDir()
			linkDir := filepath.Join(t.TempDir(), "data-link")
			if err := os.Symlink(realDir, linkDir); err != nil {
				t.Skipf("symlink creation unavailable: %v", err)
			}

			cfg := safebootConfig(
				t,
				home,
				"ClaimedWaitCorrupt",
				filepath.Join(linkDir, "identity.sec"),
				filepath.Join(linkDir, "ledger.jsonl"),
				filepath.Join(linkDir, "aii.db"),
			)
			cfg.Genesis.FirewallURL, cfg.Genesis.FetchAttempts, cfg.Genesis.Ring5RetrySeconds = gate, 1, 1

			logs := logsink.CaptureForTest(t)
			retargeted := retargetAliasAfterClaim(t, linkDir, decoyDir)
			a := New(cfg)
			if err := a.startLive(); err != nil {
				t.Fatalf("degraded startLive failed: %v", err)
			}
			if !*retargeted {
				stopApp(t, a)
				t.Fatal("startupClaimStep did not retarget alias after claimStartup")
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

			if err := os.WriteFile(filepath.Join(realDir, genesis.Ring5ObservedFileName), []byte(`{"schema_version":1,"observations":[],"extra":true}`), 0o600); err != nil {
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
				t.Fatal("DEGRADED recovery did not restart when Ring 5 answered")
			}
			logged := logs.String()
			if !strings.Contains(logged, "was refused:") || !strings.Contains(logged, genesis.Ring5ObservedFileName) {
				t.Fatalf("askForRing5 missed corrupt sidecar in claimed dir after alias retarget; logs=%q", logged)
			}
			if strings.Contains(logged, "Ring 5 was fetched and verified") {
				t.Fatalf("askForRing5 falsely verified Ring 5 against decoy dir instead of claimed dir; logs=%q", logged)
			}
		})

		t.Run("corrupt_sidecar_in_decoy_dir_does_not_poison_clean_claimed_recovery", func(t *testing.T) {
			prev := ring5RetryFirst
			t.Cleanup(func() { ring5RetryFirst = prev })
			ring5RetryFirst = 50 * time.Millisecond

			gate, open, asked := ring5Gate(t)
			realDir, _, _, _ := recordedBy(t, "ClaimedWaitClean", nil)
			home := t.TempDir()
			decoyDir := t.TempDir()
			linkDir := filepath.Join(t.TempDir(), "data-link")
			if err := os.Symlink(realDir, linkDir); err != nil {
				t.Skipf("symlink creation unavailable: %v", err)
			}

			cfg := safebootConfig(
				t,
				home,
				"ClaimedWaitClean",
				filepath.Join(linkDir, "identity.sec"),
				filepath.Join(linkDir, "ledger.jsonl"),
				filepath.Join(linkDir, "aii.db"),
			)
			cfg.Genesis.FirewallURL, cfg.Genesis.FetchAttempts, cfg.Genesis.Ring5RetrySeconds = gate, 1, 1

			logs := logsink.CaptureForTest(t)
			retargeted := retargetAliasAfterClaim(t, linkDir, decoyDir)
			a := New(cfg)
			if err := a.startLive(); err != nil {
				t.Fatalf("degraded startLive failed: %v", err)
			}
			if !*retargeted {
				stopApp(t, a)
				t.Fatal("startupClaimStep did not retarget alias after claimStartup")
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

			if err := os.WriteFile(filepath.Join(decoyDir, genesis.Ring5ObservedFileName), []byte(`{"schema_version":1,"observations":[],"extra":true}`), 0o600); err != nil {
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
				t.Fatal("DEGRADED recovery did not restart when Ring 5 answered")
			}
			logged := logs.String()
			if !strings.Contains(logged, "Ring 5 was fetched and verified") {
				t.Fatalf("askForRing5 failed to verify clean claimed dir after decoy sidecar corruption; logs=%q", logged)
			}
			if strings.Contains(logged, "was refused:") {
				t.Fatalf("askForRing5 read decoy dir sidecar after alias retarget; logs=%q", logged)
			}
		})
	})
}

func TestRing5ObservedDirPreservesEmptyLedgerAndPrefersClaim(t *testing.T) {
	claimedDir := filepath.Join(t.TempDir(), "claimed")
	aliasLedger := filepath.Join(t.TempDir(), "alias", "ledger.jsonl")

	a := &App{identityClaimDir: claimedDir}
	if got := a.ring5ObservedDir(Config{}); got != "" {
		t.Fatalf("empty ledger path with held claim: got %q, want empty", got)
	}
	if got := a.ring5ObservedDir(Config{Identity: IdentityConfig{LedgerPath: "   \t  "}}); got != "" {
		t.Fatalf("whitespace ledger path with held claim: got %q, want empty", got)
	}
	if got := a.ring5ObservedDir(Config{Identity: IdentityConfig{LedgerPath: aliasLedger}}); got != claimedDir {
		t.Fatalf("non-empty ledger path with held claim: got %q, want %q", got, claimedDir)
	}

	unclaimed := &App{}
	if got := unclaimed.ring5ObservedDir(Config{Identity: IdentityConfig{LedgerPath: aliasLedger}}); got != filepath.Dir(aliasLedger) {
		t.Fatalf("non-empty ledger path without claim: got %q, want %q", got, filepath.Dir(aliasLedger))
	}
	if got := unclaimed.ring5ObservedDir(Config{}); got != "" {
		t.Fatalf("empty ledger path without claim: got %q, want empty", got)
	}
}
