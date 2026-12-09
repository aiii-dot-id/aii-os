//go:build linux || darwin

package tools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
)

func loginRig(t *testing.T, env map[string]string) (r *Registry, h, outside string) {
	t.Helper()
	real := func(p string) string {
		if resolved, err := filepath.EvalSymlinks(p); err == nil {
			return resolved
		}
		return p
	}
	h, outside = filepath.Join(real(t.TempDir()), "account"), real(t.TempDir())
	slot := filepath.Join(h, ".aii", "identity-1")
	for _, d := range []string{slot, filepath.Join(h, "work"), filepath.Join(h, ".ssh")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return standIn(NewRegistry(slot, nil, Timeouts{}), h, env), h, outside
}

func standIn(r *Registry, h string, env map[string]string) *Registry {
	r.loginWalled = func() bool { return true }
	r.loginWorldOf = func() (loginWorld, error) { return loginWorldFor(runtime.GOOS, h, lookupIn(env)), nil }
	return r
}

func lookupIn(env map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := env[k]; return v, ok }
}

func placesOf(w loginWorld) []string {
	out := make([]string, 0, len(w.places))
	for _, p := range w.places {
		out = append(out, p.path)
	}
	return out
}

func TestTheLoginListsOfTheTwoSystemsAreKeptApart(t *testing.T) {
	h := filepath.Join(t.TempDir(), "account")
	mac, linux := loginWorldFor("darwin", h, lookupIn(nil)), loginWorldFor("linux", h, lookupIn(nil))
	at := func(rel string) string { return filepath.Join(h, filepath.FromSlash(rel)) }
	for _, rel := range []string{".zshrc", ".bashrc", ".profile", ".config/git", ".config/fish", ".ssh", ".gitconfig"} {
		if !slices.Contains(placesOf(mac), at(rel)) || !slices.Contains(placesOf(linux), at(rel)) {
			t.Errorf("%s must be on both lists", rel)
		}
	}
	for _, rel := range []string{"Library/LaunchAgents", "Library/Application Support/com.apple.backgroundtaskmanagementagent"} {
		if !slices.Contains(placesOf(mac), at(rel)) || slices.Contains(placesOf(linux), at(rel)) {
			t.Errorf("%s must be on the Mac's list alone", rel)
		}
	}
	for _, rel := range []string{".config/autostart", ".config/systemd/user", ".config/environment.d", ".local/share/systemd/user", ".pam_environment", ".xprofile", ".xsession", ".xsessionrc", ".xinitrc"} {
		if slices.Contains(placesOf(mac), at(rel)) || !slices.Contains(placesOf(linux), at(rel)) {
			t.Errorf("%s must be on Linux's list alone", rel)
		}
	}
	if why := mac.refusal(at(".config/autostart")); why != "" {
		t.Errorf("a Linux-only place granted on a Mac: refused (%s), want allowed", why)
	}
	if why := linux.refusal(at(".config/autostart")); !strings.Contains(why, "autostart") {
		t.Errorf("the same place on Linux: %q, want refused naming it", why)
	}
	if why := linux.refusal(at("Library/LaunchAgents")); why != "" {
		t.Errorf("a Mac-only place granted on Linux: refused (%s), want allowed", why)
	}
	if w := loginWorldFor("windows", h, lookupIn(nil)); w.home != "" || len(w.places) != 0 {
		t.Errorf("a system with no list has one: %+v", w)
	}
}

