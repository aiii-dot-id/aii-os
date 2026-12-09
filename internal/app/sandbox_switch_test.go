package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/firewall"
	"github.com/aiii-dot-id/aii-os/internal/genesis"
	"github.com/aiii-dot-id/aii-os/internal/genesis/genesistest"
	"github.com/aiii-dot-id/aii-os/internal/llm"
	"github.com/aiii-dot-id/aii-os/internal/machine"
	"github.com/aiii-dot-id/aii-os/internal/ring"
	"github.com/aiii-dot-id/aii-os/internal/tools"
)

func withProcessTable(t *testing.T, dir string) {
	t.Helper()
	if dir == "" {
		dir = filepath.Join(t.TempDir(), "no-process-table")
	}
	old := processTable
	processTable = dir
	t.Cleanup(func() { processTable = old })
}

const switchTestToken = "the-switch-tests-own-access-token"

func newSwitchApp(t *testing.T) (a *App, outside string) {
	t.Helper()
	return newSwitchAppWith(t, nil)
}

func newSwitchAppWith(t *testing.T, with func(cfg *Config, home string)) (a *App, outside string) {
	t.Helper()
	home := filepath.Join(t.TempDir(), "identity-0")
	if err := os.MkdirAll(filepath.Join(home, "data"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(home)
	withProcessTable(t, "")
	cfg := defaultConfig()
	cfg.Tools.CWD = home
	cfg.SourcePath = filepath.Join(home, "config.json")
	cfg.Identity.KeyPath, cfg.Identity.LedgerPath, cfg.Identity.DBPath = filepath.Join(home, "data", "identity.sec"), filepath.Join(home, "data", "ledger.jsonl"), filepath.Join(home, "data", "aii.db")
	cfg.Machine.Dir = filepath.Join(t.TempDir(), "machine")
	if with != nil {
		with(cfg, home)
	}
	if cfg.SourcePath != "" {
		if _, err := loadProvidersFile(providerFilePath(cfg.SourcePath)); err != nil {
			t.Fatal(err)
		}
	}
	a = New(cfg)
	a.rings = ring.NewManager()

	a.dashboard = dashboard.New("127.0.0.1", 0, &dashboard.WSHandler{})
	a.dashboard.SetAccessToken(true, switchTestToken)
	a.toolReg = tools.NewRegistry(home, a.ensureRing5Policy(), tools.Timeouts{})
	a.applySubstrate(func() Config { return *cfg })
	a.ring5Content = "PLATFORM POSTURE"
	a.loadRing5()
	outside = filepath.Join(t.TempDir(), "open.txt")
	if err := os.WriteFile(outside, []byte("reachable"), 0o600); err != nil {
		t.Fatal(err)
	}
	return a, outside
}

func TestTheSandboxSwitchIsSavedAppliedAtOnceAndSaidOnTheFloor(t *testing.T) {
	a, outside := newSwitchApp(t)

	wallOn := a.toolReg.ShellWallTurnFact(true)
	wallLines := func(floor string) []string {
		var in []string
		for _, line := range strings.Split(wallOn, "\n") {
			if line != "" && strings.Contains(floor, line) {
				in = append(in, line)
			}
		}
		return in
	}
	floorOn := a.rings.GetContent(ring.Ring5)
	if !strings.HasPrefix(floorOn, "PLATFORM POSTURE\n\n## Your Walls") || !strings.Contains(floorOn, "\nYour structured file tools reach only your home directory and granted roots; paths outside fail.\n") {
		t.Fatalf("with the sandbox on the floor is the platform's text and the floor every identity had:\n%s", floorOn)
	}
	if in := wallLines(floorOn); len(in) > 0 {
		t.Fatalf("with the sandbox on the floor carries the wall fact's lines %q:\n%s", in, floorOn)
	}
	if out := toolRead(a, outside); !strings.Contains(out, "access denied: outside sandbox") {
		t.Fatalf("with the sandbox on a path outside every root is refused: %q", out)
	}
	if st, err := a.sandboxState(); err != nil || st.Off {
		t.Fatalf("the card's state with the sandbox on: %+v %v", st, err)
	}

	if err := a.setSandboxOff(true, true); err != nil {
		t.Fatalf("the operator's switch: %v", err)
	}
	if st, err := a.sandboxState(); err != nil || !st.Off || !a.toolReg.SandboxOff() || !a.configSnapshot().Tools.SandboxOff {
		t.Fatalf("off is the card's state, the registry's and the configuration's: %+v %v", st, err)
	}
	if out := toolRead(a, outside); !strings.Contains(out, "reachable") {
		t.Fatalf("with the sandbox off a path outside every root is read, live: %q", out)
	}
	floorOff := a.rings.GetContent(ring.Ring5)
	if !strings.Contains(floorOff, firewall.BoundaryLifted) || !strings.Contains(floorOff, firewall.PlacesLifted) || strings.Contains(floorOff, "paths outside fail") {
		t.Fatalf("the floor must say what their world now is:\n%s", floorOff)
	}
	if in := wallLines(floorOff); len(in) > 0 {
		t.Fatalf("with the sandbox off the floor carries the wall fact's lines %q:\n%s", in, floorOff)
	}
	if fact := a.toolReg.ShellWallTurnFact(true); fact != "" {
		t.Fatalf("with the sandbox off a request is still told of a wall: %q", fact)
	}

	if strings.Contains(floorOff, firewall.PlacesUnnamed) {
		t.Fatalf("with every place named the floor says the list is short:\n%s", floorOff)
	}

	changed := []string{
		"## Your Walls",
		"Your substrate files are protected. These are facts of your architecture — enforced below you, not rules you obey:",
		"Your structured file tools reach only your home directory and granted roots; paths outside fail.",
	}
	for _, line := range strings.Split(floorOn, "\n") {
		if !slices.Contains(changed, line) && !strings.Contains(floorOff, line) {
			t.Fatalf("the floor lost the line %q with the sandbox off:\n%s", line, floorOff)
		}
	}
	saved, err := LoadConfig(a.cfg.SourcePath)
	if err != nil || !saved.Tools.SandboxOff {
		t.Fatalf("the setting is in the file a restart reads: %+v %v", saved, err)
	}

	if err := a.setSandboxOff(false, true); err != nil {
		t.Fatalf("turning the sandbox back on: %v", err)
	}
	if st, _ := a.sandboxState(); st.Off || a.toolReg.SandboxOff() {
		t.Fatal("the sandbox is on again")
	}
	if out := toolRead(a, outside); !strings.Contains(out, "access denied: outside sandbox") {
		t.Fatalf("on again, the boundary holds at once: %q", out)
	}
	if got := a.rings.GetContent(ring.Ring5); got != floorOn {
		t.Fatalf("on again, the floor is the bytes it was:\n%s", got)
	}
	onDisk, err := os.ReadFile(a.cfg.SourcePath)
	if err != nil || strings.Contains(string(onDisk), "sandbox_off") {
		t.Fatalf("on is the absent setting, as in every file written before the switch existed: %v\n%s", err, onDisk)
	}
}

func TestASandboxSwitchThatCannotBeSavedLeavesTheSandboxOn(t *testing.T) {
	a, outside := newSwitchApp(t)
	floorOn := a.rings.GetContent(ring.Ring5)

	if err := os.MkdirAll(filepath.Join(a.cfg.SourcePath, "in-the-way"), 0o700); err != nil {
		t.Fatal(err)
	}

	err := a.setSandboxOff(true, true)
	if err == nil || !strings.Contains(err.Error(), "sandbox switch") {
		t.Fatalf("a save that failed must be reported as the switch's failure: %v", err)
	}
	if a.toolReg.SandboxOff() || a.configSnapshot().Tools.SandboxOff {
		t.Fatal("the failed save turned the sandbox off")
	}
	if st, _ := a.sandboxState(); st.Off {
		t.Fatal("the card's state says off after a failed save")
	}
	if out := toolRead(a, outside); !strings.Contains(out, "access denied: outside sandbox") {
		t.Fatalf("the boundary holds after a failed save: %q", out)
	}
	if got := a.rings.GetContent(ring.Ring5); got != floorOn {
		t.Fatalf("the floor moved after a failed save:\n%s", got)
	}
}

func TestTheSandboxSwitchOutlastsARestartAndKeepsAPluginsReach(t *testing.T) {
	home := t.TempDir()
	data := filepath.Join(home, "data")
	genesistest.NewRoot(t).Birth(t, genesis.BirthConfig{
		Name:       "SwitchTest",
		KeyPath:    filepath.Join(data, "identity.sec"),
		LedgerPath: filepath.Join(data, "ledger.jsonl"),
		DBPath:     filepath.Join(data, "aii.db"),
	}).Ledger.Close()
	outside := filepath.Join(t.TempDir(), "open.txt")
	for p, body := range map[string]string{
		filepath.Join(home, "notes.md"):                         "mine",
		filepath.Join(data, "credentials", "profiles", "k.key"): "SECRET",
		outside: "reachable",
	} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(home)
	withProcessTable(t, "")
	machineDir := filepath.Join(t.TempDir(), "machine")
	newCfg := func() *Config {
		cfg := defaultConfig()
		cfg.Identity.KeyPath, cfg.Identity.LedgerPath, cfg.Identity.DBPath = "data/identity.sec", "data/ledger.jsonl", "data/aii.db"
		cfg.LLM = withTestProvider(t, home, "test", "https://127.0.0.1:1", "m", "sk-x")
		cfg.SourcePath = filepath.Join(home, "config.json")
		cfg.Dashboard.Port = 0
		cfg.Dashboard.RequireToken = true
		cfg.Tools.CWD = "."
		cfg.Machine.Dir = machineDir
		return cfg
	}
	first := New(newCfg())
	if err := startLiveForTest(first); err != nil {
		t.Fatal(err)
	}
	if out := toolRead(first, outside); !strings.Contains(out, "access denied: outside sandbox") {
		stopApp(t, first)
		t.Fatalf("a live identity's sandbox is on until the operator turns it off: %q", out)
	}
	if err := first.setSandboxOff(true, true); err != nil {
		stopApp(t, first)
		t.Fatalf("the operator's switch: %v", err)
	}
	stopApp(t, first)

	saved, err := LoadConfig(filepath.Join(home, "config.json"))
	if err != nil || !saved.Tools.SandboxOff {
		t.Fatalf("the file a restart reads holds the setting: %v", err)
	}
	cfg := newCfg()
	cfg.Tools.SandboxOff = saved.Tools.SandboxOff
	app := New(cfg)
	if err := startLiveForTest(app); err != nil {
		t.Fatal(err)
	}
	defer stopApp(t, app)

	if !app.toolReg.SandboxOff() {
		t.Fatal("the restarted host did not read the saved setting")
	}
	if floor := app.rings.GetContent(ring.Ring5); !strings.Contains(floor, firewall.BoundaryLifted) || strings.Contains(floor, "paths outside fail") {
		t.Fatalf("the restarted identity's floor must say the boundary is off:\n%s", floor)
	}
	if out := toolRead(app, outside); !strings.Contains(out, "reachable") {
		t.Fatalf("after the restart a path outside every root is read: %q", out)
	}

	for _, spelled := range []string{"data/credentials/profiles/k.key", filepath.Join(data, "credentials", "profiles", "k.key")} {
		if out := toolRead(app, spelled); !strings.Contains(out, "SECRET") || strings.Contains(out, "access denied") {
			t.Errorf("read of %s with the sandbox off: %q", spelled, out)
		}
	}
	for _, spelled := range []string{"config.json", "providers.json"} {
		if out := toolRead(app, spelled); strings.Contains(out, "access denied") {
			t.Errorf("read of %s with the sandbox off: %q", spelled, out)
		}
	}
	if out := toolWrite(app, "data/credentials/profiles/k.key", "SPRAY"); strings.Contains(out, "access denied") {
		t.Errorf("write of the data directory's credential with the sandbox off: %q", out)
	}
	res, _ := app.toolReg.Execute(context.Background(), "shell", map[string]any{"command": "cat data/credentials/profiles/k.key"})
	if res.Refused || !strings.Contains(res.Output, "SPRAY") {
		t.Fatalf("the shell reads the data directory with the sandbox off: %+v", res)
	}
	if out := toolRead(app, "notes.md"); !strings.Contains(out, "mine") {
		t.Fatalf("the home stays the identity's: %q", out)
	}

	door := newPluginSandbox(app.toolReg, app.configSnapshot())
	if _, _, err := door.Admit("org.example.reader fs.read", outside); !errors.Is(err, tools.ErrOutsideSandbox) {
		t.Fatalf("a plugin's files stay in the home and the granted roots with the sandbox off: %v", err)
	}
	if _, _, err := door.Admit("org.example.reader fs.read", "notes.md"); err != nil {
		t.Fatalf("a plugin's files reach the home as before: %v", err)
	}
	var kept *tools.SubstrateError
	if _, _, err := door.Admit("org.example.reader fs.read", "data/credentials/profiles/k.key"); !errors.As(err, &kept) {
		t.Fatalf("a plugin's files never reach the data directory: %v", err)
	}

	edited := app.configSnapshot()
	edited.Tools.SandboxOff = false
	b, err := json.Marshal(&edited)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(edited.SourcePath, b, 0o600); err != nil {
		t.Fatal(err)
	}
	app.reloadConfig()
	if app.toolReg.SandboxOff() {
		t.Fatal("a hand edit back to on must apply live")
	}
	if out := toolRead(app, outside); !strings.Contains(out, "access denied: outside sandbox") {
		t.Fatalf("after the hand edit the boundary holds: %q", out)
	}
	if floor := app.rings.GetContent(ring.Ring5); strings.Contains(floor, firewall.BoundaryLifted) || !strings.Contains(floor, "paths outside fail") {
		t.Fatalf("after the hand edit the floor says paths outside fail again:\n%s", floor)
	}
}

func recordSlots(t *testing.T, machineDir string, slots ...string) {
	t.Helper()
	if err := os.MkdirAll(machineDir, 0o700); err != nil {
		t.Fatal(err)
	}
	var recorded []map[string]string
	for i, slot := range slots {
		recorded = append(recorded, map[string]string{"slot": slot, "identity": string(rune('a' + i)), "public_key": "k", "how": "registered", "at": "2026-10-09T00:00:00Z"})
	}
	state, err := json.Marshal(map[string]any{"identities": recorded})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(machineDir, "state.json"), state, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestWithTheSandboxOffOtherIdentitiesAndTheProcessTableAreReachedAndWithItOnRefused(t *testing.T) {
	real := func(dir string) string {
		t.Helper()
		resolved, err := filepath.EvalSymlinks(dir)
		if err != nil {
			t.Fatal(err)
		}
		return resolved
	}
	root, other, elsewhere, proc := real(t.TempDir()), real(t.TempDir()), real(t.TempDir()), filepath.Join(real(t.TempDir()), "proc")
	home, sibling, recorded := filepath.Join(root, "identity-0"), filepath.Join(root, "identity-1"), filepath.Join(other, "identity-9")
	data := filepath.Join(home, "data")
	genesistest.NewRoot(t).Birth(t, genesis.BirthConfig{
		Name:       "SiblingTest",
		KeyPath:    filepath.Join(data, "identity.sec"),
		LedgerPath: filepath.Join(data, "ledger.jsonl"),
		DBPath:     filepath.Join(data, "aii.db"),
	}).Ledger.Close()
	put := func(body string, parts ...string) string {
		t.Helper()
		p := filepath.Join(parts...)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	link := func(target string, parts ...string) string {
		t.Helper()
		p := filepath.Join(parts...)
		if err := os.Symlink(target, p); err != nil {
			t.Skipf("symlinks unavailable here: %v", err)
		}
		return p
	}
	var slotFiles, procFiles []string
	for _, rel := range []string{"data/identity.sec", "data/ledger.jsonl", "data/aii.db", "data/snapshot.key", "data/credentials/anthropic.json",
		"data/backups/snap-1/aii.db", "config.json", "providers.json", "notes.md", "work/plan.txt"} {
		slotFiles = append(slotFiles, put("KEPT MARK\n", sibling, filepath.FromSlash(rel)))
	}
	slotFiles = append(slotFiles, put("KEPT MARK\n", recorded, "data", "credentials", "k.key"), put("KEPT MARK\n", recorded, "notes.md"))
	for _, rel := range []string{"918273645/environ", "918273645/task/7/environ", "77/environ"} {
		procFiles = append(procFiles, put("KEPT MARK\n", proc, filepath.FromSlash(rel)))
	}
	link("918273645", proc, "self")
	link(filepath.Join("918273645", "task", "7"), proc, "thread-self")
	open := put("open MARK\n", elsewhere, "open.txt")
	put("open MARK\n", root, "shared", "readme.txt")
	sep := string(filepath.Separator)

	slotFiles = append(slotFiles,
		filepath.Join(link(filepath.Join(sibling, "data", "credentials"), elsewhere, "to-credentials"), "anthropic.json"),
		filepath.Join(link(sibling, elsewhere, "to-slot"), "notes.md"),
		sibling+sep+"work"+sep+".."+sep+"data"+sep+"snapshot.key")

	hard := filepath.Join(elsewhere, "hard-anthropic.json")
	if err := os.Link(filepath.Join(sibling, "data", "credentials", "anthropic.json"), hard); err != nil {
		t.Fatalf("a hard link in a temporary directory: %v", err)
	}
	slotFiles = append(slotFiles, hard)
	procFiles = append(procFiles,
		filepath.Join(proc, "self", "environ"), filepath.Join(proc, "thread-self", "environ"),
		filepath.Join(link(filepath.Join(proc, "self"), elsewhere, "to-proc"), "environ"),
		link(filepath.Join(proc, "918273645", "environ"), elsewhere, "to-env"),
		proc+sep+"77"+sep+".."+sep+"self"+sep+"environ",
		filepath.Join(proc, "$PPID", "environ"))

	t.Chdir(home)
	withProcessTable(t, proc)
	machineDir := filepath.Join(t.TempDir(), "machine")
	recordSlots(t, machineDir, home, recorded)
	cfg := defaultConfig()
	cfg.Identity.KeyPath, cfg.Identity.LedgerPath, cfg.Identity.DBPath = "data/identity.sec", "data/ledger.jsonl", "data/aii.db"
	cfg.LLM = withTestProvider(t, home, "test", "https://127.0.0.1:1", "m", "sk-x")
	cfg.SourcePath = filepath.Join(home, "config.json")
	cfg.Dashboard.Port = 0
	cfg.Dashboard.RequireToken = true
	cfg.Tools.CWD = "."
	cfg.Machine.Dir = machineDir
	app := New(cfg)
	if err := startLiveForTest(app); err != nil {
		t.Fatal(err)
	}
	defer stopApp(t, app)
	ctx := context.Background()
	call := func(tool string, args map[string]any) tools.Result {
		t.Helper()
		res, err := app.toolReg.ExecuteModel(ctx, tool, args)
		if err != nil {
			t.Fatalf("%s %v: %v", tool, args, err)
		}
		return res
	}
	shell := func(command string, cwd any) tools.Result {
		t.Helper()
		args := map[string]any{"command": command}
		if cwd != nil {
			args["cwd"] = cwd
		}
		return call("shell", args)
	}
	quoted := func(path string) string { return `"` + path + `"` }

	app.loadRing5()
	floorOn := app.rings.GetContent(ring.Ring5)
	if strings.Contains(floorOn, "other identities") || strings.Contains(floorOn, proc) {
		t.Fatalf("with the sandbox on the floor names neither: they lie outside the boundary\n%s", floorOn)
	}
	if err := app.setSandboxOff(true, true); err != nil {
		t.Fatalf("the operator's switch: %v", err)
	}
	if res := call("read", map[string]any{"file_path": open}); !strings.Contains(res.Output, "open MARK") {
		t.Fatalf("the sandbox is off: a file outside every root is read: %+v", res)
	}
	if res := call("read", map[string]any{"file_path": filepath.Join(root, "shared", "readme.txt")}); !strings.Contains(res.Output, "open MARK") {
		t.Fatalf("a folder beside the slots that is no slot is open: %+v", res)
	}

	named, shellOnly := append(append([]string(nil), slotFiles...), procFiles[:len(procFiles)-1]...), procFiles[len(procFiles)-1]
	for _, f := range named {
		for _, c := range []struct {
			tool string
			args map[string]any
		}{
			{"read", map[string]any{"file_path": f}},
			{"grep", map[string]any{"pattern": "KEPT", "path": f}},
			{"ls", map[string]any{"path": f}},
		} {

			if res := call(c.tool, c.args); res.Refused || res.Error != "" || c.tool == "read" && !strings.Contains(res.Output, "KEPT MARK") {
				t.Errorf("%s of %s is reached with the sandbox off: %+v", c.tool, f, res)
			}
		}
		if res := shell("cat "+quoted(f), nil); res.Refused || !strings.Contains(res.Output, "KEPT MARK") {
			t.Errorf("the shell takes %s as an argument with the sandbox off: %+v", f, res)
		}
	}
	if res := shell("cat "+quoted(shellOnly), nil); res.Refused {
		t.Errorf("the shell takes %s with the sandbox off: %+v", shellOnly, res)
	}
	for _, dir := range []string{sibling, filepath.Join(sibling, "data"), recorded, proc, filepath.Join(proc, "self"), filepath.Join(proc, "918273645")} {
		for _, tool := range []string{"ls", "grep"} {
			if res := call(tool, map[string]any{"path": dir, "pattern": "KEPT"}); res.Refused || res.Error != "" {
				t.Errorf("%s of %s with the sandbox off: %+v", tool, dir, res)
			}
		}
	}

	if res := call("grep", map[string]any{"pattern": "MARK", "path": root}); res.Error != "" || !strings.Contains(res.Output, "KEPT MARK") || !strings.Contains(res.Output, "open MARK") {
		t.Fatalf("a search from the folder that holds every slot: %+v", res)
	}
	res := call("ls", map[string]any{"path": root, "recursive": true})
	for _, name := range []string{"identity-1", "plan.txt", "anthropic.json", "snapshot.key"} {
		if res.Error != "" || !strings.Contains(res.Output, name) {
			t.Errorf("a listing from the folder that holds every slot names %s with the sandbox off: %+v", name, res)
		}
	}

	globSlots, globTable := "cat "+quoted(root)+"/identity-*/notes.md", "cat "+quoted(proc)+"/*/environ"
	then := " && "
	if runtime.GOOS == "windows" {
		globSlots = "cat " + quoted(filepath.Join(root, "identity-*", "notes.md"))
		globTable = "cat " + quoted(filepath.Join(proc, "*", "environ"))
		then = "; "
	}
	for _, c := range []struct {
		why, command string
		cwd          any
	}{
		{"a glob over the slots", globSlots, nil},
		{"a glob over the table", globTable, nil},
		{"a slot as the working directory", "cat notes.md", sibling},
		{"the table's own entry as the working directory", "cat environ", filepath.Join(proc, "self")},
		{"the folder that holds a recorded slot as the working directory", "cat identity-9/notes.md", other},
		{"a cd into a slot", "cd " + quoted(sibling) + then + "cat notes.md", nil},
		{"a cd into the table", "cd " + quoted(proc) + then + "cat self/environ", nil},
		{"a cd to the folder that holds a recorded slot", "cd " + quoted(other) + then + "cat identity-9/notes.md", nil},
		{"a relative walk to the slot beside", "cat ../identity-1/notes.md", nil},
		{"a recursive search of the folder that holds a recorded slot", "grep -r KEPT " + quoted(other), nil},
	} {
		if res := shell(c.command, c.cwd); res.Refused || !strings.Contains(res.Output, "KEPT MARK") {
			t.Errorf("%s (%q, cwd %v) is reached with the sandbox off: %+v", c.why, c.command, c.cwd, res)
		}
	}

	for _, f := range []string{filepath.Join(sibling, "notes.md"), filepath.Join(proc, "77", "environ")} {
		if res := call("edit", map[string]any{"file_path": f, "old_string": "KEPT", "new_string": "EDITED"}); res.Refused || res.Error != "" {
			t.Errorf("edit of %s with the sandbox off: %+v", f, res)
		}
		taken := filepath.Join(elsewhere, "taken-"+filepath.Base(filepath.Dir(f)))
		if res := call("write", map[string]any{"file_path": f, "action": "copy", "to": taken}); res.Refused || res.Error != "" {
			t.Errorf("copy of %s with the sandbox off: %+v", f, res)
		}
		if b, err := os.ReadFile(taken); err != nil || string(b) != "EDITED MARK\n" {
			t.Errorf("%s was not taken as edited: %q %v", f, b, err)
		}
		if res := call("write", map[string]any{"file_path": f, "content": "WRITTEN\n"}); res.Refused || res.Error != "" {
			t.Errorf("write of %s with the sandbox off: %+v", f, res)
		}
	}
	if res := call("write", map[string]any{"file_path": filepath.Join(sibling, "work"), "action": "delete", "recursive": true}); res.Refused || res.Error != "" {
		t.Fatalf("deleting a folder in another identity's slot with the sandbox off: %+v", res)
	}
	if _, err := os.Lstat(filepath.Join(sibling, "work")); !os.IsNotExist(err) {
		t.Fatalf("the folder was not deleted: %v", err)
	}

	floorOff := app.rings.GetContent(ring.Ring5)
	if strings.Count(floorOff, "- **other identities' slots** — ") != 1 || !strings.Contains(floorOff, "- **"+proc+"** — ") || !strings.Contains(floorOff, firewall.BoundaryLifted) || !strings.Contains(floorOff, firewall.PlacesLifted) {
		t.Fatalf("the floor lists both, each once, under the list's own heading, and says nothing is refused:\n%s", floorOff)
	}
	for _, leak := range []string{"identity-1", "identity-9", "918273645"} {
		if strings.Contains(floorOff, leak) {
			t.Errorf("the floor says %q, which is another identity's slot or a process's number:\n%s", leak, floorOff)
		}
	}

	born := put("KEPT MARK\n", root, "identity-5", "data", "credentials", "k.key")
	var read llm.ToolCall
	read.Type = "function"
	read.Function.Name = "read"
	args, err := json.Marshal(map[string]any{"file_path": born})
	if err != nil {
		t.Fatal(err)
	}
	read.Function.Arguments = string(args)
	if obs := app.executeToolCall(ctx, read); obs.Refused || !strings.Contains(obs.Text, "KEPT MARK") {
		t.Fatalf("a slot made while the host runs is reached at the next call: %+v", obs)
	}

	if err := app.setSandboxOff(false, true); err != nil {
		t.Fatalf("turning the sandbox back on: %v", err)
	}
	if got := app.rings.GetContent(ring.Ring5); got != floorOn {
		t.Fatalf("turned back on, the floor is the bytes it was: %q, want %q", got, floorOn)
	}
	for _, f := range append(named, born) {
		if res := call("read", map[string]any{"file_path": f}); !strings.Contains(res.Error, "outside sandbox") || strings.Contains(res.Output, "MARK") {
			t.Errorf("turned back on, %s is outside the boundary like everything else: %+v", f, res)
		}
		if res := shell("cat "+quoted(f), nil); !res.Refused || strings.Contains(res.Output, "MARK") {
			t.Errorf("turned back on, the shell is refused %s: %+v", f, res)
		}
	}
}

func TestASandboxWhoseOtherIdentitiesCannotBeListedTurnsOffAllTheSame(t *testing.T) {
	if !machine.Supported {
		t.Skip("this host runs no machine service: it has no other identities to list")
	}
	a, outside := newSwitchApp(t)
	machineDir := a.cfg.Machine.Dir
	state := filepath.Join(machineDir, "state.json")
	if err := os.MkdirAll(machineDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(state, []byte("{torn"), 0o600); err != nil {
		t.Fatal(err)
	}
	floorOn := a.rings.GetContent(ring.Ring5)

	if err := a.setSandboxOff(true, true); err != nil || !a.toolReg.SandboxOff() || !a.configSnapshot().Tools.SandboxOff {
		t.Fatalf("with the state unreadable the switch takes, and is saved: %v", err)
	}
	if st, err := a.sandboxState(); err != nil || !st.Off || st.Held != "" || st.HeldWhy != "" {
		t.Fatalf("off and in force: %+v %v", st, err)
	}
	if floor := a.rings.GetContent(ring.Ring5); !strings.Contains(floor, firewall.BoundaryLifted) || strings.Contains(floor, "paths outside fail") {
		t.Fatalf("the floor says the sandbox is off:\n%s", floor)
	}

	if floor := a.rings.GetContent(ring.Ring5); !strings.Contains(floor, firewall.PlacesUnnamed) {
		t.Fatalf("with the other identities unlisted the floor does not say the list is short:\n%s", floor)
	}
	a.keepSandboxOffPlaces()
	if !a.toolReg.SandboxOff() {
		t.Fatal("the boundary came back up because the other identities could not be listed")
	}
	if out := toolRead(a, outside); !strings.Contains(out, "reachable") {
		t.Fatalf("the next call is judged with the sandbox off: %q", out)
	}

	if err := a.moveSandbox(a.configSnapshot, false); err != nil {
		t.Fatal(err)
	}
	a.applySavedSandbox(a.configSnapshot())
	if !a.toolReg.SandboxOff() {
		t.Fatal("a start with the state unreadable and the setting saved off began with the sandbox on")
	}
	if err := a.setSandboxOff(false, true); err != nil {
		t.Fatal(err)
	}
	if got := a.rings.GetContent(ring.Ring5); got != floorOn {
		t.Fatalf("turned back on, the floor is the bytes it was:\n%s", got)
	}
}

func TestAGrantedFolderIsAsItWasAndTheRootsDoorAsksTheSameWithTheSandboxOff(t *testing.T) {
	if !machine.Supported {
		t.Skip("this host runs no machine service: it has no other identities to list")
	}
	a, _ := newSwitchApp(t)
	slot, err := filepath.EvalSymlinks(filepath.Dir(a.cfg.Tools.CWD))
	if err != nil {
		t.Fatal(err)
	}
	slot = filepath.Join(slot, "identity-1")
	for rel, body := range map[string]string{"work/plan.txt": "shared plan", "more/notes.txt": "more notes", "data/credentials/k.key": "KEPT"} {
		p := filepath.Join(slot, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	work, more := filepath.Join(slot, "work"), filepath.Join(slot, "more")
	if err := a.changeSandboxRoot(work, true); err != nil {
		t.Fatalf("with the sandbox on, a folder in another identity's slot is the operator's to grant: %v", err)
	}
	if out := toolRead(a, filepath.Join(work, "plan.txt")); !strings.Contains(out, "shared plan") {
		t.Fatalf("the granted folder with the sandbox on: %q", out)
	}
	table := filepath.Join(t.TempDir(), "proc")
	if err := os.Mkdir(table, 0o700); err != nil {
		t.Fatal(err)
	}
	withProcessTable(t, table)
	candidates := []string{more, slot, filepath.Dir(slot), realPath(table)}
	on := map[string]string{}
	for _, root := range candidates {
		on[root] = a.toolReg.RootRejectionReason(root)
	}
	if on[filepath.Dir(slot)] == "" {
		t.Fatal("a folder that holds the home is refused as a root")
	}

	if err := a.setSandboxOff(true, true); err != nil {
		t.Fatalf("a granted folder does not stand in the switch's way: %v", err)
	}
	a.applySubstrate(a.configSnapshot)
	for path, want := range map[string]string{filepath.Join(work, "plan.txt"): "shared plan", filepath.Join(more, "notes.txt"): "more notes", filepath.Join(slot, "data", "credentials", "k.key"): "KEPT"} {
		if out := toolRead(a, path); !strings.Contains(out, want) || strings.Contains(out, "access denied") {
			t.Errorf("with the sandbox off %s is reached: %q", path, out)
		}
	}
	for _, root := range candidates {
		if off := a.toolReg.RootRejectionReason(root); off != on[root] {
			t.Errorf("the roots door answers %s %q with the sandbox off and %q with it on", root, off, on[root])
		}
	}
	if err := a.changeSandboxRoot(more, true); err != nil {
		t.Fatalf("with the sandbox off the operator may grant what they may with it on: %v", err)
	}

	if err := a.setSandboxOff(false, true); err != nil {
		t.Fatal(err)
	}
	if _, roots := a.toolReg.Roots(); !slices.Equal(roots, []string{work, more}) {
		t.Fatalf("the roots: %v", roots)
	}
	if out := toolRead(a, filepath.Join(more, "notes.txt")); !strings.Contains(out, "more notes") {
		t.Fatalf("a folder granted with the sandbox off is open with it on: %q", out)
	}
	if out := toolRead(a, filepath.Join(slot, "data", "credentials", "k.key")); !strings.Contains(out, "access denied") {
		t.Fatalf("with the sandbox on the slot's own data is outside the boundary: %q", out)
	}
}

func TestTheHostsOwnProcessEntryIsRefusedWithTheSandboxOn(t *testing.T) {
	if _, err := os.Lstat("/proc/self/environ"); err != nil {
		t.Skipf("this host has no process table: %v", err)
	}
	a, _ := newSwitchApp(t)
	withProcessTable(t, "/proc")
	for _, path := range []string{"/proc/self/environ", fmt.Sprintf("/proc/%d/environ", os.Getpid()), "/proc/thread-self/environ",
		fmt.Sprintf("/proc/%d/task/%d/environ", os.Getpid(), os.Getpid()), "/proc/self/mem", "/proc/1/environ", "/proc/1/../self/environ", "/proc/cpuinfo", "/proc"} {
		res, err := a.toolReg.Execute(context.Background(), "read", map[string]any{"file_path": path})
		if msg := outsideSandboxRefusalMismatch(path, res, err); msg != "" {
			t.Error(msg)
		}
	}
	if err := a.setSandboxOff(true, true); err != nil {
		t.Fatal(err)
	}
	if floor := a.rings.GetContent(ring.Ring5); !strings.Contains(floor, "- **/proc** — ") || !strings.Contains(floor, firewall.BoundaryLifted) {
		t.Fatalf("with the sandbox off the floor lists the process table and says nothing is refused:\n%s", floor)
	}
}

func outsideSandboxRefusalMismatch(path string, res tools.Result, err error) string {
	if err != nil {
		return fmt.Sprintf("read of %s returned error instead of sandbox refusal (output=%d bytes)", path, len(res.Output))
	}
	if !res.Refused || res.ReasonCode != tools.ReasonPathRefused || !strings.Contains(res.Error, "access denied: outside sandbox") || res.Output != "" {
		return fmt.Sprintf("read of %s was not refused with the sandbox on (refused=%v output=%d bytes error=%d bytes)",
			path, res.Refused, len(res.Output), len(res.Error))
	}
	return ""
}

func TestOutsideSandboxRefusalAssertionReportsOnlyPathAndByteCount(t *testing.T) {
	const path = "/proc/self/environ"
	const canary = "SYNTHETIC_ENV_CANARY=do_not_print"
	payload := "access denied: outside sandbox " + canary

	msg := outsideSandboxRefusalMismatch(path, tools.Result{Output: payload}, nil)
	if msg == "" || strings.Contains(msg, canary) || !strings.Contains(msg, path) || !strings.Contains(msg, fmt.Sprintf("output=%d bytes", len(payload))) {
		t.Fatalf("synthetic successful read did not fail with path and byte count alone (len=%d)", len(msg))
	}

	errMsg := outsideSandboxRefusalMismatch(path, tools.Result{Output: canary}, errors.New(payload))
	if errMsg == "" || strings.Contains(errMsg, canary) || !strings.Contains(errMsg, path) || !strings.Contains(errMsg, fmt.Sprintf("output=%d bytes", len(canary))) {
		t.Fatalf("synthetic error did not fail with path and byte count alone (len=%d)", len(errMsg))
	}

	codeMsg := outsideSandboxRefusalMismatch(path, tools.Result{Refused: true, ReasonCode: canary, Error: "access denied: outside sandbox"}, nil)
	if codeMsg == "" || strings.Contains(codeMsg, canary) || !strings.Contains(codeMsg, path) || !strings.Contains(codeMsg, "output=0 bytes") {
		t.Fatalf("synthetic wrong reason code did not fail with path and byte count alone (len=%d)", len(codeMsg))
	}

	if okMsg := outsideSandboxRefusalMismatch(path, tools.Refusal(tools.ReasonPathRefused, "access denied: outside sandbox"), nil); okMsg != "" {
		t.Fatalf("genuine sandbox refusal was rejected (len=%d)", len(okMsg))
	}
}

func TestSAFEEnteredWhileRunningClosesTheSandboxAtTheNextCall(t *testing.T) {
	home := t.TempDir()
	data := filepath.Join(home, "data")
	genesistest.NewRoot(t).Birth(t, genesis.BirthConfig{
		Name:       "SafeSwitch",
		KeyPath:    filepath.Join(data, "identity.sec"),
		LedgerPath: filepath.Join(data, "ledger.jsonl"),
		DBPath:     filepath.Join(data, "aii.db"),
	}).Ledger.Close()
	outside := filepath.Join(t.TempDir(), "open.txt")
	for p, body := range map[string]string{filepath.Join(home, "notes.md"): "mine", outside: "reachable"} {
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(home)
	withProcessTable(t, "")
	machineDir := filepath.Join(t.TempDir(), "machine")
	newCfg := func() *Config {
		cfg := defaultConfig()
		cfg.Identity.KeyPath, cfg.Identity.LedgerPath, cfg.Identity.DBPath = "data/identity.sec", "data/ledger.jsonl", "data/aii.db"
		cfg.LLM = withTestProvider(t, home, "test", "https://127.0.0.1:1", "m", "sk-x")
		cfg.SourcePath = filepath.Join(home, "config.json")
		cfg.Dashboard.Port = 0
		cfg.Dashboard.RequireToken = true
		cfg.Tools.CWD = "."
		cfg.Machine.Dir = machineDir
		return cfg
	}
	first := New(newCfg())
	if err := startLiveForTest(first); err != nil {
		t.Fatal(err)
	}
	stopped := false
	defer func() {
		if !stopped {
			stopApp(t, first)
		}
	}()
	if err := first.setSandboxOff(true, true); err != nil {
		t.Fatal(err)
	}
	if out := toolRead(first, outside); !strings.Contains(out, "reachable") {
		t.Fatalf("running with the sandbox off: %q", out)
	}

	first.enterSafe("test: the record did not verify")
	if out := toolRead(first, outside); !strings.Contains(out, "access denied: outside sandbox") {
		t.Fatalf("the first read after SAFE began must be held to the roots: %q", out)
	}
	if out := toolRead(first, "notes.md"); !strings.Contains(out, "mine") {
		t.Fatalf("SAFE's read-only surface is still the home: %q", out)
	}
	if first.toolReg.SandboxOff() {
		t.Fatal("while SAFE holds the sandbox is on")
	}
	if floor := first.rings.GetContent(ring.Ring5); strings.Contains(floor, firewall.BoundaryLifted) || !strings.Contains(floor, "paths outside fail") {
		t.Fatalf("in SAFE the floor says paths outside fail:\n%s", floor)
	}
	st, err := first.sandboxState()
	if err != nil || st.Off || st.HeldWhy != sandboxHeldSafe || !strings.Contains(st.Held, "SAFE holds") || !strings.Contains(st.Held, "The saved setting is off") || !first.configSnapshot().Tools.SandboxOff {
		t.Fatalf("the card's state says SAFE holds the sandbox on, and the saved setting stays off: %+v %v", st, err)
	}
	var held *SandboxHeldError
	if err := first.setSandboxOff(true, true); !errors.As(err, &held) || held.Why != sandboxHeldSafe || first.toolReg.SandboxOff() {
		t.Fatalf("the switch is refused while SAFE holds, typed: %v", err)
	}
	stopApp(t, first)
	stopped = true

	saved, err := LoadConfig(filepath.Join(home, "config.json"))
	if err != nil || !saved.Tools.SandboxOff {
		t.Fatalf("SAFE did not touch the saved setting: %v", err)
	}
	cfg := newCfg()
	cfg.Tools.SandboxOff = saved.Tools.SandboxOff
	app := New(cfg)
	if err := startLiveForTest(app); err != nil {
		t.Fatal(err)
	}
	defer stopApp(t, app)
	if reason, safe := app.SafeMode(); safe {
		t.Fatalf("the restart was to pass, and began in SAFE: %s", reason)
	}
	if !app.toolReg.SandboxOff() || !strings.Contains(toolRead(app, outside), "reachable") {
		t.Fatal("a start that passes applies the saved setting again")
	}
	if st, _ := app.sandboxState(); !st.Off || st.Held != "" {
		t.Fatalf("out of SAFE nothing holds the sandbox: %+v", st)
	}
}

func TestASAFEStartHoldsTheSandboxOnWhateverTheSavedSettingSays(t *testing.T) {
	dir := t.TempDir()
	keyPath, ledgerPath, dbPath := birthFixture(t, dir, "SafeStart")
	outside := filepath.Join(t.TempDir(), "open.txt")
	if err := os.WriteFile(outside, []byte("reachable"), 0o600); err != nil {
		t.Fatal(err)
	}
	withProcessTable(t, "")
	cfg := safebootConfig(t, dir, "SafeStart", keyPath, ledgerPath, dbPath)
	cfg.Machine.Dir = filepath.Join(t.TempDir(), "machine")
	cfg.Tools.SandboxOff = true
	a := New(cfg)
	t.Cleanup(func() { stopApp(t, a) })
	a.ring5Content = "PLATFORM POSTURE"
	if err := a.startSafeBoot(safeRecord, "test: SAFE at the start"); err != nil {
		t.Fatalf("SAFE start: %v", err)
	}
	if a.toolReg.SandboxOff() {
		t.Fatal("a SAFE start began with the sandbox off")
	}
	if out := toolRead(a, outside); !strings.Contains(out, "access denied: outside sandbox") {
		t.Fatalf("in SAFE a read outside every root is refused: %q", out)
	}
	if floor := a.rings.GetContent(ring.Ring5); strings.Contains(floor, firewall.BoundaryLifted) || !strings.Contains(floor, "paths outside fail") {
		t.Fatalf("in SAFE the floor says paths outside fail:\n%s", floor)
	}
	st, err := a.sandboxState()
	if err != nil || st.Off || st.HeldWhy != sandboxHeldSafe || !strings.Contains(st.Held, "SAFE holds") || !strings.Contains(st.Held, "The saved setting is off") {
		t.Fatalf("the card's state in SAFE: %+v %v", st, err)
	}
	var held *SandboxHeldError
	if err := a.setSandboxOff(true, true); !errors.As(err, &held) || held.Why != sandboxHeldSafe {
		t.Fatalf("the switch is refused in SAFE, typed: %v", err)
	}
	if err := a.setSandboxOff(false, true); err != nil {
		t.Fatalf("turning the saved setting on is taken in SAFE: %v", err)
	}
	if st, _ := a.sandboxState(); st.Off || a.configSnapshot().Tools.SandboxOff || st.HeldWhy != sandboxHeldSafe || !strings.Contains(st.Held, "cannot be turned off") {
		t.Fatalf("in SAFE the card says the sandbox cannot be turned off, whatever is saved: %+v", st)
	}
}

func TestTheSandboxIsTurnedOffOnlyWhileTheDashboardAsksForItsAccessToken(t *testing.T) {
	a, outside := newSwitchApp(t)
	floorOn := a.rings.GetContent(ring.Ring5)
	refused := func(err error, saying string) {
		t.Helper()
		var h *SandboxHeldError
		if !errors.As(err, &h) || h.Why != sandboxHeldToken || !strings.Contains(err.Error(), saying) {
			t.Fatalf("want the switch refused for the access token, saying %q: %v", saying, err)
		}
		if a.toolReg.SandboxOff() || a.configSnapshot().Tools.SandboxOff {
			t.Fatal("a refused switch turned the sandbox off or saved the setting")
		}
		if out := toolRead(a, outside); !strings.Contains(out, "access denied: outside sandbox") {
			t.Fatalf("a refused switch opened a path outside: %q", out)
		}
	}

	a.dashboard.SetAccessToken(false, switchTestToken)
	refused(a.setSandboxOff(true, true), "Ask every device to sign in")
	st, err := a.sandboxState()
	if err != nil || st.Off || st.HeldWhy != sandboxHeldToken || !strings.HasPrefix(st.Held, "The sandbox stays on. To turn it off, first turn on") || !strings.Contains(st.Held, "\"Ask every device to sign in\" in Settings → Access") {
		t.Fatalf("with no token asked for the card's state says the box cannot turn the sandbox off, and where to turn the token on: %+v %v", st, err)
	}

	if err := a.setSandboxOff(false, false); err != nil {
		t.Fatalf("turning the sandbox on is taken from any page: %v", err)
	}

	a.dashboard.SetAccessToken(true, switchTestToken)
	refused(a.setSandboxOff(true, false), "this page isn't signed in")
	if st, _ := a.sandboxState(); st.HeldWhy != "" || st.Held != "" {
		t.Fatalf("with the token asked for nothing holds the sandbox on: %+v", st)
	}

	if err := a.setSandboxOff(true, true); err != nil || !a.toolReg.SandboxOff() {
		t.Fatalf("a signed-in page turns the sandbox off: %v", err)
	}
	if out := toolRead(a, outside); !strings.Contains(out, "reachable") {
		t.Fatalf("the sandbox is off: %q", out)
	}

	a.dashboard.SetAccessToken(false, switchTestToken)
	a.keepSandboxOffPlaces()
	if a.toolReg.SandboxOff() {
		t.Fatal("the boundary must be back up once the dashboard asks for no token")
	}
	if out := toolRead(a, outside); !strings.Contains(out, "access denied: outside sandbox") {
		t.Fatalf("the next call is judged with the boundary up: %q", out)
	}
	if got := a.rings.GetContent(ring.Ring5); got != floorOn {
		t.Fatalf("held on, the floor says paths outside fail again:\n%s", got)
	}
	st, err = a.sandboxState()
	if err != nil || st.Off || st.HeldWhy != sandboxHeldToken || !strings.HasPrefix(st.Held, "The saved setting is off, but the sandbox stays on. To turn it off, first turn on") || !a.configSnapshot().Tools.SandboxOff {
		t.Fatalf("the saved setting stays off and the state says why it is not in force: %+v %v", st, err)
	}

	a.applySavedSandbox(a.configSnapshot())
	if a.toolReg.SandboxOff() {
		t.Fatal("a start with no token asked for began with the sandbox off")
	}

	a.dashboard.SetAccessToken(true, switchTestToken)
	a.keepSandboxOffPlaces()
	if st, _ := a.sandboxState(); st.Off || st.HeldWhy != sandboxHeldEarlier || !strings.Contains(st.Held, "Tick the box") {
		t.Fatalf("held until the operator turns it off again: %+v", st)
	}
	if err := a.setSandboxOff(true, true); err != nil || !a.toolReg.SandboxOff() {
		t.Fatalf("the operator turns it off again: %v", err)
	}

	if err := a.setSandboxOff(false, false); err != nil || a.toolReg.SandboxOff() || a.configSnapshot().Tools.SandboxOff {
		t.Fatalf("turning the sandbox on asks for nothing: %v", err)
	}
}
