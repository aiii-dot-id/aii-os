//go:build linux && !android

package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
)

const (
	n25r2KeptCode     = "SHELL_KEPT_FILE_REPLACEABLE"
	n25r2KeptOne      = "the shell did not run: the host keeps %s directly in a folder your shell may write, where a replacement of that file could be visible to your shell. Your operator is told."
	n25r2KeptSeveral  = "the shell did not run: the host keeps these files directly in folders your shell may write: %s. A replacement of any of them could be visible to your shell there. Your operator is told."
	n25r2FolderFact   = "Your shell reads nothing in the configuration's folder, whatever that folder holds."
	n25r2ConfigFolder = "sub.config-directory"
)

func newN25R2Wall(t *testing.T, layout string) linuxWall {
	t.Helper()
	requireShellWall(t)
	base := t.TempDir()
	home := filepath.Join(base, "slot")
	f := linuxWall{home: home, sibling: filepath.Join(base, "sibling"), root: filepath.Join(base, "granted"),
		outside: filepath.Join(base, "outside"), temp: filepath.Join(base, "temp")}
	dir := filepath.Join(home, "config")
	if layout == "old" {
		dir = home
	}
	config, providers := filepath.Join(dir, "config.json"), filepath.Join(dir, "providers.json")
	files := map[string]string{
		f.key():                         "KEPT SECRET\n",
		config:                          "KEPT SECRET\n",
		providers:                       "KEPT SECRET\n",
		filepath.Join(home, "notes.md"): "a note of the home\n",
		filepath.Join(f.temp, ".keep"):  "",
	}
	if layout != "old" {
		files[filepath.Join(dir, "README.md")] = "the configuration's notes\n"
		files[filepath.Join(dir, "shared", "x.txt")] = "SHOWN INSIDE\n"
		files[filepath.Join(dir, "open", "x.txt")] = "SHOWN INSIDE\n"
	}
	for path, body := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	places := []*firewall.Rule{
		{ID: "sub.data", Kind: firewall.KindSubstrate, Path: filepath.Join(home, "data"), Reason: "kept", Enforced: true},
		{ID: "sub.config", Kind: firewall.KindSubstrate, Path: config, Reason: "kept", Enforced: true},
		{ID: "sub.providers", Kind: firewall.KindSubstrate, Path: providers, Reason: "kept", Enforced: true},
	}
	if layout == "late" {
		places = append(places, &firewall.Rule{ID: "sub.late", Kind: firewall.KindSubstrate, Path: filepath.Join(home, "late.key"), Reason: "kept", Enforced: true})
	}
	policy := firewall.DefaultPolicy()
	policy.SetPlaces(places)
	f.reg = NewRegistry(home, policy, Timeouts{ShellSeconds: 30})
	f.reg.SetShellWallPlaces(func() ([]*firewall.Rule, error) {
		wall := []*firewall.Rule{
			{ID: "sub.processes", Kind: firewall.KindSubstrate, Path: "/proc", Shown: "/proc", Linkless: true, Reason: "kept", Enforced: true},
		}
		folder := &firewall.Rule{ID: n25r2ConfigFolder, Kind: firewall.KindSubstrate, Path: dir, Reason: "kept", Enforced: true}
		switch layout {
		case "old":
			return wall, nil
		case "read-open":
			wall = append(wall, &firewall.Rule{ID: "sub.shared", Kind: firewall.KindSubstrate, Path: filepath.Join(dir, "shared"), ReadOpen: true, Reason: "kept", Enforced: true})
		case "exception":
			folder.Except = []string{filepath.Join(dir, "open")}
		}
		return append(wall, folder), nil
	})
	host := shellWallTemp
	shellWallTemp = []string{f.temp}
	t.Cleanup(func() { shellWallTemp = host })
	t.Cleanup(func() { f.reg.EndLeftJobs(0) })
	return f
}