func TestARootIsRefusedWhereItOverlapsTheLoginHomeOrAPlaceOnTheList(t *testing.T) {
	r, h, outside := loginRig(t, nil)
	if _, err := os.Stat(filepath.Join(h, ".config")); err == nil {
		t.Fatal("the rig must leave .config unmade")
	}
	w, _ := r.loginWorld()
	if why := w.refusal(filepath.Dir(h)); !strings.Contains(why, "login home") {
		t.Errorf("the login home's parent: %q, want refused as holding the login home", why)
	}
	if why := w.refusal(h); !strings.Contains(why, "login home") {
		t.Errorf("the login home itself, asked of the list: %q, want refused as the login home", why)
	}
	for _, c := range []struct {
		grant, want string
	}{
		{filepath.Dir(h), "refused"},
		{h, "refused"},
		{filepath.Join(h, ".ssh"), ".ssh"},
		{filepath.Join(h, ".config", "git", "hooks"), filepath.Join(".config", "git")},
		{filepath.Join(h, ".config", "git"), filepath.Join(".config", "git")},
		{filepath.Join(h, ".config"), ".config"},
		{filepath.Join(h, "work"), ""},
		{filepath.Join(h, ".sshkeys"), ""},
		{filepath.Join(h, ".zshrc.d"), ""},
		{outside, ""},
	} {
		got := r.RootRejectionReason(c.grant)
		switch {
		case c.want == "" && got != "":
			t.Errorf("grant %s: refused (%s), want allowed", c.grant, got)
		case c.want != "" && (got == "" || !strings.Contains(got, c.want)):
			t.Errorf("grant %s: %q, want refused naming %q", c.grant, got, c.want)
		}
	}
}

func TestAPlaceTheHostsEnvironmentMovesIsKeptWhereItMovedTo(t *testing.T) {
	_, h, outside := loginRig(t, nil)
	cfg, zdot := filepath.Join(outside, "cfg"), filepath.Join(outside, "zdot")
	for _, d := range []string{filepath.Join(cfg, "git"), zdot} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	moved := standIn(NewRegistry(filepath.Join(h, ".aii", "identity-1"), nil, Timeouts{}), h, map[string]string{"XDG_CONFIG_HOME": cfg, "ZDOTDIR": zdot})
	if why := moved.RootRejectionReason(filepath.Join(cfg, "git")); !strings.Contains(why, filepath.Join(cfg, "git")) {
		t.Errorf("moved: grant of %s: %q, want refused naming it", filepath.Join(cfg, "git"), why)
	}
	if why := moved.RootRejectionReason(zdot); !strings.Contains(why, "zsh") {
		t.Errorf("moved: grant of ZDOTDIR %s: %q, want refused for zsh's files", zdot, why)
	}
	if why := moved.RootRejectionReason(filepath.Join(h, ".config", "git")); why == "" {
		t.Error("moved: the default place must stay refused as well")
	}
	stay := standIn(NewRegistry(filepath.Join(h, ".aii", "identity-1"), nil, Timeouts{}), h, map[string]string{"XDG_CONFIG_HOME": "relative/cfg"})
	for _, g := range []string{filepath.Join(cfg, "git"), zdot} {
		if why := stay.RootRejectionReason(g); why != "" {
			t.Errorf("not moved: grant of %s: refused (%s), want allowed", g, why)
		}
	}
	if runtime.GOOS == "linux" {
		units := filepath.Join(outside, "units")
		w := loginWorldFor("linux", h, lookupIn(map[string]string{"SYSTEMD_UNIT_PATH": units + "::relative"}))
		if why := w.refusal(units); !strings.Contains(why, "systemd") {
			t.Errorf("a folder on SYSTEMD_UNIT_PATH: %q, want refused", why)
		}
	}
}

func TestAPlaceNamedThroughALinkIsThePlace(t *testing.T) {
	r, h, outside := loginRig(t, nil)
	dots := filepath.Join(outside, "dotfiles")
	if err := os.MkdirAll(filepath.Join(dots, "git"), 0o700); err != nil {
		t.Fatal(err)
	}
	links := map[string]string{
		filepath.Join(h, "keys"):       filepath.Join(h, ".ssh"),
		filepath.Join(outside, "home"): h,
		filepath.Join(h, ".config"):    dots,
	}
	for at, to := range links {
		if err := os.Symlink(to, at); err != nil {
			t.Skipf("symlinks unavailable here: %v", err)
		}
	}
	for _, g := range []string{filepath.Join(h, "keys"), filepath.Join(outside, "home"), dots, filepath.Join(dots, "git")} {
		if why := r.RootRejectionReason(g); why == "" {
			t.Errorf("grant %s: allowed, want refused", g)
		}
	}
	if why := r.RootRejectionReason(filepath.Join(dots + "-other")); why != "" {
		t.Errorf("a sibling of the linked folder: refused (%s), want allowed", why)
	}
}

