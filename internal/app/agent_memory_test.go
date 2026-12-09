package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/agentmemory"
	"github.com/aiii-dot-id/aii-os/internal/broker"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
)

func bornWith(t *testing.T, am AgentMemoryConfig) (*App, string) {
	t.Helper()
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			fmt.Fprint(w, `{"data":[{"id":"birth-model"}]}`)
		case "/v1/chat/completions":
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"Hello, I am Mira."},"finish_reason":"stop"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(provider.Close)
	a := birthApp(t, providerEntry{
		Name: "Local", APIType: "openai", URL: provider.URL + "/v1",
		APIKey: "stored-birth-key", DefaultModel: "birth-model", Default: true,
	})
	t.Cleanup(func() { stopApp(t, a) })
	a.cfg.Genesis.AgentMemory = &am
	if _, err := a.handleGenesis(t.Context(), &dashboard.GenesisRequest{Provider: "Local", Endpoint: provider.URL + "/v1", Model: "birth-model"}); err != nil {
		t.Fatal(err)
	}
	return a, a.cfg.Tools.CWD
}

func otherAgent(t *testing.T) agentmemory.Store {
	t.Helper()
	dir := t.TempDir()
	for rel, body := range map[string]string{
		"NOTES.md":           "the operator prefers short answers\n",
		"memories/MEMORY.md": "the build host is shared\n",
		"auth.json":          `{"token":"SECRET"}`,
	} {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return agentmemory.Store{Name: "codex", Dir: dir, Take: []string{"NOTES.md", "memories"}}
}

func toolsSay(t *testing.T, a *App) string {
	t.Helper()
	said, err := a.engine.ExecuteAction(t.Context(), "verb", "tools", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	return said
}

func TestThePressReadsNoPlaceTheHostKeeps(t *testing.T) {
	notes := t.TempDir()
	for rel, body := range map[string]string{"note.md": "a note\n", "profile/secret.txt": "the plugin's secret\n"} {
		full := filepath.Join(notes, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	a, home := bornWith(t, AgentMemoryConfig{})
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	a.cfgMu.Lock()
	a.cfg.Plugins.AuthProfiles = map[string]broker.AuthProfile{"p": {SecretFile: filepath.Join(notes, "profile", "secret.txt"), Host: "api.example"}}
	a.cfg.Genesis.AgentMemory = &AgentMemoryConfig{Stores: []agentmemory.Store{
		{Name: "home", Dir: home, Take: []string{"."}},
		{Name: "notes", Dir: notes, Take: []string{"."}},
	}}
	a.cfgMu.Unlock()
	if _, err := a.copyAgentNotesAsked(t.Context()); err != nil {
		t.Fatal(err)
	}
	var got []string
	_ = filepath.WalkDir(filepath.Join(home, "other-agents"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(filepath.Join(home, "other-agents"), p)
			got = append(got, filepath.ToSlash(rel))
		}
		return nil
	})
	if !slices.Equal(got, []string{"MANIFEST.txt", "README.md", "notes/note.md"}) {
		t.Fatalf("copied %v", got)
	}
	index, _ := os.ReadFile(filepath.Join(home, "other-agents", "README.md"))
	for _, say := range []string{"## home\n\nNot looked in: it is a place the host keeps.", "1 in a place the host keeps"} {
		if !strings.Contains(string(index), say) {
			t.Errorf("the index does not say %q:\n%s", say, index)
		}
	}
}

func TestTheCopysSettingsAreReadFromTheFile(t *testing.T) {
	cfg := readConfigFile(t, `{"genesis":{"agent_memory":{"stores":[{"name":"notes","dir":"~/notes","take":["*.md"]}],"extensions":[".md"],"max_file_bytes":10,"max_bytes":20,"max_files":3,"max_entries":40,"max_depth":5,"secret_patterns":["BLUEBIRD"]}}}`)
	am := cfg.Genesis.AgentMemory
	if am == nil || len(am.Stores) != 1 || am.Stores[0].Name != "notes" {
		t.Fatalf("%+v", am)
	}
	if am.Stores[0].Dir != "~/notes" || len(am.Stores[0].Take) != 1 || len(am.Extensions) != 1 || am.MaxFileBytes != 10 || am.MaxBytes != 20 || am.MaxFiles != 3 ||
		am.MaxEntries != 40 || am.MaxDepth != 5 || !slices.Equal(am.SecretPatterns, []string{"BLUEBIRD"}) || am.Off {
		t.Fatalf("%+v", am)
	}
	if !readConfigFile(t, `{"genesis":{"agent_memory":{"off":true}}}`).Genesis.AgentMemory.Off {
		t.Fatal("off was not read")
	}
	for _, key := range []string{"max_file_bytes", "max_bytes", "max_files", "max_entries", "max_depth"} {
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, []byte(`{"genesis":{"agent_memory":{"`+key+`":-1}}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadConfig(path); err == nil || !strings.Contains(err.Error(), "genesis.agent_memory") {
			t.Fatalf("a negative %s was read: %v", key, err)
		}
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"genesis":{"agent_memory":{"secret_patterns":["("]}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadConfig(path); err == nil || !strings.Contains(err.Error(), "genesis.agent_memory.secret_patterns") {
		t.Fatalf("a shape that is not a regular expression was read: %v", err)
	}
	unset := readConfigFile(t, `{}`)
	if unset.Genesis.AgentMemory != nil {
		t.Fatalf("a file that says nothing about the copy read as %+v", unset.Genesis.AgentMemory)
	}
	written, err := json.Marshal(unset)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(written), "agent_memory") {
		t.Fatalf("a configuration that sets nothing about the copy writes the key: %s", written)
	}
}

func TestAReloadSaysWhoReadsTheCopysSetting(t *testing.T) {
	out := reloadLog(t, func(c *Config) { c.Genesis.AgentMemory = &AgentMemoryConfig{Off: true} })
	if strings.Contains(out, "SAVED FOR NEXT BOOT") {
		t.Fatalf("the reload said the copy's setting waits for a boot:\n%s", out)
	}
	if !strings.Contains(out, "genesis.agent_memory changed: Copy notes in Settings → Plugins and permissions reads it when pressed; nothing else reads it, and it waits for no boot") {
		t.Fatalf("the reload did not say what the copy's setting changes:\n%s", out)
	}
}

func TestTheCopyKeepsWhatTheWallKeepsAsTheWallMatchesIt(t *testing.T) {
	dir, home := t.TempDir(), t.TempDir()
	cfg := defaultConfig()
	cfg.SourcePath = filepath.Join(dir, "config.json")
	cfg.Identity = IdentityConfig{KeyPath: filepath.Join(dir, "identity.sec"), LedgerPath: filepath.Join(dir, "ledger.jsonl"), DBPath: filepath.Join(dir, "aii.db")}
	writeTestProviders(t, dir, providerEntry{Name: "Local", APIType: "openai", URL: "http://127.0.0.1:1/v1", DefaultModel: "m", Default: true})
	secret := filepath.Join(t.TempDir(), "Profiles", "secret.txt")
	cfg.Plugins.AuthProfiles = map[string]broker.AuthProfile{"p": {SecretFile: secret, Host: "api.example"}}
	kept, err := agentMemoryKept(*cfg, home)
	if err != nil {
		t.Fatal(err)
	}
	real := realPath(secret)
	other := filepath.Join(filepath.Dir(filepath.Dir(real)), "PROFILES", "SECRET.TXT")
	for _, p := range []string{real, other, filepath.Join(realPath(home), "other-agents", "x.md")} {
		if !kept(p) {
			t.Errorf("%s is a place the host keeps, and the copy would read it", p)
		}
	}
	if kept(filepath.Join(realPath(t.TempDir()), "notes.md")) {
		t.Error("a folder of notes the host does not keep is kept")
	}
}

func TestTheKeptPlacesAreMatchedWithoutResolvingEachName(t *testing.T) {
	a := birthApp(t, providerEntry{Name: "Local", APIType: "openai", URL: "http://127.0.0.1:1/v1", APIKey: "k", DefaultModel: "m", Default: true})
	t.Cleanup(func() { stopApp(t, a) })
	kept, err := agentMemoryKept(*a.cfg, a.cfg.Tools.CWD)
	if err != nil {
		t.Fatal(err)
	}
	store := realPath(t.TempDir())
	name := func(i int) string {
		return filepath.Join(store, "projects", fmt.Sprintf("p%03d", i%100), "memory", fmt.Sprintf("n%05d.md", i))
	}
	for i := 0; i < 500; i++ {
		if kept(name(i)) {
			t.Fatal("a note in a store the host does not keep is kept")
		}
	}
	one := name(0)
	making := testing.AllocsPerRun(10, func() { _, _ = agentMemoryKept(*a.cfg, a.cfg.Tools.CWD) })
	matching := testing.AllocsPerRun(1000, func() { kept(one) })
	if matching*10 >= making {
		t.Fatalf("matching one name took %.0f allocations, making the matcher %.0f: the places are being resolved at each name", matching, making)
	}
	t.Logf("matching one name took %.0f allocations, making the matcher %.0f", matching, making)
}

func TestTheOperatorsPressCopiesTheNotesIntoAnIdentityAlreadyBorn(t *testing.T) {
	a, home := bornWith(t, AgentMemoryConfig{})
	if _, err := os.Lstat(filepath.Join(home, agentmemory.Folder)); !os.IsNotExist(err) {
		t.Fatalf("birth left a folder (err=%v)", err)
	}
	if st := agentNotesState(home); st.Copied {
		t.Fatalf("the card says notes are there that are not: %+v", st)
	}

	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	store := otherAgent(t)
	asTheOperatorSetsIt(t, a, AgentMemoryConfig{Stores: []agentmemory.Store{store}}, "")

	said, err := a.copyAgentNotesAsked(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(said, "When you pressed Copy notes (") || !strings.Contains(said, "), 2 notes that other AI agents kept on this machine were copied into other-agents/ in their home as files they can read with the tools they have (nothing in this release learns from them):") {
		t.Fatalf("the press does not say what it copied: %q", said)
	}

	notices, err := a.store.Notices(t.Context(), 50)
	if err != nil {
		t.Fatal(err)
	}
	noticed := false
	for _, n := range notices.Rows {
		noticed = noticed || (strings.HasPrefix(n.ID, agentNotesPressNotice+"_") && n.Content == said)
	}
	if !noticed {
		t.Fatalf("the operator's notices do not say what the press copied: %+v", notices.Rows)
	}
	if got, err := os.ReadFile(filepath.Join(home, "other-agents", "codex", "memories", "MEMORY.md")); err != nil || string(got) != "the build host is shared\n" {
		t.Fatalf("the note was not copied: %q %v", got, err)
	}
	if _, err := os.Lstat(filepath.Join(home, "other-agents", "codex", "auth.json")); !os.IsNotExist(err) {
		t.Fatalf("the other agent's credential was copied (err=%v)", err)
	}
	index, _ := os.ReadFile(filepath.Join(home, agentmemory.Folder, agentmemory.Index))
	if !strings.Contains(string(index), "when your operator asked for it") || strings.Contains(string(index), "at your birth") {
		t.Fatalf("the index does not say the copy was asked for:\n%s", index)
	}
	if st := agentNotesState(home); !st.Copied || st.Folder != filepath.Join(home, agentmemory.Folder) {
		t.Fatalf("the card's read of the home: %+v", st)
	}
	if said := toolsSay(t, a); !strings.Contains(said, agentmemory.Pointer) {
		t.Fatalf("the discovery organ does not point at the notes:\n%s", said)
	}
	if a.ledger.LastSeq() != 1 {
		t.Fatalf("the press minted: the record holds %d events", a.ledger.LastSeq())
	}

	if err := os.Remove(filepath.Join(home, agentmemory.Folder, agentmemory.Index)); err != nil {
		t.Fatal(err)
	}
	if st := agentNotesState(home); !st.Copied {
		t.Fatalf("the card offers a press the host would refuse: %+v", st)
	}

	a.reload(true)
	var refused *dashboard.AgentNotesRefusal
	if _, err := a.copyAgentNotesAsked(t.Context()); !errors.As(err, &refused) || refused.Code != dashboard.AgentNotesExists {
		t.Fatalf("a second press: %v", err)
	}
	if err := os.RemoveAll(filepath.Join(home, agentmemory.Folder)); err != nil {
		t.Fatal(err)
	}
	asTheOperatorSetsIt(t, a, AgentMemoryConfig{Off: true, Stores: []agentmemory.Store{store}}, "")
	if _, err := a.copyAgentNotesAsked(t.Context()); !errors.As(err, &refused) || refused.Code != dashboard.AgentNotesOff {
		t.Fatalf("a press with the copy off: %v", err)
	}
	asTheOperatorSetsIt(t, a, AgentMemoryConfig{Stores: []agentmemory.Store{store}}, "")
	a.mode.mu.Lock()
	was := a.mode.mode
	a.mode.mode, a.mode.reason = ModeSafe, "a test holds it"
	a.mode.mu.Unlock()
	_, err = a.copyAgentNotesAsked(t.Context())
	a.mode.mu.Lock()
	a.mode.mode, a.mode.reason = was, ""
	a.mode.mu.Unlock()
	if !errors.As(err, &refused) || refused.Code != dashboard.AgentNotesSafe {
		t.Fatalf("a press under SAFE: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(home, agentmemory.Folder)); !os.IsNotExist(err) {
		t.Fatalf("a refused press wrote into the home (err=%v)", err)
	}
}

func TestThePressCopiesIntoTheHomeTheToolsUse(t *testing.T) {
	a, home := bornWith(t, AgentMemoryConfig{})
	edited := t.TempDir()
	asTheOperatorSetsIt(t, a, AgentMemoryConfig{Stores: []agentmemory.Store{otherAgent(t)}}, edited)
	if _, err := a.copyAgentNotesAsked(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, agentmemory.Folder, agentmemory.Index)); err != nil {
		t.Fatalf("the notes are not in the home the tools use: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(edited, agentmemory.Folder)); !os.IsNotExist(err) {
		t.Fatalf("the notes were copied where the edited file says (err=%v)", err)
	}
}

func TestAPressThatWaitedWhileSAFEWasEnteredCopiesNothing(t *testing.T) {
	a, home := bornWith(t, AgentMemoryConfig{})
	asTheOperatorSetsIt(t, a, AgentMemoryConfig{Stores: []agentmemory.Store{otherAgent(t)}}, "")
	a.mode.mu.Lock()
	was := a.mode.mode
	a.mode.mu.Unlock()
	beforeNotesLock = func() {
		a.mode.mu.Lock()
		a.mode.mode, a.mode.reason = ModeSafe, "a test holds it"
		a.mode.mu.Unlock()
	}
	t.Cleanup(func() {
		beforeNotesLock = func() {}
		a.mode.mu.Lock()
		a.mode.mode, a.mode.reason = was, ""
		a.mode.mu.Unlock()
	})
	_, err := a.copyAgentNotesAsked(t.Context())
	var refused *dashboard.AgentNotesRefusal
	if !errors.As(err, &refused) || refused.Code != dashboard.AgentNotesSafe {
		t.Fatalf("a press that waited while SAFE was entered: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(home, agentmemory.Folder)); !os.IsNotExist(err) {
		t.Fatalf("the press wrote into the home under SAFE (err=%v)", err)
	}
}

func TestNoCopyRunsWithoutTheKeptPlaces(t *testing.T) {
	ran := false
	spy := func(_ context.Context, _ []agentmemory.Store, _ string, _ agentmemory.Limits, kept func(string) bool, _ time.Time) (agentmemory.Report, error) {
		ran = true
		if kept == nil {
			t.Error("the copy ran with no place kept")
		}
		return agentmemory.Report{}, nil
	}
	cfg := defaultConfig()
	cfg.Genesis.AgentMemory = &AgentMemoryConfig{Stores: []agentmemory.Store{{Name: "codex", Dir: filepath.Join(t.TempDir(), "absent"), Take: []string{"memories"}}}}
	c := copyAgentNotes(t.Context(), *cfg, t.TempDir(), spy)
	if ran || !c.absent || c.report.Files() != 0 || c.err != nil {
		t.Fatalf("with no store on this machine: ran=%v absent=%v err=%v", ran, c.absent, c.err)
	}
}

func TestWhatWasLeftIsSaidWhenNothingWasCopied(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "memories"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "memories", "MEMORY.md"), []byte("token ghp_"+strings.Repeat("Ab3", 12)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	store := agentmemory.Store{Name: "codex", Dir: dir, Take: []string{"memories"}}
	a, home := bornWith(t, AgentMemoryConfig{Stores: []agentmemory.Store{store}})
	if _, err := os.Lstat(filepath.Join(home, agentmemory.Folder)); !os.IsNotExist(err) {
		t.Fatalf("a copy that copied nothing made a folder (err=%v)", err)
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
	asTheOperatorSetsIt(t, a, AgentMemoryConfig{Stores: []agentmemory.Store{store}}, "")
	said, err := a.copyAgentNotesAsked(t.Context())
	if err != nil || !strings.Contains(said, "no note that other AI agents kept on this machine was copied") || !strings.Contains(said, "codex: 1 holding what looks like a key or a token") || !strings.HasPrefix(said, "When you pressed Copy notes (") {
		t.Fatalf("the press's answer does not say what was left: %q %v", said, err)
	}
}

func asTheOperatorSetsIt(t *testing.T, a *App, am AgentMemoryConfig, cwd string) {
	t.Helper()
	path := a.configSnapshot().SourcePath
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var file map[string]any
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatalf("config.json is not plain JSON: %v", err)
	}
	section := func(name string) map[string]any {
		m, _ := file[name].(map[string]any)
		if m == nil {
			m = map[string]any{}
			file[name] = m
		}
		return m
	}
	var set map[string]any
	if b, err := json.Marshal(am); err != nil || json.Unmarshal(b, &set) != nil {
		t.Fatalf("agent_memory: %v", err)
	}
	section("genesis")["agent_memory"] = set
	if cwd != "" {
		section("tools")["cwd"] = cwd
	}
	out, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".edit", out, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".edit", path); err != nil {
		t.Fatal(err)
	}

	applied := func() bool {
		c := a.configSnapshot()
		got := c.Genesis.AgentMemory
		return got != nil && got.Off == am.Off && reflect.DeepEqual(got.Stores, am.Stores) && (cwd == "" || c.Tools.CWD == cwd)
	}
	for try := 1; ; try++ {
		a.reload(true)
		if applied() {
			return
		}
		if try == 20 {
			c := a.configSnapshot()
			t.Fatalf("20 reloads did not put config.json's genesis.agent_memory (and tools.cwd %q) in force: %+v, cwd %q", cwd, c.Genesis.AgentMemory, c.Tools.CWD)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
