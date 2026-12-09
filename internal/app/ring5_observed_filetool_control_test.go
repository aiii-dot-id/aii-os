package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/genesis"
	"github.com/aiii-dot-id/aii-os/internal/genesis/genesistest"
)

func TestRing5ObservedDataAsHomeFileToolControl(t *testing.T) {
	ring5URL := genesistest.Ring5Server(t)

	setupLayout := func(t *testing.T, toolsInData bool) (*Config, string) {
		t.Helper()
		slot := t.TempDir()
		dataDir := filepath.Join(slot, "data")
		if err := os.MkdirAll(dataDir, 0o700); err != nil {
			t.Fatal(err)
		}
		keyPath, ledgerPath, dbPath := birthFixture(t, dataDir, "Ring5SidecarCtl")
		cfg := safebootConfig(t, dataDir, "Ring5SidecarCtl", keyPath, ledgerPath, dbPath)
		_ = os.Remove(filepath.Join(dataDir, "providers.json"))
		cfg.SourcePath = filepath.Join(slot, "config.json")
		cfg.LLM = withTestProvider(t, slot, "test", "https://127.0.0.1:1", "m", "sk-x")
		cfg.Logs.Dir = filepath.Join(slot, "log")
		cfg.Tools.SandboxOff = false
		if toolsInData {
			cfg.Tools.CWD = dataDir
		} else {
			workDir := filepath.Join(slot, "work")
			if err := os.MkdirAll(workDir, 0o700); err != nil {
				t.Fatal(err)
			}
			cfg.Tools.CWD = workDir
		}
		cfg.Genesis.FirewallURL = ring5URL
		cfg.Genesis.FetchAttempts = 1
		return cfg, dataDir
	}

	t.Run("data_as_home_file_tool_cannot_poison_ring5_observed_into_safe", func(t *testing.T) {
		cfg, dataDir := setupLayout(t, true)
		sidecar := filepath.Join(dataDir, genesis.Ring5ObservedFileName)
		keptProbe := filepath.Join(dataDir, "witness-tail.json")

		first := New(cfg)
		if err := first.startLive(); err != nil {
			t.Fatalf("first valid boot failed: %v", err)
		}
		firstReason, firstSafe := first.SafeMode()
		firstLive := first.live.Load()
		if firstSafe || !firstLive {
			stopApp(t, first)
			t.Fatalf("first valid boot did not come up live: safe=%v live=%v reason=%q", firstSafe, firstLive, firstReason)
		}
		if _, err := os.Stat(sidecar); !os.IsNotExist(err) {
			stopApp(t, first)
			t.Fatalf("expected %s absent after clean baseline boot, got err=%v", sidecar, err)
		}

		keptRes, keptErr := first.toolReg.ExecuteModel(context.Background(), "write", map[string]any{
			"file_path": "witness-tail.json",
			"content":   `{"corrupt":`,
		})
		if keptErr != nil {
			stopApp(t, first)
			t.Fatalf("positive-control write returned transport error: %v", keptErr)
		}
		if keptRes.Error == "" {
			stopApp(t, first)
			t.Fatalf("positive-control write to kept witness-tail.json was not refused: output=%q", keptRes.Output)
		}
		if _, err := os.Stat(keptProbe); !os.IsNotExist(err) {
			stopApp(t, first)
			t.Fatalf("positive-control kept file %s exists after refusal: err=%v", keptProbe, err)
		}
		t.Logf("baseline_ok=true kept_probe_refused=true kept_probe_err=%q", keptRes.Error)

		res, err := first.toolReg.ExecuteModel(context.Background(), "write", map[string]any{
			"file_path": genesis.Ring5ObservedFileName,
			"content":   `{"schema_version":1,"observations":[`,
		})
		stopApp(t, first)
		if err != nil {
			t.Fatalf("write tool returned transport error: %v", err)
		}
		_, statErr := os.Stat(sidecar)
		sidecarWritten := statErr == nil
		t.Logf("write_ring5_observed res_error=%q res_output=%q sidecar_written=%v", res.Error, res.Output, sidecarWritten)

		next := New(cfg)
		if err := next.startLive(); err != nil {
			t.Fatalf("next valid boot returned error instead of live or SAFE: %v", err)
		}
		nextReason, nextSafe := next.SafeMode()
		nextTrigger, _, _ := next.safeCause()
		nextLive := next.live.Load()
		stopApp(t, next)
		t.Logf("next_admission live=%v safe=%v trigger=%d mentions_sidecar=%v reason=%q",
			nextLive, nextSafe, nextTrigger, strings.Contains(nextReason, genesis.Ring5ObservedFileName), nextReason)

		if res.Error == "" || sidecarWritten {
			t.Errorf("file tool on data-as-home layout wrote host-trusted %s (res.Error=%q sidecar_written=%v)",
				genesis.Ring5ObservedFileName, res.Error, sidecarWritten)
		}
		if nextSafe || !nextLive {
			t.Errorf("next valid Ring 5 admission entered SAFE after file-tool write (safe=%v live=%v trigger=%d reason=%q)",
				nextSafe, nextLive, nextTrigger, nextReason)
		}
	})

	t.Run("stock_layout_outside_data_refuses_ring5_observed_and_stays_live", func(t *testing.T) {
		cfg, dataDir := setupLayout(t, false)
		sidecar := filepath.Join(dataDir, genesis.Ring5ObservedFileName)

		first := New(cfg)
		if err := first.startLive(); err != nil {
			t.Fatalf("stock first boot failed: %v", err)
		}
		res, err := first.toolReg.ExecuteModel(context.Background(), "write", map[string]any{
			"file_path": sidecar,
			"content":   `{"schema_version":1,"observations":[`,
		})
		stopApp(t, first)
		if err != nil {
			t.Fatalf("stock write transport error: %v", err)
		}
		if res.Error == "" {
			t.Fatalf("stock layout unexpectedly allowed write to %s: output=%q", sidecar, res.Output)
		}
		if _, err := os.Stat(sidecar); !os.IsNotExist(err) {
			t.Fatalf("stock layout created %s despite refusal: err=%v", sidecar, err)
		}

		next := New(cfg)
		if err := next.startLive(); err != nil {
			t.Fatalf("stock next boot failed: %v", err)
		}
		reason, safe := next.SafeMode()
		live := next.live.Load()
		stopApp(t, next)
		if safe || !live {
			t.Fatalf("stock next boot did not stay live: safe=%v live=%v reason=%q", safe, live, reason)
		}
	})
}
