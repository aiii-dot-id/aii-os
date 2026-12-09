//go:build linux && !android

package app

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
)

func linkPlacesUnder(t *testing.T, cfg Config, rt string) (under []string) {
	t.Helper()
	rules, err := hostMachinery(cfg)
	if err != nil {
		t.Fatalf("the host's machinery could not be named: %v", err)
	}
	for _, r := range rules {
		if r.ID == "sub.machine" && inside(rt, r.Path) {
			under = append(under, r.Path)
		}
	}
	return under
}

func TestARuntimeDirectoryOfAnotherAccountNamesNoLinkPlaceAndTheFloorDoesNotRefuseForIt(t *testing.T) {
	uid := os.Geteuid()
	rt := os.Getenv("AII_TEST_ROOT_OWNED_DIR")
	if !filepath.IsAbs(rt) {
		t.Skipf("NOT RUN as uid %d: AII_TEST_ROOT_OWNED_DIR names no directory of another account", uid)
	}
	st, err := os.Stat(rt)
	if err != nil {
		t.Skipf("NOT RUN as uid %d: %s cannot be asked whose it is: %v", uid, rt, err)
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok || int(sys.Uid) == uid {
		t.Skipf("NOT RUN as uid %d: %s is this account's own, so it is not another's", uid, rt)
	}
	t.Setenv("XDG_RUNTIME_DIR", rt)
	app, _, _ := imageApp(t, &modelCapability{Effort: []string{}, Images: boolp(true)})
	t.Logf("RAN as uid %d with XDG_RUNTIME_DIR=%s (owner %d), another account's", uid, rt, sys.Uid)

	if under := linkPlacesUnder(t, app.configSnapshot(), rt); len(under) != 0 {
		t.Errorf("the floor names a place of the machine service's inside another account's runtime directory: %v", under)
	}
	if _, _, _, err := app.admitShown("uploads/proof.png"); err != nil {
		t.Errorf("the show door refuses a file of the identity's own while XDG_RUNTIME_DIR names another account's directory: %v", err)
	}
	if _, _, ok := app.admitShownFile("uploads/proof.png"); !ok {
		t.Error("the page's question of the same file answers no")
	}
}

func TestTheAccountsOwnRuntimeDirectoryThatCannotBeListedStillNamesTheLinkPlaceAndTheFloorRefuses(t *testing.T) {
	rt, which := ownUnlistableRuntimeDir(t)
	app, _, _ := imageApp(t, &modelCapability{Effort: []string{}, Images: boolp(true)})
	t.Logf("RAN as uid %d with XDG_RUNTIME_DIR=%s (%s), the account's own, not listable", os.Geteuid(), rt, which)

	under := linkPlacesUnder(t, app.configSnapshot(), rt)
	if len(under) != 1 || filepath.Base(under[0]) != "link" {
		t.Errorf("the floor names %v inside the account's own runtime directory, want the machine service's link and no other", under)
	}
	_, _, _, err := app.admitShown("uploads/proof.png")
	var unchecked *firewall.UncheckedError
	if !errors.As(err, &unchecked) {
		t.Fatalf("the show door's rule answers %v, want a refusal for places that could not be checked", err)
	}
	if !slices.Contains(unchecked.Places, "sub.machine") {
		t.Errorf("the refusal's places are %v, want the machine service's (sub.machine) among them", unchecked.Places)
	}
	if !strings.Contains(unchecked.Reason, "the host could not check ") || !strings.Contains(unchecked.Reason, "link") {
		t.Errorf("the refusal does not say it could not check the link: %q", unchecked.Reason)
	}
	t.Logf("the refusal, as the floor says it: %s", unchecked.Reason)
}
