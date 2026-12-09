package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
	"github.com/aiii-dot-id/aii-os/internal/tools"
)

func TestWithTheSandboxOnTheExternalDoorsStillKeepThePlacesBesideTheHome(t *testing.T) {
	r := newOuterRig(t)
	if err := r.a.setSandboxOff(false, true); err != nil {
		t.Fatalf("rig: sandbox on: %v", err)
	}
	if r.a.toolReg.SandboxOff() {
		t.Fatal("rig: the sandbox is still off")
	}
	for door, err := range r.pluginDoor(t, r.alias) {
		var sub *tools.SubstrateError
		if !errors.As(err, &sub) {
			t.Errorf("WITH THE SANDBOX ON the %s gives %v for a link in the home to a borrowed credential, want its place's refusal", door, err)
		}
	}
	if asked, opened := r.showDoorShows(r.alias); asked || opened {
		t.Errorf("WITH THE SANDBOX ON the show door hands out a link in the home to a borrowed credential: asked=%v opened=%v", asked, opened)
	}

	for door, err := range r.pluginDoor(t, r.notes) {
		if err != nil {
			t.Errorf("with the sandbox on the %s refuses an ordinary file of the home: %v", door, err)
		}
	}

	if kept := r.a.ensureRing5Policy().Kept(); len(kept) > 0 {
		for _, k := range kept {
			if filepath.Base(k) == "borrowed-token.json" {
				t.Errorf("with the sandbox on the floor's own list names the borrowed credential %s", k)
			}
		}
	}

	if err := os.Remove(r.provPath); err != nil {
		t.Fatal(err)
	}
	r.a.applySubstrate(r.a.configSnapshot)
	for door, err := range r.pluginDoor(t, r.notes) {
		var unchecked *firewall.UncheckedError
		if !errors.As(err, &unchecked) || unchecked.Class != firewall.UnnamedProviderTable {
			t.Errorf("WITH THE SANDBOX ON AND THE PROVIDER TABLE UNREADABLE the %s gives %v for an ordinary file of the home, want the refusal of class %q", door, err, firewall.UnnamedProviderTable.Label())
		}
	}

	res, err := r.a.toolReg.Execute(context.Background(), "read", map[string]any{"file_path": r.notes})
	if err != nil || res.Refused {
		t.Errorf("the identity's own read of an ordinary file with the sandbox on: refused=%v %q err=%v", res.Refused, res.Error, err)
	}
}

func TestWithTheSandboxOnALinkInAGrantedFolderIsHeldAsOneInTheHome(t *testing.T) {
	r := newOuterRig(t)
	if err := r.a.setSandboxOff(false, true); err != nil {
		t.Fatalf("rig: sandbox on: %v", err)
	}
	granted := t.TempDir()
	if err := r.a.changeSandboxRoot(granted, true); err != nil {
		t.Fatalf("rig: grant %s: %v", granted, err)
	}
	inGranted := filepath.Join(granted, "borrowed-alias.json")
	if err := os.Link(r.alias, inGranted); err != nil {
		t.Fatalf("rig: a link in the granted folder to the borrowed credential: %v", err)
	}
	plain := filepath.Join(granted, "doc.md")
	if err := os.WriteFile(plain, []byte("a granted document"), 0o600); err != nil {
		t.Fatal(err)
	}
	for door, err := range r.pluginDoor(t, inGranted) {
		var sub *tools.SubstrateError
		if !errors.As(err, &sub) {
			t.Errorf("WITH THE SANDBOX ON the %s gives %v for a link in a granted folder to a borrowed credential, want its place's refusal", door, err)
		}
	}
	if asked, opened := r.showDoorShows(inGranted); asked || opened {
		t.Errorf("WITH THE SANDBOX ON the show door hands out a link in a granted folder to a borrowed credential: asked=%v opened=%v", asked, opened)
	}
	for door, err := range r.pluginDoor(t, plain) {
		if err != nil {
			t.Errorf("with the sandbox on the %s refuses an ordinary file of a granted folder: %v", door, err)
		}
	}
	if asked, opened := r.showDoorShows(plain); !asked || !opened {
		t.Errorf("with the sandbox on the show door does not hand out an ordinary file of a granted folder: asked=%v opened=%v", asked, opened)
	}
}
