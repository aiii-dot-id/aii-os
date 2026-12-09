package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
	"github.com/aiii-dot-id/aii-os/internal/oauth"
	"github.com/aiii-dot-id/aii-os/internal/tools"
)

type outerRig struct {
	a        *App
	provDir  string
	provPath string
	alias    string
	notes    string
	outside  string
}

func newOuterRig(t *testing.T) outerRig {
	t.Helper()
	personDir := t.TempDir()
	t.Setenv("HOME", personDir)
	t.Setenv("SUDO_USER", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(personDir, "run"))
	base := t.TempDir()
	borrowed := filepath.Join(base, "outer", "borrowed-token.json")
	outside := filepath.Join(base, "outer", "elsewhere.txt")
	if err := os.MkdirAll(filepath.Dir(borrowed), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{borrowed, outside} {
		if err := os.WriteFile(f, []byte("inert fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	a, _ := newSwitchAppWith(t, func(cfg *Config, _ string) {
		cfg.SourcePath = filepath.Join(base, "cfg", "config.json")
		if err := os.MkdirAll(filepath.Dir(cfg.SourcePath), 0o700); err != nil {
			t.Fatal(err)
		}
	})
	r := outerRig{a: a, provPath: providerFilePath(a.configSnapshot().SourcePath), outside: outside}
	r.provDir = filepath.Dir(r.provPath)
	writeTestProviders(t, r.provDir, providerEntry{
		Name: "Borrowed", APIType: "openai", URL: "https://borrowed.invalid/v1",
		Credential: oauth.KindFilePrefix + borrowed, DefaultModel: "m", Models: []string{"m"},
	})
	home := a.configSnapshot().Tools.CWD
	r.alias, r.notes = filepath.Join(home, "borrowed-alias.json"), filepath.Join(home, "notes.md")
	if err := os.Link(borrowed, r.alias); err != nil {
		t.Fatalf("rig: a link in the home to the borrowed credential: %v", err)
	}
	if err := os.WriteFile(r.notes, []byte("the identity's own notes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.setSandboxOff(true, true); err != nil {
		t.Fatalf("rig: sandbox off: %v", err)
	}
	return r
}

func (r outerRig) pluginDoor(t *testing.T, path string) map[string]error {
	t.Helper()
	plugin := newPluginSandbox(r.a.toolReg, r.a.configSnapshot()).Look()
	_, _, admitErr := plugin.Admit("plugin fs.read", path)
	out := map[string]error{"plugin door, by path": admitErr}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	out["plugin door, through its handle"] = plugin.Held(info, f)
	return out
}

func (r outerRig) showDoorShows(path string) (asked, opened bool) {
	_, _, asked = r.a.admitShownFile(path)
	if f, _, _, _ := r.a.openShown(path); f != nil {
		f.Close()
		opened = true
	}
	return asked, opened
}

func TestExternalDoorsRefuseAndNameTheClassWhileThePlacesBesideTheHomeAreUnnamed(t *testing.T) {
	r := newOuterRig(t)
	for door, err := range r.pluginDoor(t, r.alias) {
		var sub *tools.SubstrateError
		if !errors.As(err, &sub) {
			t.Fatalf("rig: with every place named, the %s gives %v for the link to the borrowed credential, want its place's refusal", door, err)
		}
	}
	if asked, opened := r.showDoorShows(r.alias); asked || opened {
		t.Fatalf("rig: with every place named, the show door hands out the link to the borrowed credential: asked=%v opened=%v", asked, opened)
	}

	if err := os.Remove(r.provPath); err != nil {
		t.Fatal(err)
	}
	r.a.applySubstrate(r.a.configSnapshot)

	for _, path := range []string{r.alias, r.notes} {
		for door, err := range r.pluginDoor(t, path) {
			var unchecked *firewall.UncheckedError
			if !errors.As(err, &unchecked) || unchecked.Class != firewall.UnnamedProviderTable {
				t.Errorf("WHILE THE PROVIDER TABLE CANNOT BE READ the %s gives %v for %s, want the refusal for places that could not be checked, of class %q", door, err, filepath.Base(path), firewall.UnnamedProviderTable.Label())
			}
		}
		if asked, opened := r.showDoorShows(path); asked || opened {
			t.Errorf("WHILE THE PROVIDER TABLE CANNOT BE READ the show door hands out %s: asked=%v opened=%v", filepath.Base(path), asked, opened)
		}
	}

	if _, _, err := newPluginSandbox(r.a.toolReg, r.a.configSnapshot()).Look().Admit("plugin fs.read", r.outside); !errors.Is(err, tools.ErrOutsideSandbox) {
		t.Errorf("the plugin door gives %v for a path outside the home, want ErrOutsideSandbox", err)
	}

	for _, path := range []string{r.alias, r.notes} {
		res, err := r.a.toolReg.Execute(context.Background(), "read", map[string]any{"file_path": path})
		if err != nil || res.Refused {
			t.Errorf("the identity's own read of %s with the sandbox off: refused=%v %q err=%v, want it read", filepath.Base(path), res.Refused, res.Error, err)
		}
	}
}