func TestAHeldGrantRefusesTheShellUntilTheSettingChanges(t *testing.T) {
	r, h, _ := loginRig(t, nil)
	keys, work := filepath.Join(h, ".ssh"), filepath.Join(h, "work")
	refusedNaming := func(step string) {
		t.Helper()
		res := shellIn(t, r, nil, "echo ran")
		if !res.Refused || res.ReasonCode != ReasonShellRootHeld || !strings.Contains(res.Error, "tools.extra_roots names "+keys) || !strings.Contains(res.Error, "ssh") {
			t.Fatalf("%s: %+v, want refused with %s naming the grant %s and ssh", step, res, ReasonShellRootHeld, keys)
		}
		if strings.Contains(res.Output, "ran") {
			t.Fatalf("%s: the command ran: %q", step, res.Output)
		}
		if _, saved := r.Roots(); !slices.Contains(saved, keys) {
			t.Fatalf("%s: the held grant left the saved list %v", step, saved)
		}
		if slices.Contains(r.RootsInForce(), keys) {
			t.Fatalf("%s: the held grant is in force: %v", step, r.RootsInForce())
		}
		if r.ExtraRootsMoved([]string{keys}) {
			t.Fatalf("%s: the watcher would apply an unchanged held list again", step)
		}
	}
	r.SetExtraRoots([]string{keys})
	refusedNaming("booted with the conflicting grant")

	r.SetExtraRoots([]string{work})
	if res := shellIn(t, r, nil, "echo ran"); res.Refused || !strings.Contains(res.Output, "ran") {
		t.Fatalf("the grant replaced by %s: %+v, want the command run", work, res)
	}
	if got := r.RootsInForce(); !slices.Equal(got, []string{work}) {
		t.Fatalf("in force after the change: %v, want [%s]", got, work)
	}

	r.SetExtraRoots([]string{keys})
	refusedNaming("the conflicting grant restored")

	r.SetExtraRoots([]string{filepath.Join(h, ".aii")})
	if _, saved := r.Roots(); len(saved) != 0 {
		t.Fatalf("a grant over the slot: saved %v, want it dropped as before", saved)
	}
	if res := shellIn(t, r, nil, "echo ran"); res.Refused {
		t.Fatalf("with the substrate grant dropped: %+v, want the command run", res)
	}
}

func TestAHomeThatIsTheLoginHomeRefusesTheShell(t *testing.T) {
	stock, h, _ := loginRig(t, nil)
	if res := shellIn(t, stock, nil, "echo ran"); res.Refused || !strings.Contains(res.Output, "ran") {
		t.Fatalf("the stock slot: %+v, want the command run", res)
	}
	r := standIn(NewRegistry(h, nil, Timeouts{}), h, nil)
	res := shellIn(t, r, nil, "echo ran")
	if !res.Refused || res.ReasonCode != ReasonShellRootHeld || !strings.Contains(res.Error, "tools.cwd names "+h) || !strings.Contains(res.Error, "login home") {
		t.Fatalf("the slot at the login home: %+v, want refused naming tools.cwd", res)
	}
}

func TestALoginHomeThatCannotBeNamedHoldsEveryRoot(t *testing.T) {
	r, _, outside := loginRig(t, nil)
	r.loginWorldOf = func() (loginWorld, error) { return loginWorld{}, errors.New("no entry") }
	res := shellIn(t, r, nil, "echo ran")
	if !res.Refused || res.ReasonCode != ReasonShellRootHeld || !strings.Contains(res.Error, "no entry") {
		t.Fatalf("the shell: %+v, want refused with the cause", res)
	}
	if why := r.RootRejectionReason(outside); !strings.Contains(why, "no entry") {
		t.Errorf("a grant at the door: %q, want refused with the cause", why)
	}
	r.SetExtraRoots([]string{outside})
	if got := r.RootsInForce(); len(got) != 0 {
		t.Errorf("a saved grant with no list: in force %v, want held", got)
	}
}