func TestN25R2OnLinuxAKeptFileDirectlyInAFolderTheShellMayWriteRefusesTheShell(t *testing.T) {
	f := newN25R2Wall(t, "old")
	config := filepath.Join(f.home, "config.json")
	cmd := "echo ran > ran.txt; cat " + q(config)
	if res := f.unwalled(t, cmd); !succeeded(res, "KEPT SECRET") {
		t.Fatalf("control: with no wall the command must run and read the decoy: %+v", res)
	}
	marker := filepath.Join(f.home, "ran.txt")
	if err := os.Remove(marker); err != nil {
		t.Fatalf("control: the command left no marker: %v", err)
	}

	res, err := f.reg.shell.Execute(context.Background(), map[string]any{"command": cmd})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("N25_SHELL_ADMISSION case=old-layout-wall refused=%v reason=%q says=%q", res.Refused, res.ReasonCode, res.Error)
	if !res.Refused {
		t.Fatalf("N25 B2: a kept file directly in the home did not refuse the shell: %+v", res)
	}

	if want := fmt.Sprintf(n25r2KeptSeveral, config+", "+filepath.Join(f.home, "providers.json")); res.ReasonCode != n25r2KeptCode || res.Error != want {
		t.Errorf("N25 B2 (r3 point 2): the refusal is not said whole under its own code:\n got  %q %q\n want %q %q", res.ReasonCode, res.Error, n25r2KeptCode, want)
	}
	if strings.Contains(res.Output, "KEPT SECRET") || strings.Contains(res.Error, "KEPT SECRET") {
		t.Errorf("N25 B2: the decoy was read: %+v", res)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Errorf("N25 B2: the command ran in a home the shell is refused")
	}

	c := newN25R2Wall(t, "new")
	c.allowed(t, "cat notes.md", "a note of the home")
	c.refusedBy(t, "cat "+q(filepath.Join(c.home, "config", "config.json")), "KEPT SECRET", "Permission denied")
}

func TestN25R2OnLinuxTheShellBlockSaysTheConfigurationsFolderIsHiddenOnlyFromTheAdmittedPlan(t *testing.T) {
	says := func(f linuxWall, offered bool) bool {
		return strings.Contains(f.reg.ShellWallTurnFact(offered), n25r2FolderFact)
	}
	f := newN25R2Wall(t, "new")
	if f.reg.ShellWallTurnFact(true) == "" {
		t.Fatal("FIXTURE: the turn's block says nothing of the shell's wall here, so nothing can be asked of it")
	}
	if says(f, true) {
		t.Errorf("point 11: said before any call was admitted")
	}
	f.allowed(t, "cat notes.md", "a note of the home")
	f.refusedBy(t, "cat "+q(filepath.Join(f.home, "config", "README.md")), "the configuration's notes", "No such file or directory")
	t.Logf("N25_TURN_FACT case=admitted offered=true: %q", f.reg.ShellWallTurnFact(true))
	if !says(f, true) {
		t.Errorf("point 11: not said after a call was admitted under a plan that hides the folder whole: %q", f.reg.ShellWallTurnFact(true))
	}
	if says(f, false) {
		t.Errorf("point 11: said in a request that offers no shell: %q", f.reg.ShellWallTurnFact(false))
	}

	late := filepath.Join(f.home, "late.key")
	if err := os.WriteFile(late, []byte("KEPT SECRET\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.reg.policy.SetPlaces(append(f.reg.policy.PlaceRules(),
		&firewall.Rule{ID: "sub.late", Kind: firewall.KindSubstrate, Path: late, Reason: "kept", Enforced: true}))
	if res := modelCall(t, f.reg, "shell", map[string]any{"command": "echo ran"}); !res.Refused || res.ReasonCode != n25r2KeptCode || res.Error != fmt.Sprintf(n25r2KeptOne, late) {
		t.Errorf("point 11: the call after a kept file came to lie in the home was not refused: %+v", res)
	}
	if says(f, true) {
		t.Errorf("point 11: said after a call the wall refused: %q", f.reg.ShellWallTurnFact(true))
	}

	for _, c := range []struct{ layout, shown string }{{"read-open", "shared"}, {"exception", "open"}} {
		g := newN25R2Wall(t, c.layout)
		g.allowed(t, "cat "+q(filepath.Join(g.home, "config", c.shown, "x.txt")), "SHOWN INSIDE")
		t.Logf("N25_TURN_FACT case=%s offered=true: %q", c.layout, g.reg.ShellWallTurnFact(true))
		if says(g, true) {
			t.Errorf("point 11: said under a plan that shows config/%s to the shell (%s)", c.shown, c.layout)
		}
	}
}
