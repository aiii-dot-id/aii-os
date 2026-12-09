package app

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
	"github.com/aiii-dot-id/aii-os/internal/tools"
)

func TestN25TheConfigurationsFolderIsTheLinuxShellsKeptPlaceAndNoOtherConsumers(t *testing.T) {
	home := t.TempDir()
	t.Chdir(home)
	cfg := defaultConfig()
	cfg.Machine.Dir = filepath.Join(t.TempDir(), "machine")

	cfg.SourcePath = filepath.Join(home, "config", "config.json")
	dir := realPath(filepath.Join(home, "config"))
	labels := shellSubstrateLabels(*cfg, home)
	switch runtime.GOOS {
	case "linux", "windows":
		if len(labels) != 1 || labels[0].ID != configDirectoryLabel || labels[0].Path != dir || labels[0].Stem || labels[0].ReadOpen || len(labels[0].Except) != 0 {
			t.Errorf("N25 A1: on %s the shell's wall is not handed the configuration's folder %s: %+v", runtime.GOOS, dir, labels)
		}
	default:
		if len(labels) != 0 {
			t.Errorf("N25 A1: on %s the shell's wall is handed a folder, and only Linux and Windows hand it one: %+v", runtime.GOOS, labels)
		}
	}
	if runtime.GOOS != "windows" {
		for name, rules := range map[string][]*firewall.Rule{
			"substrateObjects (read whole by agentMemoryKept and NativePlaces)": substrateObjects(*cfg, home),
			"substratePlaces (the file tools' floor)":                           substratePlaces(*cfg, home),
		} {
			sawConfig := false
			for _, rule := range rules {
				sawConfig = sawConfig || rule.ID == "sub.config" && !rule.Stem
				if rule.ID == configDirectoryLabel || !rule.Stem && rule.Path == dir {
					t.Errorf("N25 A1: on %s the configuration's folder became a place of %s: %s %s", runtime.GOOS, name, rule.ID, rule.Path)
				}
			}
			if !sawConfig {
				t.Errorf("CASE WRONG: %s does not name the configuration at all", name)
			}
		}
	}

	for _, source := range []string{cfg.SourcePath, filepath.Join(home, "config.json")} {
		cfg.SourcePath = source
		for _, file := range []string{source, providerFilePath(source)} {
			want := firewall.StemPath(filepath.Join(filepath.Dir(file), "."+filepath.Base(file)+".tmp-"))
			found := false
			for _, rule := range substrateObjects(*cfg, home) {
				found = found || rule.Stem && rule.Path == want && rule.Shown == filepath.Base(file)
			}
			if !found {
				t.Errorf("N25 A2: no stem keeps the staging names of %s (%s*)", file, want)
			}
		}
	}

	for _, source := range []string{filepath.Join(home, "config.json"), "config.json"} {
		cfg.SourcePath = source
		for _, rule := range substrateObjects(*cfg, home) {
			if rule.ID == configDirectoryLabel {
				t.Errorf("N25 A1: a configuration at %q directly in the home made a folder a kept place: %s", source, rule.Path)
			}
			if !rule.Stem && inside(rule.Path, realPath(home)) {
				t.Errorf("N25 A1: a configuration at %q directly in the home made the home, or a folder holding it, a kept place: %s %s", source, rule.ID, rule.Path)
			}
		}
		if labels := shellSubstrateLabels(*cfg, home); len(labels) != 0 {
			t.Errorf("N25 A1: a configuration at %q directly in the home handed the shell's wall a folder: %+v", source, labels)
		}
	}
}

func TestN25TheFileToolsAnswerInTheConfigurationsFolder(t *testing.T) {
	home := t.TempDir()
	t.Chdir(home)
	dir := filepath.Join(home, "config")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := defaultConfig()
	cfg.SourcePath = filepath.Join(dir, "config.json")
	cfg.Machine.Dir = filepath.Join(t.TempDir(), "machine")
	staged := []string{filepath.Join(dir, ".config.json.tmp-n25decoy"), filepath.Join(dir, ".providers.json.tmp-n25decoy")}
	kept := append([]string{cfg.SourcePath, providerFilePath(cfg.SourcePath)}, staged...)
	for _, p := range kept {
		if err := os.WriteFile(p, []byte("KEPT SECRET\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	doc := filepath.Join(dir, "README.md")
	if err := os.WriteFile(doc, []byte("the configuration's notes\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	floor := firewall.DefaultPolicy()
	floor.SetPlaces(substratePlaces(*cfg, home))
	for _, rule := range substratePlaces(*cfg, home) {
		if rule.ID == configDirectoryLabel {
			t.Errorf("the configuration's folder became a place of the floor: %+v", rule)
		}
	}
	reg := tools.NewRegistry(home, floor, tools.Timeouts{})
	say := func(what string, res tools.Result) {
		t.Logf("N25_FILE_TOOL %s refused=%v reason=%q says=%q", what, res.Refused, res.ReasonCode, res.Error)
	}

	read, err := reg.Execute(t.Context(), "read", map[string]any{"file_path": doc})
	say("read config/README.md", read)
	if err != nil || read.Refused || read.Failed() || !strings.Contains(read.Output, "the configuration's notes") {
		t.Errorf("a doc beside the configuration is not the identity's to read: %+v (%v)", read, err)
	}
	fresh := filepath.Join(dir, "x.md")
	write, err := reg.Execute(t.Context(), "write", map[string]any{"file_path": fresh, "content": "a new note\n"})
	say("write config/x.md", write)
	if b, rerr := os.ReadFile(fresh); err != nil || write.Refused || write.Failed() || rerr != nil || string(b) != "a new note\n" {
		t.Errorf("a new name beside the configuration is not the identity's to write: %+v (%v, %v)", write, err, rerr)
	}
	for _, p := range kept {
		name := filepath.Base(p)
		read, err := reg.Execute(t.Context(), "read", map[string]any{"file_path": p})
		say("read config/"+name, read)
		if err != nil || !read.Refused || read.ReasonCode != tools.ReasonPathRefused || strings.Contains(read.Output, "KEPT SECRET") {
			t.Errorf("N25 A2: read opened %s: %+v (%v)", name, read, err)
		}
		write, err := reg.Execute(t.Context(), "write", map[string]any{"file_path": p, "content": "changed\n"})
		say("write config/"+name, write)
		if b, rerr := os.ReadFile(p); err != nil || !write.Refused || rerr != nil || string(b) != "KEPT SECRET\n" {
			t.Errorf("N25 A2: write was not refused %s, or changed it: %+v (%v, %v)", name, write, err, rerr)
		}
	}

	later := filepath.Join(dir, ".config.json.tmp-later")
	write, err = reg.Execute(t.Context(), "write", map[string]any{"file_path": later, "content": "x\n"})
	say("write config/.config.json.tmp-later (not there)", write)
	if _, serr := os.Stat(later); err != nil || !write.Refused || serr == nil {
		t.Errorf("N25 A2: a staging name not made yet was written: %+v (%v)", write, err)
	}
}