func TestAShellWithNoWallIsNotHeld(t *testing.T) {
	_, h, _ := loginRig(t, nil)
	r := standIn(NewRegistry(h, nil, Timeouts{}), h, nil)
	r.loginWalled = func() bool { return false }
	if res := shellIn(t, r, nil, "echo ran"); res.Refused {
		t.Fatalf("no wall: %+v, want the command run", res)
	}
	off := standIn(NewRegistry(h, nil, Timeouts{}), h, nil)
	off.SetSandboxOff(true)
	if res := shellIn(t, off, nil, "echo ran"); res.Refused {
		t.Fatalf("the sandbox off: %+v, want the command run", res)
	}
}

func TestAGrantThatComesToHoldAPlaceRefusesTheNextCall(t *testing.T) {
	r, h, outside := loginRig(t, nil)
	proj := filepath.Join(outside, "proj")
	if err := os.MkdirAll(filepath.Join(proj, "cfg"), 0o700); err != nil {
		t.Fatal(err)
	}
	r.SetExtraRoots([]string{proj})
	if got := r.RootsInForce(); !slices.Equal(got, []string{proj}) {
		t.Fatalf("the grant admitted clean: in force %v", got)
	}
	if res := shellIn(t, r, nil, "echo ran"); res.Refused {
		t.Fatalf("before the link: %+v, want the command run", res)
	}
	if err := os.Symlink(filepath.Join(proj, "cfg"), filepath.Join(h, ".config")); err != nil {
		t.Skipf("symlinks unavailable here: %v", err)
	}
	res := shellIn(t, r, nil, "echo ran")
	if !res.Refused || res.ReasonCode != ReasonShellRootHeld || !strings.Contains(res.Error, "tools.extra_roots names "+proj) {
		t.Fatalf("after the link, with nothing set again: %+v, want refused naming the grant", res)
	}
}

func TestTheShellsRootsAndItsHoldComeFromOneLook(t *testing.T) {
	r, h, outside := loginRig(t, nil)
	clean := []string{filepath.Join(outside, "a")}
	if err := os.MkdirAll(clean[0], 0o700); err != nil {
		t.Fatal(err)
	}
	conflict := []string{clean[0], filepath.Join(h, ".ssh")}

	r.SetExtraRoots(clean)
	done := make(chan struct{})
	t.Cleanup(func() { <-done })
	go func() {
		defer close(done)
		for i := 0; i < 400; i++ {
			if i%2 == 0 {
				r.SetExtraRoots(conflict)
			} else {
				r.SetExtraRoots(clean)
			}
		}
	}()
	ran, refused := 0, 0
	for i := 0; i < 400; i++ {
		w, err := r.shellWallData()
		switch held := (*rootsHeldError)(nil); {
		case errors.As(err, &held):
			refused++
		case err != nil:
			t.Fatalf("call %d: %v", i, err)
		case !slices.Equal(w.roots, clean):
			t.Fatalf("call %d ran with %v, which is neither the clean list %v nor a refusal", i, w.roots, clean)
		default:
			ran++
		}
	}
	<-done
	t.Logf("%d calls ran with the clean list, %d were refused", ran, refused)
}

func TestARootTheCheckCannotDecideIsRefused(t *testing.T) {
	r, h, outside := loginRig(t, nil)
	proj := filepath.Join(outside, "proj")
	if err := os.MkdirAll(proj, 0o700); err != nil {
		t.Fatal(err)
	}
	prev := loginStat
	t.Cleanup(func() { loginStat = prev })
	loginStat = func(p string) (os.FileInfo, error) {
		if p == filepath.Join(h, ".config") {
			return nil, &os.PathError{Op: "stat", Path: p, Err: syscall.EACCES}
		}
		return prev(p)
	}
	if why := r.RootRejectionReason(proj); !strings.Contains(why, "could not be checked") {
		t.Errorf("a grant the check cannot decide: %q, want refused as not checked", why)
	}
	res := shellIn(t, r, nil, "echo ran")
	if !res.Refused || res.ReasonCode != ReasonShellRootHeld || !strings.Contains(res.Error, "could not be checked") {
		t.Fatalf("the shell with its home undecided: %+v, want refused as not checked", res)
	}
	if !absent(&os.PathError{Err: syscall.ENOENT}) || !absent(&os.PathError{Err: syscall.ENOTDIR}) || absent(&os.PathError{Err: syscall.EACCES}) {
		t.Error("absent must take ENOENT and ENOTDIR for absence, and nothing else")
	}
}

