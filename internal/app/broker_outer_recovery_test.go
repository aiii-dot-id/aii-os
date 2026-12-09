package app

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
	"github.com/aiii-dot-id/aii-os/internal/machine"
	"github.com/aiii-dot-id/aii-os/internal/tools"
)

func (r outerRig) doorsAnswer(t *testing.T, want firewall.UnnamedClass, when string) {
	t.Helper()
	for _, path := range []string{r.alias, r.notes} {
		for door, err := range r.pluginDoor(t, path) {
			var unchecked *firewall.UncheckedError
			var sub *tools.SubstrateError
			switch {
			case want != firewall.Named:
				if !errors.As(err, &unchecked) || unchecked.Class != want {
					t.Errorf("%s: the %s gives %v for %s, want the refusal of class %q", when, door, err, filepath.Base(path), want.Label())
				}
			case path == r.alias:
				if !errors.As(err, &sub) {
					t.Errorf("%s: the %s gives %v for the link to the borrowed credential, want its place's refusal", when, door, err)
				}
			default:
				if err != nil {
					t.Errorf("%s: the %s refuses an ordinary file of the home: %v", when, door, err)
				}
			}
		}
	}
}

func TestTheOrdinaryPathsRecordWhatCouldNotBeNamedAndClearItOnceItCanBe(t *testing.T) {
	if !machine.Supported {
		t.Skip("no machine service on this system, so no list of other identities to fail")
	}
	r := newOuterRig(t)
	machineDir := filepath.Join(t.TempDir(), "machine")
	if err := os.MkdirAll(machineDir, 0o700); err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(machineDir, "state.json")
	state, err := json.Marshal(map[string]any{"identities": []map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statePath, state, 0o600); err != nil {
		t.Fatal(err)
	}
	r.a.cfgMu.Lock()
	r.a.cfg.Machine.Dir = machineDir
	r.a.cfgMu.Unlock()
	r.a.applySubstrate(r.a.configSnapshot)
	r.doorsAnswer(t, firewall.Named, "with every place named")

	var namings atomic.Int64
	prev := substrateStep
	t.Cleanup(func() { substrateStep = prev })
	substrateStep = func(step string) {
		if step == "named" {
			namings.Add(1)
		}
	}
	r.pluginDoor(t, r.notes)
	if _, _, ok := r.a.admitShownFile(r.notes); !ok {
		t.Fatal("rig: the show door refuses an ordinary file with every place named")
	}
	if n := namings.Load(); n != 0 {
		t.Errorf("with every place named, the doors' questions named the places %d times: a healthy door reads no inventory", n)
	}

	table, err := os.ReadFile(r.provPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(r.provPath); err != nil {
		t.Fatal(err)
	}
	r.a.followFilesystem(r.a.configSnapshot())
	r.doorsAnswer(t, firewall.UnnamedProviderTable, "after the reload's follow found the provider table gone")
	if err := os.WriteFile(r.provPath, table, 0o600); err != nil {
		t.Fatal(err)
	}
	r.a.followFilesystem(r.a.configSnapshot())
	r.doorsAnswer(t, firewall.Named, "after the reload's follow found the provider table back")

	if err := os.Remove(statePath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(statePath, 0o700); err != nil {
		t.Fatal(err)
	}
	r.a.keepSandboxOffPlaces()
	r.doorsAnswer(t, firewall.UnnamedOtherSlots, "after a tool call's check found the other identities' list unreadable")
	if err := os.Remove(statePath); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statePath, state, 0o600); err != nil {
		t.Fatal(err)
	}
	r.a.keepSandboxOffPlaces()
	r.doorsAnswer(t, firewall.Named, "after a tool call's check found the same list readable again")
}

func TestTheFirstDoorAfterTheSourceIsBackClearsTheRefusalItself(t *testing.T) {
	r := newOuterRig(t)
	table, err := os.ReadFile(r.provPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(r.provPath); err != nil {
		t.Fatal(err)
	}
	r.a.applySubstrate(r.a.configSnapshot)
	r.doorsAnswer(t, firewall.UnnamedProviderTable, "with the provider table gone")
	if err := os.WriteFile(r.provPath, table, 0o600); err != nil {
		t.Fatal(err)
	}

	unwired := newPluginSandbox(r.a.toolReg, r.a.configSnapshot()).Look()
	var unchecked *firewall.UncheckedError
	if _, _, err := unwired.Admit("plugin fs.read", r.notes); !errors.As(err, &unchecked) {
		t.Fatalf("control: a plugin door without the host's wiring answers %v once the table is back, want the standing refusal: the recovery below would not be the door's own", err)
	}
	wired := newPluginSandbox(r.a.toolReg, r.a.configSnapshot()).renaming(r.a.renameIfStale).Look()
	if _, _, err := wired.Admit("plugin fs.read", r.notes); err != nil {
		t.Errorf("the first plugin operation after the provider table came back, as the host wires its door, gives %v for an ordinary file of the home, want it admitted", err)
	}
	var sub *tools.SubstrateError
	if _, _, err := wired.Admit("plugin fs.read", r.alias); !errors.As(err, &sub) {
		t.Errorf("after the table came back the plugin door gives %v for the link to the borrowed credential, want its place's refusal", err)
	}
}

func TestTheFirstShowAfterTheSourceIsBackClearsTheRefusalItself(t *testing.T) {
	r := newOuterRig(t)
	table, err := os.ReadFile(r.provPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(r.provPath); err != nil {
		t.Fatal(err)
	}
	r.a.applySubstrate(r.a.configSnapshot)
	if asked, opened := r.showDoorShows(r.notes); asked || opened {
		t.Fatalf("rig: with the provider table gone the show door hands out an ordinary file: asked=%v opened=%v", asked, opened)
	}
	if err := os.WriteFile(r.provPath, table, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := r.a.admitShownFile(r.notes); !ok {
		t.Error("the first show after the provider table came back refuses an ordinary file of the home")
	}
}
