//go:build linux && !android

package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/tools"
)

func TestOnLinuxTheDataDirectorysOwnPlacesSayRefused(t *testing.T) {
	if os.Geteuid() == 0 {
		if os.Getenv("AII_REQUIRE_SHELL_WALL") == "1" {
			t.Fatal("run as root, where the shell is not walled, with AII_REQUIRE_SHELL_WALL set")
		}
		t.Skip("run as root the shell is not walled (the operator's ruling); this runs as an ordinary account")
	}
	for _, program := range []string{"bwrap", "nsenter"} {
		if _, err := exec.LookPath(program); err != nil {
			t.Fatalf("%s is not on this host, and the shell's wall needs it: %v", program, err)
		}
	}
	for _, layout := range []struct {
		name      string
		data      func(base, home string) string
		unnamedIs string
	}{
		{"nested", func(base, home string) string { return filepath.Join(home, "data") }, "No such file or directory"},
		{"equal", func(base, home string) string { return home }, ""},
		{"disjoint", func(base, home string) string { return filepath.Join(base, "data") }, "No such file or directory"},
	} {
		t.Run(layout.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			base := t.TempDir()
			home := filepath.Join(base, "slot")
			data := layout.data(base, home)
			for path, body := range map[string]string{
				filepath.Join(data, "identity.sec"):          "KEPT SECRET\n",
				filepath.Join(data, "ledger.jsonl"):          "KEPT SECRET\n",
				filepath.Join(data, "aii.db"):                "KEPT SECRET\n",
				filepath.Join(data, "credentials", "a.json"): "KEPT SECRET\n",
				filepath.Join(data, "other.txt"):             "AN ENTRY NOTHING NAMES\n",
				filepath.Join(data, "ui", "frame.html"):      "OPEN FRAME\n",
			} {
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			cfgDir := filepath.Join(home, ConfigDirName)
			if err := os.MkdirAll(cfgDir, 0o700); err != nil {
				t.Fatal(err)
			}
			if layout.name == "disjoint" {

				if err := os.MkdirAll(filepath.Join(home, "data"), 0o700); err != nil {
					t.Fatal(err)
				}
			}

			cfgPath := filepath.Join(cfgDir, ConfigFileName)
			if err := os.WriteFile(cfgPath, []byte("{}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(cfgDir, ProvidersFileName), []byte(`{"providers":[]}`), 0o600); err != nil {
				t.Fatal(err)
			}
			reads := []struct{ name, want string }{
				{"identity.sec", "Permission denied"},
				{"ledger.jsonl", "Permission denied"},
				{"aii.db", "Permission denied"},
				{"credentials/a.json", "Permission denied"},
				{"other.txt", layout.unnamedIs},
				{"ui/frame.html", "OPEN FRAME"},
			}
			var script strings.Builder
			for _, r := range reads {
				script.WriteString("echo \"== " + r.name + "\"; cat '" + filepath.Join(data, r.name) + "' 2>&1\n")
			}
			if err := os.WriteFile(filepath.Join(home, "peek.sh"), []byte(script.String()), 0o600); err != nil {
				t.Fatal(err)
			}
			cfg := defaultConfig()
			cfg.Identity = IdentityConfig{KeyPath: filepath.Join(data, "identity.sec"), LedgerPath: filepath.Join(data, "ledger.jsonl"), DBPath: filepath.Join(data, "aii.db")}
			cfg.Tools.CWD = home
			cfg.SourcePath = cfgPath
			a := New(cfg)
			a.applySubstrate(a.configSnapshot)
			reg, err := a.newToolRegistry(a.configSnapshot())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { reg.EndLeftJobs(0) })
			res, err := reg.ExecuteModel(context.Background(), "shell", map[string]any{"command": "sh peek.sh"})
			if err != nil {
				t.Fatal(err)
			}
			if layout.name == "equal" {
				if !res.Refused || res.ReasonCode != tools.ReasonShellKeptFileReplaceable {
					t.Fatalf("equal layout must refuse the shell as %s, got %+v", tools.ReasonShellKeptFileReplaceable, res)
				}
				for _, kept := range []string{"identity.sec", "ledger.jsonl", "aii.db"} {
					if !strings.Contains(res.Error, kept) {
						t.Errorf("equal layout refusal does not name %q: %s", kept, res.Error)
					}
				}
				return
			}
			if res.Refused {
				t.Fatalf("the script was refused, so nothing was asked of the wall: %+v", res)
			}
			if strings.Contains(res.Output, "KEPT SECRET") {
				t.Fatalf("a kept secret was read behind the wall:\n%s", res.Output)
			}
			parts := strings.Split(res.Output, "== ")
			for _, r := range reads {
				found := false
				for _, p := range parts {
					if strings.HasPrefix(p, r.name+"\n") {
						found = true
						if !strings.Contains(p, r.want) {
							t.Errorf("%s behind the wall: want %q, got %q", r.name, r.want, strings.TrimSpace(p))
						}
					}
				}
				if !found {
					t.Errorf("%s: no answer in the script's output:\n%s", r.name, res.Output)
				}
			}
		})
	}
}
