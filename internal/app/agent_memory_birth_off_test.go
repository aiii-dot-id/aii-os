package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/agentmemory"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
)

func TestABirthCopiesNoOtherAgentsNotes(t *testing.T) {
	t.Run("birth_copies_nothing", func(t *testing.T) {
		store := otherAgent(t)
		a, home := bornWith(t, AgentMemoryConfig{Stores: []agentmemory.Store{store}})

		if _, err := os.Lstat(filepath.Join(home, agentmemory.Folder)); !os.IsNotExist(err) {
			t.Fatalf("birth made %s beside a present store (err=%v)", agentmemory.Folder, err)
		}
		notices, err := a.store.Notices(t.Context(), 50)
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range notices.Rows {
			if n.ID == "agent_memory_birth" {
				t.Fatalf("birth left an agent_memory_birth notice: %q", n.Content)
			}
		}
		if said := toolsSay(t, a); strings.Contains(said, agentmemory.Folder) || strings.Contains(said, "Also at your root") {
			t.Fatalf("discovery organ points at notes after birth:\n%s", said)
		}
	})

	t.Run("press_copies_with_files_only_words", func(t *testing.T) {
		store := otherAgent(t)
		a, home := bornWith(t, AgentMemoryConfig{Off: true})
		t.Setenv("HOME", t.TempDir())
		t.Setenv("USERPROFILE", t.TempDir())
		asTheOperatorSetsIt(t, a, AgentMemoryConfig{Stores: []agentmemory.Store{store}}, "")

		said, err := a.copyAgentNotesAsked(t.Context())
		if err != nil {
			t.Fatalf("operator Copy notes failed: %v", err)
		}
		for rel, want := range map[string]string{
			"other-agents/codex/NOTES.md":           "the operator prefers short answers\n",
			"other-agents/codex/memories/MEMORY.md": "the build host is shared\n",
		} {
			if got, err := os.ReadFile(filepath.Join(home, filepath.FromSlash(rel))); err != nil || string(got) != want {
				t.Fatalf("%s: %q, %v", rel, got, err)
			}
		}
		if _, err := os.Lstat(filepath.Join(home, "other-agents", "codex", "auth.json")); !os.IsNotExist(err) {
			t.Fatalf("other agent credential was copied (err=%v)", err)
		}
		if got := toolsSay(t, a); !strings.Contains(got, "Also at your root:\n  "+agentmemory.Pointer) {
			t.Fatalf("discovery organ does not point at copied notes:\n%s", got)
		}
		for _, want := range []string{
			"When you pressed Copy notes (",
			"as files they can read with the tools they have",
			"nothing in this release learns from them",
			"other-agents/MANIFEST.txt",
		} {
			if !strings.Contains(said, want) {
				t.Errorf("Copy notes answer missing %q: %q", want, said)
			}
		}
		if strings.Contains(said, "A birth that should copy nothing") {
			t.Errorf("Copy notes answer still claims a birth copies notes: %q", said)
		}
	})

	t.Run("existing_folder_left_untouched", func(t *testing.T) {
		provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/models" {
				fmt.Fprint(w, `{"data":[{"id":"birth-model"}]}`)
				return
			}
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"Hello, I am Mira."},"finish_reason":"stop"}]}`)
		}))
		defer provider.Close()
		a := birthApp(t, providerEntry{
			Name: "Local", APIType: "openai", URL: provider.URL + "/v1",
			APIKey: "stored-birth-key", DefaultModel: "birth-model", Default: true,
		})
		defer stopApp(t, a)
		a.cfg.Genesis.AgentMemory = &AgentMemoryConfig{Stores: []agentmemory.Store{otherAgent(t)}}
		existingDir := filepath.Join(a.cfg.Tools.CWD, agentmemory.Folder)
		if err := os.MkdirAll(existingDir, 0o700); err != nil {
			t.Fatal(err)
		}
		existingFile := filepath.Join(existingDir, "existing.md")
		if err := os.WriteFile(existingFile, []byte("kept by identity\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := a.handleGenesis(t.Context(), &dashboard.GenesisRequest{Provider: "Local", Endpoint: provider.URL + "/v1", Model: "birth-model"}); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(existingFile)
		if err != nil || string(got) != "kept by identity\n" {
			t.Fatalf("existing file changed: %q %v", got, err)
		}
		entries, err := os.ReadDir(existingDir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1 || entries[0].Name() != "existing.md" {
			t.Fatalf("unexpected entries written into existing %s: %d", agentmemory.Folder, len(entries))
		}
		notices, err := a.store.Notices(t.Context(), 50)
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range notices.Rows {
			if n.ID == "agent_memory_birth" {
				t.Fatalf("birth left an agent_memory_birth notice beside an existing folder: %q", n.Content)
			}
		}
	})

	t.Run("firstboot_config_hooks_removed", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.json")
		raw := `{"genesis":{"agent_memory":{"off":true,"extensions":[".md"]}}}`
		if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		loaded, err := ReadConfig(path)
		if err != nil {
			t.Fatalf("existing config.json with genesis.agent_memory.off failed to load: %v", err)
		}
		if loaded.Genesis.AgentMemory == nil || !loaded.Genesis.AgentMemory.Off || !slices.Equal(loaded.Genesis.AgentMemory.Extensions, []string{".md"}) {
			t.Fatalf("loaded genesis.agent_memory = %+v", loaded.Genesis.AgentMemory)
		}
		cfg := defaultConfig()
		cfg.SourcePath = path
		cfg.Identity.LedgerPath = filepath.Join(t.TempDir(), "identity.ledger")
		a := New(cfg)
		if h := a.buildFirstbootHandler(); h.SetConfig != nil || h.GetConfig != nil {
			t.Fatalf("firstboot handler still exposes SetConfig=%v GetConfig=%v", h.SetConfig != nil, h.GetConfig != nil)
		}
	})

	t.Run("settings_door_refuses_removed_key", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.json")
		raw := `{"genesis":{"agent_memory":{"off":true,"extensions":[".md"]}}}`
		if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		loaded, err := ReadConfig(path)
		if err != nil {
			t.Fatalf("existing config.json with genesis.agent_memory.off failed to load: %v", err)
		}
		if loaded.Genesis.AgentMemory == nil || !loaded.Genesis.AgentMemory.Off || !slices.Equal(loaded.Genesis.AgentMemory.Extensions, []string{".md"}) {
			t.Fatalf("loaded genesis.agent_memory = %+v", loaded.Genesis.AgentMemory)
		}
		cfg := defaultConfig()
		cfg.SourcePath = path
		cfg.Identity.LedgerPath = filepath.Join(t.TempDir(), "identity.ledger")
		cfg.Genesis.AgentMemory = &AgentMemoryConfig{Off: true, Extensions: []string{".md"}}
		if _, err := saveConfig(cfg); err != nil {
			t.Fatal(err)
		}
		a := New(cfg)
		wantRefusal := "genesis.agent_memory.off is not an operator-settable field (substrate-owned or unknown — rejected)"
		if _, err := a.applyConfigChange(map[string]any{"genesis.agent_memory.off": false}); err == nil || err.Error() != wantRefusal {
			t.Fatalf("settings door returned %v, want %q", err, wantRefusal)
		}
	})
}
