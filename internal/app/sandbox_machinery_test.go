//go:build !windows

package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
	"github.com/aiii-dot-id/aii-os/internal/genesis"
	"github.com/aiii-dot-id/aii-os/internal/genesis/genesistest"
	"github.com/aiii-dot-id/aii-os/internal/install"
	"github.com/aiii-dot-id/aii-os/internal/machine"
	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
	"github.com/aiii-dot-id/aii-os/internal/ring"
	"github.com/aiii-dot-id/aii-os/internal/sections"
	"github.com/aiii-dot-id/aii-os/internal/tools"
	"github.com/aiii-dot-id/aii-os/internal/updates"
)

type machineryRig struct {
	a                             *App
	home, person, ext, cfgDir     string
	kept, made, dirs, stems       []string
	logs                          []string
	control                       string
	inHome, inRoot, granted, open string
}

func newMachineryRig(t *testing.T) *machineryRig {
	t.Helper()
	real := func(dir string) string {
		t.Helper()
		resolved, err := filepath.EvalSymlinks(dir)
		if err != nil {
			t.Fatal(err)
		}
		return resolved
	}
	g := &machineryRig{person: real(t.TempDir()), ext: real(t.TempDir()), cfgDir: real(t.TempDir())}
	t.Setenv("HOME", g.person)
	t.Setenv("SUDO_USER", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(g.person, "run"))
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
	keep := func(parts ...string) string {
		p := put("KEPT MARK\n", parts...)
		g.kept, g.made = append(g.kept, p), append(g.made, p)
		return p
	}
	g.granted = filepath.Join(g.ext, "granted")
	g.open = put("open MARK\n", g.ext, "elsewhere", "open.txt")

	var draining string
	g.a, _ = newSwitchAppWith(t, func(cfg *Config, home string) {
		g.home = real(home)

		cfg.SourcePath = filepath.Join(g.cfgDir, "config.json")
		keep(cfg.SourcePath + configKeptUnder + "0.2.1")
		keep(cfg.SourcePath + configBeforeUpdate)
		keep(cfg.SourcePath + configRolledBack)

		cfg.Plugins.WorkerBinary = keep(g.ext, "bin", "worker")
		cfg.Plugins.CertifierRoot = keep(g.ext, "roots", "certifier.json")
		cfg.Witness.PlatformPubkeyPath = keep(g.ext, "roots", "witness.json")
		cfg.Plugins.DevSection = &DevSectionConfig{ID: "org.example.dev", Path: filepath.Join(g.ext, "devsection")}
		keep(cfg.Plugins.DevSection.Path, "index.html")
		g.dirs = append(g.dirs, cfg.Plugins.DevSection.Path)

		g.inHome = put("in the home\n", home, "roots", "reviewer.json")
		cfg.Plugins.ReviewerRoot = g.inHome
		g.inRoot = put("in a granted folder\n", g.granted, "roots", "platform.json")
		cfg.Plugins.PlatformRoot = g.inRoot

		draining = filepath.Join(g.ext, "old-store")
		keep(draining, "runtime", "lib.so")
		g.dirs = append(g.dirs, draining)
		state, err := json.Marshal(map[string]any{"draining": []string{draining}})
		if err != nil {
			t.Fatal(err)
		}
		put(string(state), cfg.Machine.Dir, "state.json")

		cfg.Logs.Dir = filepath.Join(g.ext, "logs")
		control := LogControlPathIn(identityHomeFromConfig(cfg.SourcePath))
		g.logs = append(g.logs, put("LOG LINE MARK\n", cfg.Logs.Dir, "aii.log"), put("LOG LINE MARK\n", filepath.Dir(control), "aii.log"))
		g.control = put("{}\n", control)
	})

	files, stems, err := updates.Beside()
	if err != nil {
		t.Fatal(err)
	}
	if len(files) < 3 || len(stems) < 1 {
		t.Fatalf("the updater names its lock, record and previous program, and how a staged file begins: %v %v", files, stems)
	}
	g.kept = append(g.kept, files...)
	g.stems = append(g.stems, stems...)

	files, stems, err = install.StartFiles()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range append(append([]string(nil), files...), stems...) {
		if !inside(g.person, p) {
			t.Fatalf("a start file is named outside the rig's own person, where this test must not write: %s", p)
		}
	}
	g.kept = append(g.kept, files...)
	g.stems = append(g.stems, stems...)

	keep(g.person, ".claude", ".credentials.json")
	keep(g.person, ".codex", "auth.json")

	if link, err := machine.LinkPath(g.a.cfg.Machine.Dir); err == nil && !inside(g.a.cfg.Machine.Dir, link) {
		g.kept = append(g.kept, link)
	}

	for _, prefix := range []string{pluginhost.ArtifactDirPrefix, sections.ExtractDirPrefix} {
		dir, err := os.MkdirTemp("", prefix+"org.example.rig-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(dir) })
		dir = real(dir)
		keep(dir, "index.html")
		g.dirs = append(g.dirs, dir)
		g.stems = append(g.stems, filepath.Join(real(os.TempDir()), prefix))
	}
	return g
}

func (g *machineryRig) call(t *testing.T, tool string, args map[string]any) tools.Result {
	t.Helper()
	res, err := g.a.toolReg.ExecuteModel(context.Background(), tool, args)
	if err != nil {
		t.Fatalf("%s %v: %v", tool, args, err)
	}
	return res
}

func (g *machineryRig) shell(t *testing.T, command string, cwd any) tools.Result {
	t.Helper()
	args := map[string]any{"command": command}
	if cwd != nil {
		args["cwd"] = cwd
	}
	return g.call(t, "shell", args)
}

func TestWithTheSandboxOffTheHostsOwnMachineryIsReachedAndWithItOnRefused(t *testing.T) {
	g := newMachineryRig(t)
	a := g.a
	if err := a.changeSandboxRoot(g.granted, true); err != nil {
		t.Fatal(err)
	}
	quoted := func(path string) string { return `"` + path + `"` }

	targets := append([]string(nil), g.kept...)
	for _, stem := range g.stems {

		targets = append(targets, stem+"rig-entry", filepath.Join(stem+"rig-entry", "inner"), filepath.Join(stem+".d", "override.conf"))
	}

	floorOn := a.rings.GetContent(ring.Ring5)
	for _, shown := range []string{"your program's update files", "the files that start your program", "your host's temporary files"} {
		if strings.Contains(floorOn, shown) {
			t.Fatalf("with the sandbox on the floor does not name %q:\n%s", shown, floorOn)
		}
	}
	for _, f := range targets {
		if res := g.call(t, "read", map[string]any{"file_path": f}); !res.Refused || res.Error != "access denied: outside sandbox" {
			t.Fatalf("with the sandbox on %s is refused as outside, in the words it always was: %+v", f, res)
		}
		if res := g.shell(t, "cat "+quoted(f), nil); !res.Refused {
			t.Fatalf("with the sandbox on the shell refuses %s: %+v", f, res)
		}
	}

	if err := a.setSandboxOff(true, true); err != nil {
		t.Fatalf("the operator's switch: %v", err)
	}
	if res := g.call(t, "read", map[string]any{"file_path": g.open}); !strings.Contains(res.Output, "open MARK") {
		t.Fatalf("the sandbox is off: a file outside every root is read: %+v", res)
	}

	notRefused := func(what string, res tools.Result) {
		t.Helper()
		if res.Refused || res.ReasonCode == tools.ReasonPathRefused || res.ReasonCode == tools.ReasonShellWall || strings.Contains(res.Error, "protected path") || strings.Contains(res.Error, "access denied") {
			t.Errorf("%s with the sandbox off: %+v", what, res)
		}
	}
	for _, f := range targets {
		notRefused("read of "+f, g.call(t, "read", map[string]any{"file_path": f}))
		notRefused("grep of "+f, g.call(t, "grep", map[string]any{"pattern": "KEPT", "path": f}))
		notRefused("ls of "+f, g.call(t, "ls", map[string]any{"path": f}))
		notRefused("the shell's cat of "+f, g.shell(t, "cat "+quoted(f), nil))
	}
	for _, f := range g.made {
		if res := g.call(t, "read", map[string]any{"file_path": f}); !strings.Contains(res.Output, "KEPT MARK") {
			t.Errorf("read of %s with the sandbox off: %+v", f, res)
		}
		if res := g.shell(t, "cat "+quoted(f), nil); res.Refused || !strings.Contains(res.Output, "KEPT MARK") {
			t.Errorf("the shell's cat of %s with the sandbox off: %+v", f, res)
		}
	}

	link := filepath.Join(g.ext, "elsewhere", "into")
	for i, dir := range g.dirs {
		for _, tool := range []string{"ls", "grep"} {
			notRefused(tool+" of the directory "+dir, g.call(t, tool, map[string]any{"path": dir, "pattern": "KEPT"}))
		}
		os.Remove(link)
		if err := os.Symlink(dir, link); err != nil {
			t.Skipf("symlinks unavailable here: %v", err)
		}
		star := filepath.Join(filepath.Dir(dir), filepath.Base(dir)[:len(filepath.Base(dir))-1]+"*")
		for why, c := range map[string]struct {
			command string
			cwd     any
		}{
			"as the working directory":  {"ls", dir},
			"after a cd":                {"cd " + quoted(dir) + " && ls", nil},
			"through a glob":            {"ls " + quoted(star), nil},
			"through a link":            {"ls " + quoted(link), nil},
			"a file through the link":   {"cat " + quoted(filepath.Join(link, "index.html")), nil},
			"a walk up from beside it":  {"cat ../" + filepath.Base(dir) + "/index.html", filepath.Join(filepath.Dir(dir), "rig-beside-"+string(rune('a'+i)))},
			"a cd beside and a walk up": {"cd " + quoted(filepath.Dir(dir)) + " && ls " + filepath.Base(dir), nil},
		} {
			if cwd, ok := c.cwd.(string); ok && strings.Contains(cwd, "rig-beside-") {
				if err := os.MkdirAll(cwd, 0o700); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { os.RemoveAll(cwd) })
			}
			notRefused(dir+", "+why, g.shell(t, c.command, c.cwd))
		}
		notRefused("a file of "+dir+" read through a link", g.call(t, "read", map[string]any{"file_path": filepath.Join(link, "index.html")}))
	}
	os.Remove(link)

	for i, f := range append(append([]string(nil), g.made...), g.logs...) {
		src := filepath.Join(g.ext, "elsewhere", fmt.Sprintf("src-%d", i))
		if err := os.WriteFile(src, []byte("SOURCE\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		taken := filepath.Join(g.ext, "elsewhere", fmt.Sprintf("taken-%d", i))
		for _, c := range []struct {
			name string
			tool string
			args map[string]any
		}{
			{"edit", "edit", map[string]any{"file_path": f, "old_string": "MARK", "new_string": "EDITED"}},
			{"copy away", "write", map[string]any{"file_path": f, "action": "copy", "to": taken}},
			{"write", "write", map[string]any{"file_path": f, "content": "WRITTEN\n"}},
			{"copy onto", "write", map[string]any{"file_path": src, "action": "copy", "to": f}},
			{"move away", "write", map[string]any{"file_path": f, "action": "move", "to": taken + "-moved"}},
			{"move back", "write", map[string]any{"file_path": taken + "-moved", "action": "move", "to": f}},
		} {
			if res := g.call(t, c.tool, c.args); res.Refused || res.Error != "" {
				t.Errorf("%s of %s with the sandbox off: %+v", c.name, f, res)
			}
		}
		if b, err := os.ReadFile(taken); err != nil || !strings.Contains(string(b), "EDITED") {
			t.Errorf("%s was not taken as edited: %q %v", f, b, err)
		}
		if b, err := os.ReadFile(f); err != nil || string(b) != "SOURCE\n" {
			t.Errorf("%s was not written over: %q %v", f, b, err)
		}
		notRefused("the shell's write onto "+f, g.shell(t, "cp "+quoted(g.open)+" "+quoted(f), nil))
		if res := g.call(t, "write", map[string]any{"file_path": f, "action": "delete"}); res.Refused || res.Error != "" {
			t.Errorf("delete of %s with the sandbox off: %+v", f, res)
		}
	}
	if res := g.call(t, "write", map[string]any{"file_path": filepath.Join(filepath.Dir(g.logs[0]), "new.log"), "content": "NEW\n"}); res.Refused || res.Error != "" {
		t.Errorf("a new log with the sandbox off: %+v", res)
	}

	if res := g.call(t, "read", map[string]any{"file_path": g.inHome}); !strings.Contains(res.Output, "in the home") {
		t.Errorf("a trust root kept in the home is as it was with the sandbox on: %+v", res)
	}
	if res := g.call(t, "read", map[string]any{"file_path": g.inRoot}); !strings.Contains(res.Output, "in a granted folder") {
		t.Errorf("a trust root kept in a granted folder is as it was with the sandbox on: %+v", res)
	}

	floorOff := a.rings.GetContent(ring.Ring5)
	for _, shown := range []string{"your program's update files", "the files that start your program", "your operator's trust roots and worker program",
		"credentials your host borrows", "the machine service's link and stores", "your host's temporary files"} {
		if strings.Count(floorOff, "**"+shown+"**") != 1 {
			t.Errorf("the floor lists %q once with the sandbox off:\n%s", shown, floorOff)
		}
	}
	if strings.Count(floorOff, machineryReason) != 1 || strings.Count(floorOff, logsReason) != 1 || strings.Count(floorOff, "config.json") != 1 {
		t.Errorf("each reason is said once, and config.json's copies are listed under its own line:\n%s", floorOff)
	}
	if !strings.Contains(floorOff, firewall.PlacesLifted) || !strings.Contains(floorOff, firewall.BoundaryLifted) {
		t.Errorf("the list stands under its own heading, and the floor says nothing is refused:\n%s", floorOff)
	}
	if strings.Contains(floorOff, g.person) {
		t.Errorf("the floor names what is listed, not where the person keeps it:\n%s", floorOff)
	}

	if err := a.setSandboxOff(false, true); err != nil {
		t.Fatal(err)
	}
	if got := a.rings.GetContent(ring.Ring5); got != floorOn {
		t.Fatalf("turned back on, the floor is the bytes it was: %q, want %q", got, floorOn)
	}
	for _, f := range append(append([]string(nil), targets...), g.logs...) {
		if res := g.call(t, "read", map[string]any{"file_path": f}); res.Error != "access denied: outside sandbox" {
			t.Errorf("turned back on, %s is outside again, in the words it always was: %+v", f, res)
		}
		if res := g.call(t, "write", map[string]any{"file_path": f, "content": "SPRAY"}); !res.Refused || !strings.Contains(res.Error, "outside sandbox") {
			t.Errorf("turned back on, a write of %s is refused as outside: %+v", f, res)
		}
	}
}

func TestASwitchThatCannotNameTheHostsMachineryTurnsOffAllTheSame(t *testing.T) {
	g := newMachineryRig(t)
	a := g.a
	providers := providerFilePath(a.cfg.SourcePath)
	if err := os.WriteFile(providers, []byte("{torn"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.setSandboxOff(true, true); err != nil || !a.toolReg.SandboxOff() || !a.configSnapshot().Tools.SandboxOff {
		t.Fatalf("with the provider table unreadable the switch takes, and is saved: %v", err)
	}
	if out := toolRead(a, g.open); !strings.Contains(out, "open MARK") {
		t.Fatalf("the sandbox is off: %q", out)
	}
	if floor := a.rings.GetContent(ring.Ring5); !strings.Contains(floor, firewall.BoundaryLifted) || strings.Contains(floor, "**credentials your host borrows**") {
		t.Fatalf("the floor says the sandbox is off and lists what it could name:\n%s", floor)
	}

	if floor := a.rings.GetContent(ring.Ring5); !strings.Contains(floor, firewall.PlacesUnnamed) {
		t.Fatalf("with the machinery unnamed the floor does not say the list is short:\n%s", floor)
	}
	if err := a.setSandboxOff(false, true); err != nil || a.toolReg.SandboxOff() {
		t.Fatalf("turning it back on: %v", err)
	}
	if out := toolRead(a, g.open); !strings.Contains(out, "access denied: outside sandbox") {
		t.Fatalf("turned back on, the boundary holds: %q", out)
	}
}

func TestAStartWithTheSandboxSavedOffListsEveryPlaceOnTheFloor(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, sibling := filepath.Join(root, "identity-0"), filepath.Join(root, "identity-1")
	data := filepath.Join(home, "data")
	genesistest.NewRoot(t).Birth(t, genesis.BirthConfig{
		Name:       "StartOff",
		KeyPath:    filepath.Join(data, "identity.sec"),
		LedgerPath: filepath.Join(data, "ledger.jsonl"),
		DBPath:     filepath.Join(data, "aii.db"),
	}).Ledger.Close()
	if err := os.MkdirAll(filepath.Join(sibling, "data"), 0o700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "open.txt")
	if err := os.WriteFile(outside, []byte("reachable"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(home)
	withProcessTable(t, "")
	cfg := defaultConfig()
	cfg.Identity.KeyPath, cfg.Identity.LedgerPath, cfg.Identity.DBPath = "data/identity.sec", "data/ledger.jsonl", "data/aii.db"
	cfg.LLM = withTestProvider(t, home, "test", "https://127.0.0.1:1", "m", "sk-x")
	cfg.SourcePath = filepath.Join(home, "config.json")
	cfg.Dashboard.Port = 0
	cfg.Dashboard.RequireToken = true
	cfg.Tools.CWD = "."
	cfg.Machine.Dir = filepath.Join(t.TempDir(), "machine")
	cfg.Tools.SandboxOff = true
	app := New(cfg)
	if err := startLiveForTest(app); err != nil {
		t.Fatal(err)
	}
	defer stopApp(t, app)

	if !app.toolReg.SandboxOff() || !strings.Contains(toolRead(app, outside), "reachable") {
		t.Fatal("the start did not apply the saved setting")
	}
	floor := appRingSource{rm: app.rings}.Ring5()
	policy := app.ensureRing5Policy()
	if floor == "" || !strings.HasSuffix(floor, policy.LocalFloor()) {
		t.Fatalf("the floor the first turn reads is the floor as it stands now, every place named:\n%s\nwant it to end with:\n%s", floor, policy.LocalFloor())
	}
	for _, want := range []string{firewall.BoundaryLifted, firewall.PlacesLifted, "- **data** — ", "**other identities' slots**", "**your program's update files**", "**the files that start your program**", "**your host's temporary files**"} {
		if !strings.Contains(floor, want) {
			t.Errorf("the floor the first turn reads lacks %q:\n%s", want, floor)
		}
	}
	if strings.Contains(floor, "paths outside fail") {
		t.Errorf("the floor the first turn reads still says paths outside fail:\n%s", floor)
	}
	if len(policy.Kept()) <= len(policy.Places()) {
		t.Fatalf("the places listed only while the sandbox is off are named at the start: listed %d, the identity's own %d", len(policy.Kept()), len(policy.Places()))
	}
}