func TestAGrantNotMadeYetIsJudgedAsItResolves(t *testing.T) {
	r, h, outside := loginRig(t, nil)
	sibling := filepath.Join(h, "work-new")
	if why := r.RootRejectionReason(sibling); why != "" {
		t.Errorf("an absent sibling at the door: refused (%s), want allowed", why)
	}
	if err := os.Symlink(filepath.Join(h, ".config"), filepath.Join(outside, "cfglink")); err != nil {
		t.Skipf("symlinks unavailable here: %v", err)
	}
	spelled := filepath.Join(outside, "cfglink", "git")
	if why := r.RootRejectionReason(spelled); !strings.Contains(why, filepath.Join(".config", "git")) {
		t.Errorf("a place spelled through a link to nothing yet, at the door: %q, want refused naming .config/git", why)
	}
	r.SetExtraRoots([]string{sibling, spelled})
	if got := r.RootsInForce(); !slices.Equal(got, []string{sibling}) {
		t.Errorf("saved: in force %v, want the sibling alone", got)
	}
	if _, saved := r.Roots(); !slices.Contains(saved, spelled) {
		t.Errorf("saved: the held spelling left the saved list %v", saved)
	}
}

func TestNoWriteDoorWritesALoginPlace(t *testing.T) {
	_, h, _ := loginRig(t, nil)
	for f, body := range map[string]string{
		filepath.Join(h, ".gitconfig"):          "[user]\n",
		filepath.Join(h, "notes.txt"):           "a note\n",
		filepath.Join(h, ".config", "git", "x"): "x\n",
	} {
		if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r := standIn(NewRegistry(h, nil, Timeouts{}), h, nil)
	refusedAt := func(what string, res Result, err error) {
		t.Helper()
		if err != nil || !res.Refused || res.ReasonCode != ReasonPathRefused ||
			!strings.Contains(res.Error, "access denied: ") || !strings.Contains(res.Error, "loads when the account logs in; tools do not write there while the sandbox is on") {
			t.Errorf("%s: %+v (%v), want refused at a login place in the ruled words", what, res, err)
		}
	}
	call := func(tool string, args map[string]any) (Result, error) {
		return r.Execute(context.Background(), tool, args)
	}
	res, err := call("write", map[string]any{"file_path": filepath.Join(h, ".zshrc"), "content": "x"})
	refusedAt("write at .zshrc", res, err)
	res, err = call("write", map[string]any{"file_path": filepath.Join(h, ".ssh", "config"), "content": "x"})
	refusedAt("write inside .ssh", res, err)
	res, err = call("write", map[string]any{"file_path": filepath.Join(h, ".config"), "action": "delete", "recursive": true})
	refusedAt("delete of .config, which holds .config/git", res, err)
	res, err = call("write", map[string]any{"file_path": filepath.Join(h, "notes.txt"), "action": "move", "to": filepath.Join(h, ".bashrc")})
	refusedAt("a move to .bashrc", res, err)
	res, err = call("edit", map[string]any{"file_path": filepath.Join(h, ".gitconfig"), "old_string": "[user]", "new_string": "[alias]"})
	refusedAt("edit of .gitconfig", res, err)
	if _, err := os.Stat(filepath.Join(h, ".zshrc")); err == nil {
		t.Error(".zshrc was written")
	}
	if _, err := os.Stat(filepath.Join(h, ".config", "git", "x")); err != nil {
		t.Errorf(".config/git was removed: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(h, ".gitconfig")); string(b) != "[user]\n" {
		t.Errorf(".gitconfig was changed: %q", b)
	}
	if res, err := call("read", map[string]any{"file_path": filepath.Join(h, ".gitconfig")}); err != nil || res.Refused {
		t.Errorf("a read of .gitconfig: %+v (%v), want allowed", res, err)
	}
	if res, err := call("write", map[string]any{"file_path": filepath.Join(h, "notes2.txt"), "content": "x"}); err != nil || res.Refused {
		t.Errorf("a write beside the places: %+v (%v), want allowed", res, err)
	}
	for _, op := range []string{"plug fs.write", "plug fs.publish", "plug fs.delete"} {
		for _, p := range []string{filepath.Join(h, ".zshrc"), filepath.Join(h, ".config")} {
			if _, _, err := r.Admit(op, p); !errors.As(err, new(*LoginPlaceError)) {
				t.Errorf("%s of %s: %v, want refused at a login place", op, p, err)
			}
		}
	}
	if _, _, err := r.Admit("plug fs.read", filepath.Join(h, ".gitconfig")); err != nil {
		t.Errorf("a plugin's read of .gitconfig: %v, want allowed", err)
	}

	r.SetSandboxOff(true)
	if res, err := call("write", map[string]any{"file_path": filepath.Join(h, ".zshrc"), "content": "x"}); err != nil || res.Refused {
		t.Errorf("with the sandbox off, a write at .zshrc: %+v (%v), want it written as on main", res, err)
	}
	if b, err := os.ReadFile(filepath.Join(h, ".zshrc")); err != nil || string(b) != "x" {
		t.Errorf("with the sandbox off, .zshrc: %q %v, want written", b, err)
	}
	if _, _, err := r.Admit("plug fs.write", filepath.Join(h, ".bashrc")); err != nil {
		t.Errorf("with the sandbox off, a plugin's admission at .bashrc: %v, want nothing added", err)
	}
}

func TestAWriteOpenedOntoALoginPlaceIsRefused(t *testing.T) {
	_, h, _ := loginRig(t, nil)
	place := filepath.Join(h, ".gitconfig")
	if err := os.WriteFile(place, []byte("[user]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := standIn(NewRegistry(h, nil, Timeouts{}), h, nil)
	by, err := os.OpenFile(place, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer by.Close()
	info, err := by.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if err := r.heldAt(context.Background(), filepath.Join(h, "work", "swapped.txt"), info, by); !errors.As(err, new(*LoginPlaceError)) {
		t.Errorf("a handle on .gitconfig opened by another path: %v, want refused at a login place", err)
	}
}

func TestAWriteTurnedOntoALoginPlaceAfterTheGateLeavesItAsItWas(t *testing.T) {
	_, h, _ := loginRig(t, nil)
	for f, body := range map[string]string{
		filepath.Join(h, ".ssh", "known"):  "k\n",
		filepath.Join(h, "w3", "keep.txt"): "w3\n",
		filepath.Join(h, "w4", "keep.txt"): "w4\n",
		filepath.Join(h, "notes.txt"):      "a note\n",
	} {
		if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r := standIn(NewRegistry(h, nil, Timeouts{}), h, nil)
	tool, _ := r.Get("write")
	wt := tool.(*WriteTool)
	swap := func(dir string) {
		if err := os.Rename(dir, dir+"-was"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(h, ".ssh"), dir); err != nil {
			t.Fatal(err)
		}
	}
	sshHolds := func(what string) {
		t.Helper()
		ents, err := os.ReadDir(filepath.Join(h, ".ssh"))
		if err != nil || len(ents) != 1 || ents[0].Name() != "known" {
			names := []string{}
			for _, e := range ents {
				names = append(names, e.Name())
			}
			t.Errorf("%s: .ssh holds %v (%v), want exactly [known]", what, names, err)
		}
	}
	wt.window = func(stage, path string) {
		if stage == "parents" && path == filepath.Join(h, "w3", "x.txt") {
			swap(filepath.Join(h, "w3"))
		}
	}
	res, err := r.Execute(context.Background(), "write", map[string]any{"file_path": filepath.Join(h, "w3", "x.txt"), "content": "FORGED"})
	if err != nil || !res.Refused {
		t.Errorf("a create turned onto .ssh: %+v (%v), want refused", res, err)
	}
	sshHolds("after the create")
	wt.window = func(stage, path string) {
		if stage == "parents" && path == filepath.Join(h, "w4", "y.txt") {
			swap(filepath.Join(h, "w4"))
		}
	}
	res, err = r.Execute(context.Background(), "write", map[string]any{"file_path": filepath.Join(h, "notes.txt"), "action": "move", "to": filepath.Join(h, "w4", "y.txt")})
	wt.window = nil
	if err != nil || !res.Refused {
		t.Errorf("a move turned onto .ssh: %+v (%v), want refused", res, err)
	}
	sshHolds("after the move")
	if b, err := os.ReadFile(filepath.Join(h, "notes.txt")); err != nil || string(b) != "a note\n" {
		t.Errorf("the move's source is not as it was: %q %v", b, err)
	}
}

func TestALinkToNothingYetIsFollowedAtEveryDoor(t *testing.T) {
	r, h, outside := loginRig(t, nil)
	if err := os.Symlink(filepath.Join(h, ".config"), filepath.Join(outside, "cfglink")); err != nil {
		t.Skipf("symlinks unavailable here: %v", err)
	}
	var lp *LoginPlaceError
	if err := r.loginDoorDenied("write", filepath.Join(outside, "cfglink", "git", "config")); !errors.As(err, &lp) {
		t.Errorf("a write through a link to .config not made yet: %v, want the login places' refusal", err)
	}
	if err := r.loginDoorDenied("write", filepath.Join(h, "work-new", "notes.md")); err != nil {
		t.Errorf("an ordinary missing path beside a place: %v, want allowed", err)
	}
	if err := os.Symlink(filepath.Join(outside, "l2"), filepath.Join(outside, "l1")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "l1"), filepath.Join(outside, "l2")); err != nil {
		t.Fatal(err)
	}
	w, _ := r.loginWorld()
	if why := w.refusal(filepath.Join(outside, "l1", "x")); !strings.Contains(why, "could not be checked") {
		t.Errorf("a grant through a loop of links: %q, want refused as not checked", why)
	}
	if err := r.loginDoorDenied("write", filepath.Join(outside, "l1", "x")); err == nil || errors.As(err, &lp) || !strings.Contains(err.Error(), "could not be checked") {
		t.Errorf("a write through a loop of links: %v, want refused as not checked", err)
	}
	if err := os.Symlink(string(filepath.Separator)+strings.Repeat("n", 300), filepath.Join(outside, "toolong")); err != nil {
		t.Fatal(err)
	}
	if err := r.loginDoorDenied("write", filepath.Join(outside, "toolong", "x")); err == nil || errors.As(err, &lp) {
		t.Errorf("a write through a link to a name the system cannot open: %v, want refused as not checked", err)
	}
}

func TestAnActOnALinkAsksTheLinksOwnPlace(t *testing.T) {
	r, h := homeRig(t, nil)
	link := filepath.Join(h, "tossh")
	if err := os.Symlink(filepath.Join(h, ".ssh"), link); err != nil {
		t.Skipf("symlinks unavailable here: %v", err)
	}
	var lp *LoginPlaceError
	if err := r.loginDoorDenied("write", filepath.Join(link, "config")); !errors.As(err, &lp) {
		t.Errorf("a write through the link into .ssh: %v, want the login places' refusal", err)
	}
	if err := r.loginDoorDeniedEntry("write", link); err != nil {
		t.Errorf("the link itself, in the home: %v, want allowed", err)
	}
	inside := filepath.Join(h, ".ssh", "lnk")
	if err := os.Symlink(filepath.Join(h, "work"), inside); err != nil {
		t.Fatal(err)
	}
	if err := r.loginDoorDeniedEntry("write", inside); !errors.As(err, &lp) {
		t.Errorf("a link entry inside .ssh: %v, want the login places' refusal", err)
	}
	res := modelCall(t, r, "write", map[string]any{"file_path": "tossh", "action": "delete"})
	if res.Refused || res.Error != "" {
		t.Fatalf("the identity's delete of its own link to .ssh: %+v, want the link removed", res)
	}
	if _, err := os.Lstat(link); err == nil {
		t.Error("the link to .ssh is still there")
	}
	if fi, err := os.Stat(filepath.Join(h, ".ssh")); err != nil || !fi.IsDir() {
		t.Errorf(".ssh is not as it was after the link's delete: %v", err)
	}
}
