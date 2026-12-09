package app

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
	"github.com/aiii-dot-id/aii-os/internal/install"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/machine"
	"github.com/aiii-dot-id/aii-os/internal/oauth"
	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
	"github.com/aiii-dot-id/aii-os/internal/sections"
	"github.com/aiii-dot-id/aii-os/internal/updates"
)

var processTable = "/proc"

const (
	sandboxHeldSafe  = "SAFE"
	sandboxHeldToken = "ACCESS_TOKEN_OFF"

	sandboxHeldEarlier = "HELD_EARLIER"
)

var (
	errSandboxHeldInSafe = &SandboxHeldError{Why: sandboxHeldSafe,
		Require: "SAFE holds, and while it does the sandbox is on whatever the saved setting says; the saved setting applies again at a start that passes"}
	errSandboxHeldWaiting = &SandboxHeldError{Why: sandboxHeldSafe,
		Require: "this start waits for Ring 5, and until it completes the sandbox is on whatever the saved setting says; the saved setting applies again at the start that completes"}
)

func (a *App) sandboxHeldInPosture() *SandboxHeldError {
	if h, _ := a.Hold(); h.Waiting {
		return errSandboxHeldWaiting
	}
	return errSandboxHeldInSafe
}

const signInFirst = "first turn on \"Ask every device to sign in\" in Settings → Access"

const sandboxNeedsToken = "to turn it off, " + signInFirst

var (
	errSandboxHeldNoToken = &SandboxHeldError{Why: sandboxHeldToken, Require: sandboxNeedsToken}

	errSandboxHeldUnsigned = &SandboxHeldError{Why: sandboxHeldToken,
		Require: "this page isn't signed in. Sign in, then try again"}
)

func (a *App) accessTokenInForce() bool {
	return a.dashboard != nil && a.dashboard.AccessTokenRequired()
}

func (a *App) holdSandboxInSafe() {
	if a.ring5Policy == nil {
		return
	}
	lifted := !a.ring5Policy.Boundary()
	if lifted {
		a.ring5Policy.SetBoundary(true)
	}

	if a.rings != nil && (lifted || a.ring5Content != "") {
		a.loadRing5()
	}
	if lifted {
		logsink.Warn("ring.decision", "sandbox held ON while SAFE holds, though the saved setting is off; the saved setting applies again at a start that passes")
	}
}

type SandboxHeldError struct {
	Why     string
	Require string
	Cause   error
}

func (e *SandboxHeldError) Error() string {
	if e.Cause != nil {
		return "the sandbox stays on: " + e.Require + ": " + e.Cause.Error()
	}
	return "the sandbox stays on: " + e.Require
}

func (e *SandboxHeldError) Unwrap() error { return e.Cause }

func sandboxOffPlaces(cfg Config, roots []string) (kept []*firewall.Rule, err error) {

	kept, err = otherIdentitiesPlaces(cfg, ".")
	if err != nil {
		return nil, &unnamedError{firewall.UnnamedOtherSlots, "every other identity's slot on this account could not be listed", err}
	}
	if _, err := os.Lstat(processTable); err != nil && !errors.Is(err, fs.ErrNotExist) {

		return nil, &unnamedError{firewall.UnnamedProcessTable, "the process table could not be looked at", err}
	} else if err == nil {
		kept = append(kept, &firewall.Rule{ID: "sub.processes", Kind: firewall.KindSubstrate, Path: realPath(processTable), Shown: processTable, Enforced: true, Linkless: true,
			Reason: "The process table shows the environment and the open files of your own host and of every program on this account. None of it is yours to read."})
	}
	machinery, err := hostMachinery(cfg)
	if err != nil {
		return nil, err
	}
	return keptByTheBoundaryAlone(append(kept, machinery...), toolsHome(cfg), roots), nil
}

func toolsHome(cfg Config) string {
	home := cfg.Tools.CWD
	if abs, err := filepath.Abs(home); err == nil {
		home = abs
	}
	return realPath(home)
}

func keptByTheBoundaryAlone(rules []*firewall.Rule, home string, roots []string) (kept []*firewall.Rule) {
	reach := append([]string{home}, roots...)
	for _, r := range rules {
		within := false
		for _, dir := range reach {
			if inside(dir, r.Path) {
				within = true
				break
			}
			if !r.Stem && inside(r.Path, dir) {
				r.Except = append(r.Except, dir)
			}
		}
		if !within {
			r.Outer = true
			kept = append(kept, r)
		}
	}
	return kept
}

