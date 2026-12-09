package app

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/oauth"
	"github.com/aiii-dot-id/aii-os/internal/tools"
)

func TestAnOlderNamingCannotPublishOverANewerOne(t *testing.T) {
	personDir := t.TempDir()
	t.Setenv("HOME", personDir)
	t.Setenv("SUDO_USER", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(personDir, "run"))

	baseDir := t.TempDir()
	borrowed := filepath.Join(baseDir, "outer", "borrowed-token.json")
	if err := os.MkdirAll(filepath.Dir(borrowed), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(borrowed, []byte("inert-borrowed-fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	a, _ := newSwitchAppWith(t, func(cfg *Config, _ string) {
		cfg.SourcePath = filepath.Join(baseDir, "cfg", "config.json")
		if err := os.MkdirAll(filepath.Dir(cfg.SourcePath), 0o700); err != nil {
			t.Fatal(err)
		}
	})
	provDir := filepath.Dir(providerFilePath(a.configSnapshot().SourcePath))
	alias := filepath.Join(a.configSnapshot().Tools.CWD, "borrowed-alias.json")
	if err := os.Link(borrowed, alias); err != nil {
		t.Fatalf("rig: a link in the home to the borrowed credential: %v", err)
	}
	if err := a.setSandboxOff(true, true); err != nil {
		t.Fatalf("rig: sandbox off: %v", err)
	}
	pluginDoorRefuses := func() bool {
		var sub *tools.SubstrateError
		_, _, err := a.toolReg.Look().Admit("plugin fs.read", alias)
		return errors.As(err, &sub)
	}
	if pluginDoorRefuses() {
		t.Fatal("rig: the alias is refused before the provider table borrows the credential")
	}

	held, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var first atomic.Bool
	prev := substrateStep
	t.Cleanup(func() { substrateStep = prev })
	substrateStep = func(step string) {
		if step != "named" {
			return
		}

		if first.CompareAndSwap(false, true) {
			close(held)
			<-release
		}
	}
	go func() { defer close(done); a.applySubstrate(a.configSnapshot) }()
	var once sync.Once
	letGo := func() { once.Do(func() { close(release) }); <-done }
	t.Cleanup(letGo)
	select {
	case <-held:
	case <-done:
		t.Fatal("the first naming ended without reaching its publication")
	case <-time.After(30 * time.Second):
		t.Fatal("the first naming never reached its publication")
	}

	writeTestProviders(t, provDir, providerEntry{
		Name: "Borrowed", APIType: "openai", URL: "https://borrowed.invalid/v1",
		Credential: oauth.KindFilePrefix + borrowed, DefaultModel: "m", Models: []string{"m"},
	})
	a.applySubstrate(a.configSnapshot)
	if !pluginDoorRefuses() {
		t.Fatal("rig: the second naming did not name the borrowed credential")
	}

	letGo()
	if !pluginDoorRefuses() {
		t.Fatal("AN OLDER NAMING PUBLISHED OVER A NEWER ONE: the plugin file door admits a link in the home to a credential the provider table borrows")
	}
}

func TestANamingHeldAcrossAMoveOfTheSandboxDoesNotUndoIt(t *testing.T) {
	r := newOuterRig(t)
	if err := r.a.setSandboxOff(false, true); err != nil {
		t.Fatalf("rig: sandbox on: %v", err)
	}
	held, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var first atomic.Bool
	prev := substrateStep
	t.Cleanup(func() { substrateStep = prev })
	substrateStep = func(step string) {
		if step == "named" && first.CompareAndSwap(false, true) {
			close(held)
			<-release
		}
	}
	go func() { defer close(done); r.a.applySubstrate(r.a.configSnapshot) }()
	var once sync.Once
	letGo := func() { once.Do(func() { close(release) }); <-done }
	t.Cleanup(letGo)
	select {
	case <-held:
	case <-done:
		t.Fatal("the naming ended without reaching its publication")
	case <-time.After(30 * time.Second):
		t.Fatal("the naming never reached its publication")
	}
	if err := r.a.setSandboxOff(true, true); err != nil {
		t.Fatalf("the sandbox could not be turned off while a naming was on its way: %v", err)
	}
	letGo()
	for door, err := range r.pluginDoor(t, r.alias) {
		var sub *tools.SubstrateError
		if !errors.As(err, &sub) {
			t.Errorf("A NAMING HELD ACROSS THE MOVE UNDID IT: the %s gives %v for the link to the borrowed credential, want its place's refusal", door, err)
		}
	}
}
