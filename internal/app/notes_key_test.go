package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNotesKeyIsFileOnlyAndRefusedAtTheSettingsDoor(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	cfg := defaultConfig()
	cfg.SourcePath = path
	cfg.Identity.LedgerPath = filepath.Join(t.TempDir(), "identity.ledger")
	cfg.Genesis.AgentMemory = &AgentMemoryConfig{Off: true, Extensions: []string{".md"}}
	if _, err := saveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	a := New(cfg)

	if h := a.buildFirstbootHandler(); h.SetConfig != nil || h.GetConfig != nil {
		t.Fatalf("firstboot handler still exposes SetConfig=%v GetConfig=%v", h.SetConfig != nil, h.GetConfig != nil)
	}
	wantRefusal := "genesis.agent_memory.off is not an operator-settable field (substrate-owned or unknown — rejected)"
	if _, err := a.applyConfigChange(map[string]any{"genesis.agent_memory.off": false}); err == nil || err.Error() != wantRefusal {
		t.Fatalf("settings door before birth returned %v, want %q", err, wantRefusal)
	}
	kept, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if kept.Genesis.AgentMemory == nil || !kept.Genesis.AgentMemory.Off || strings.Join(kept.Genesis.AgentMemory.Extensions, ",") != ".md" {
		t.Fatalf("config.json agent_memory changed after refusal: %+v", kept.Genesis.AgentMemory)
	}

	if err := os.WriteFile(cfg.Identity.LedgerPath, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.applyConfigChange(map[string]any{"genesis.agent_memory.off": false}); err == nil || err.Error() != wantRefusal {
		t.Fatalf("settings door after birth returned %v, want %q", err, wantRefusal)
	}
	kept, err = LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if kept.Genesis.AgentMemory == nil || !kept.Genesis.AgentMemory.Off {
		t.Fatalf("config.json agent_memory changed after post-birth refusal: %+v", kept.Genesis.AgentMemory)
	}
}