const machineryReason = "Your host's own machinery, outside your home: what updates and starts your program, the programs and trust roots it runs by, the credentials it reads, its service's link and stores, and its temporary files. None of it is yours to read or change."

func hostMachinery(cfg Config) ([]*firewall.Rule, error) {
	var out []*firewall.Rule
	place := func(id, shown, reason, path string) *firewall.Rule {
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
		r := &firewall.Rule{ID: id, Kind: firewall.KindSubstrate, Path: realPath(path), Shown: shown, Reason: reason, Enforced: true}
		out = append(out, r)
		return r
	}
	both := func(id, shown string, files, stems []string) {
		for _, f := range files {
			place(id, shown, machineryReason, f)
		}
		for _, s := range stems {
			place(id, shown, machineryReason, s).Stem = true
		}
	}

	files, stems, err := updates.Beside()
	if err != nil {
		return nil, &unnamedError{firewall.UnnamedUpdateFiles, "the files the updater keeps beside your program could not be named", err}
	}
	both("sub.update", "your program's update files", files, stems)

	if files, stems, err = install.StartFiles(); err != nil {
		return nil, &unnamedError{firewall.UnnamedStartFiles, "the files that start your program could not be named", err}
	}
	both("sub.start", "the files that start your program", files, stems)

	trust := []string{cfg.Plugins.WorkerBinary, cfg.Plugins.CertifierRoot, cfg.Plugins.ReviewerRoot, cfg.Plugins.PlatformRoot, cfg.Witness.PlatformPubkeyPath}
	if cfg.Plugins.DevSection != nil {
		trust = append(trust, cfg.Plugins.DevSection.Path)
	}
	for _, path := range trust {
		if path != "" {
			place("sub.trust", "your operator's trust roots and worker program", machineryReason, path)
		}
	}

	if cfg.SourcePath != "" {

		reg, err := loadExistingProvidersFile(providerFilePath(cfg.SourcePath))
		if err != nil {
			return nil, &unnamedError{firewall.UnnamedProviderTable, "the credentials the provider table has the host borrow could not be named", err}
		}
		for _, e := range reg.Providers {
			if e.Credential == "" {
				continue
			}
			if path, err := oauth.BorrowedFile(e.Credential, e.CredentialOptions); err == nil && path != "" {
				place("sub.borrowed", "credentials your host borrows", machineryReason, path)
			}
		}
	}

	if machine.Supported {
		if dir, err := machineDirOf(cfg, "."); err == nil {
			if link, err := machine.LinkPath(dir); err == nil && !inside(dir, link) {
				place("sub.machine", "the machine service's link and stores", machineryReason, link)
			}
			draining, err := machine.DrainingStores(dir)
			if err != nil {
				return nil, &unnamedError{firewall.UnnamedMachineService, "the plugin stores the machine service is moving away from could not be named", err}
			}
			for _, store := range draining {
				place("sub.store", "the machine service's link and stores", machineryReason, store)
			}
		}
	}

	for _, prefix := range []string{pluginhost.ArtifactDirPrefix, sections.ExtractDirPrefix} {
		place("sub.temp", "your host's temporary files", machineryReason, filepath.Join(os.TempDir(), prefix)).Stem = true
	}
	return out, nil
}

type unnamedError struct {
	class firewall.UnnamedClass
	said  string
	err   error
}

func (e *unnamedError) Error() string { return e.said + ": " + e.err.Error() }

func (e *unnamedError) Unwrap() error { return e.err }

func unnamedClassOf(err error) firewall.UnnamedClass {
	var u *unnamedError
	if errors.As(err, &u) {
		return u.class
	}
	return firewall.UnnamedUnforeseen
}

func (a *App) grantedRoots() []string {
	if a.toolReg == nil {
		return nil
	}
	return a.toolReg.RootsInForce()
}

func (a *App) publishNaming(policy *firewall.Policy, n firewall.Naming, cfg Config, move bool) (changed bool) {

	active := a.activeConfig(cfg)
	n.Places = substratePlaces(active, cfg.Tools.CWD)

	roots := a.grantedRoots()
	n.ForRoots(roots)
	beside, err := sandboxOffPlaces(active, roots)
	if err == nil {
		n.Beside = beside
		if n.Lifted {
			n.Places = append(n.Places, beside...)
		}
		n.Classify(firewall.Named)
	} else {
		n.Classify(unnamedClassOf(err))
	}
	substrateStep("named")
	publish := policy.Publish
	if move {
		publish = policy.PublishMoving
	}
	changed, published := publish(n)
	if err != nil && changed {

		logsink.Warn("ring.decision", "the places beside the home could not be named, so the doors that hand a file out refuse until they are: %v", err)
	}
	if !published {
		logsink.Info("ring.decision", "a naming of the floor's places that began before the one in force, or for a boundary that has moved, was not published")
	}
	return changed
}

func (a *App) moveSandbox(current func() Config, off bool) error {
	policy := a.ensureRing5Policy()
	n := policy.BeginNaming()
	var held error
	if off {

		if _, safe := a.SafeMode(); safe {
			held = a.sandboxHeldInPosture()
		} else if !a.accessTokenInForce() {

			held = errSandboxHeldNoToken
		}
	}

	n.Lifted = off && held == nil
	a.publishNaming(policy, n, current(), true)
	return held
}

func (a *App) holdSandboxOn(current func() Config, why error) {
	if err := a.moveSandbox(current, false); err != nil {
		logsink.Error("ring.refusal", "the floor's places were not named again after the sandbox was held on: %v", err)
	}
	logsink.Warn("ring.refusal", "sandbox held ON though the saved setting is off: %v", why)
}

func (a *App) keepSandboxOffPlaces() {
	if a.toolReg == nil || !a.toolReg.SandboxOff() {
		return
	}
	if !a.accessTokenInForce() {
		a.holdSandboxOn(a.configSnapshot, errSandboxHeldNoToken)
		a.loadRing5()
		return
	}
	policy := a.ensureRing5Policy()
	cfg := a.configSnapshot()
	others, err := otherIdentitiesPlaces(a.activeConfig(cfg), ".")
	if err != nil || policy.Unnamed() != firewall.Named {
		if a.applySubstrate(a.configSnapshot) {
			a.loadRing5()
		}
		return
	}
	kept, fresh := policy.Kept(), true
	others = keptByTheBoundaryAlone(others, toolsHome(cfg), a.grantedRoots())
	for _, o := range others {
		fresh = fresh && slices.Contains(kept, o.Path)
	}
	if !fresh && a.applySubstrate(a.configSnapshot) {
		a.loadRing5()
	}
}

func (a *App) sandboxHeld(cfg Config, listed int) (why, sentence string) {

	h, safe := a.Hold()
	if safe && listed > 0 {
		at, held := "a start that passes", "SAFE holds, and while it does"
		if h.Waiting {
			at, held = "the start that completes", "This start waits for Ring 5, and until it completes"
		}
		sentence = held + " the sandbox is at its first-boot default: on, and the folders listed here are not applied."
		if cfg.Tools.SandboxOff {
			return sandboxHeldSafe, sentence + " The saved setting is off. The setting and these folders apply again at " + at + "."
		}
		return sandboxHeldSafe, sentence + " They apply again at " + at + "."
	}
	if safe && h.Waiting {
		if cfg.Tools.SandboxOff {
			return sandboxHeldSafe, "This start waits for Ring 5, and until it completes the sandbox is on. The saved setting is off and applies again at the start that completes."
		}
		return sandboxHeldSafe, "This start waits for Ring 5, and until it completes the sandbox is on and cannot be turned off."
	} else if safe {

		if cfg.Tools.SandboxOff {
			return sandboxHeldSafe, "SAFE holds, and while it does the sandbox is on. The saved setting is off and applies again at a start that passes."
		}
		return sandboxHeldSafe, "SAFE holds, and while it does the sandbox is on and cannot be turned off."
	}
	if !a.accessTokenInForce() {

		if cfg.Tools.SandboxOff {
			return sandboxHeldToken, "The saved setting is off, but the sandbox stays on. To turn it off, " + signInFirst + ", then tick the box."
		}
		return sandboxHeldToken, "The sandbox stays on. To turn it off, " + signInFirst + "."
	}
	if !cfg.Tools.SandboxOff || a.toolReg == nil || a.toolReg.SandboxOff() {
		return "", ""
	}
	return sandboxHeldEarlier, "The saved setting is off, but the sandbox stays on: what turning it off requires was not there earlier in this run, and is now. Tick the box to turn it off again."
}

func (a *App) applySavedSandbox(cfg Config) {
	if !cfg.Tools.SandboxOff {
		return
	}
	if err := a.moveSandbox(func() Config { return cfg }, true); err != nil {
		logsink.Warn("ring.refusal", "sandbox held ON though the saved setting is off: %v", err)
		return
	}
	logsink.Info("ring.decision", "%s", sandboxSwitchLine(true, "saved setting, read at start"))
}
