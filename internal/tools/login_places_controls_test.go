//go:build linux || darwin

package tools

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func homeRig(t *testing.T, env map[string]string) (*Registry, string) {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{filepath.Join(home, ".ssh"), filepath.Join(home, "work")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return standIn(NewRegistry(home, nil, Timeouts{}), home, env), home
}

func TestAnActOnALinkKeepsItsEntryToTheLastCheck(t *testing.T) {
	r, home := homeRig(t, nil)
	del, mv := filepath.Join(home, "tossh-del"), filepath.Join(home, "tossh-mv")
	for _, l := range []string{del, mv} {
		if err := os.Symlink(filepath.Join(home, ".ssh"), l); err != nil {
			t.Skipf("symlinks unavailable here: %v", err)
		}
	}
	res := modelCall(t, r, "write", map[string]any{"file_path": "tossh-del", "action": "delete"})
	if res.Refused || res.Error != "" {
		t.Errorf("CONTROL delete: the identity's delete of its own link to .ssh: %+v, want the link removed", res)
	} else if _, err := os.Lstat(del); err == nil {
		t.Errorf("CONTROL delete: the delete said it succeeded and the link is still there: %+v", res)
	}
	res = modelCall(t, r, "write", map[string]any{"file_path": "tossh-mv", "action": "move", "to": filepath.Join("work", "moved")})
	if res.Refused || res.Error != "" {
		t.Errorf("CONTROL move: the identity's move of its own link to .ssh: %+v, want the link moved", res)
	} else {
		if fi, err := os.Lstat(filepath.Join(home, "work", "moved")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Errorf("CONTROL move: the move said it succeeded and work/moved is not the link: %v", err)
		}
		if _, err := os.Lstat(mv); err == nil {
			t.Errorf("CONTROL move: the move said it succeeded and the link is still at its old name")
		}
	}
	if fi, err := os.Stat(filepath.Join(home, ".ssh")); err != nil || !fi.IsDir() {
		t.Errorf("CONTROL place: .ssh is not as it was: %v", err)
	}
}

func TestTheActIsOnTheEntryTheGateAdmitted(t *testing.T) {
	r, home := homeRig(t, nil)
	work := filepath.Join(home, "work")
	if err := os.Symlink(filepath.Join(work, "nothing"), filepath.Join(work, "lnk")); err != nil {
		t.Skipf("symlinks unavailable here: %v", err)
	}
	if err := os.WriteFile(filepath.Join(home, ".ssh", "lnk"), []byte("KEPT\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tool, _ := r.Get("write")
	wt := tool.(*WriteTool)
	swapped := false
	wt.window = func(stage, path string) {
		if stage == "gate" && !swapped {
			swapped = true
			if err := os.Rename(work, filepath.Join(home, "work-was")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(home, ".ssh"), work); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Cleanup(func() { wt.window = nil })
	res := modelCall(t, r, "write", map[string]any{"file_path": filepath.Join("work", "lnk"), "action": "delete"})
	if !swapped {
		t.Fatal("the control did not reach the window between the gate and the delete")
	}
	if bs, err := os.ReadFile(filepath.Join(home, ".ssh", "lnk")); err != nil || string(bs) != "KEPT\n" {
		t.Errorf("CONTROL swap-place: a file in .ssh was removed or changed by a delete the gate admitted elsewhere: %q %v (%+v)", bs, err, res)
	}
	if !res.Refused && res.Error == "" {
		if _, err := os.Lstat(filepath.Join(home, "work-was", "lnk")); err == nil {
			t.Errorf("CONTROL swap-place: the delete said it succeeded, and the admitted link is still there: %+v", res)
		}
	}
}

func TestTheActKeepsTheEntryTheGateAdmitted(t *testing.T) {
	r, home := homeRig(t, nil)
	a, b := filepath.Join(home, "a"), filepath.Join(home, "b")
	for _, d := range []string{a, b} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(a, "nothing"), filepath.Join(a, "lnk")); err != nil {
		t.Skipf("symlinks unavailable here: %v", err)
	}
	if err := os.WriteFile(filepath.Join(b, "lnk"), []byte("OTHER\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tool, _ := r.Get("write")
	wt := tool.(*WriteTool)
	swapped := false
	wt.window = func(stage, path string) {
		if stage == "gate" && !swapped {
			swapped = true
			if err := os.Rename(a, filepath.Join(home, "a-was")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(b, a); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Cleanup(func() { wt.window = nil })
	res := modelCall(t, r, "write", map[string]any{"file_path": filepath.Join("a", "lnk"), "action": "delete"})
	if !swapped {
		t.Fatal("the control did not reach the window between the gate and the delete")
	}
	if bs, err := os.ReadFile(filepath.Join(b, "lnk")); err != nil || string(bs) != "OTHER\n" {
		t.Errorf("CONTROL binding: the delete removed a different entry than the gate admitted (b/lnk: %q %v; %+v)", bs, err, res)
	}
	if !res.Refused && res.Error == "" {
		if _, err := os.Lstat(filepath.Join(home, "a-was", "lnk")); err == nil {
			t.Errorf("CONTROL binding: the delete said it succeeded, and the admitted link is still there: %+v", res)
		}
	}
}

func TestAPlaceReachedThroughALinkToNothingYetIsFoundInEitherSpelling(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(home, "cfg")
	if err := os.Symlink(filepath.Join(home, "realcfg"), cfg); err != nil {
		t.Skipf("symlinks unavailable here: %v", err)
	}
	r, h, outside := loginRig(t, map[string]string{"XDG_CONFIG_HOME": cfg})
	_, _ = h, outside
	w, _ := r.loginWorld()
	listed := false
	for _, p := range w.places {
		if strings.HasPrefix(p.path, cfg+string(filepath.Separator)) {
			listed = true
		}
	}
	if !listed {
		t.Fatalf("no place is listed under %s: %v", cfg, placesOf(w))
	}
	dest := filepath.Join(home, "realcfg", "git")
	if why := w.refusal(dest); why == "" {
		t.Errorf("CONTROL dest-grant: a grant at %s, the place's destination spelling: allowed, want refused", dest)
	}
	var lp *LoginPlaceError
	if err := r.loginDoorDenied("write", filepath.Join(dest, "config")); !errors.As(err, &lp) {
		t.Errorf("CONTROL dest-write: a write at the place's destination spelling: %v, want the login places' refusal", err)
	}
	if why := w.refusal(filepath.Join(home, "realcfg-other", "x")); why != "" {
		t.Errorf("CONTROL sibling: an ordinary missing sibling: %q, want allowed", why)
	}
}

func TestWithNoPlacesNothingIsWalked(t *testing.T) {
	r, _, outside := loginRig(t, nil)
	r.loginWorldOf = func() (loginWorld, error) { return loginWorld{}, nil }
	if err := os.Symlink(filepath.Join(outside, "l2"), filepath.Join(outside, "l1")); err != nil {
		t.Skipf("symlinks unavailable here: %v", err)
	}
	if err := os.Symlink(filepath.Join(outside, "l1"), filepath.Join(outside, "l2")); err != nil {
		t.Fatal(err)
	}
	through := filepath.Join(outside, "l1", "x")
	if why := (loginWorld{}).refusal(through); why != "" {
		t.Errorf("CONTROL empty-grant: no places, a grant through a loop: %q, want allowed", why)
	}
	if err := r.loginDoorDenied("write", through); err != nil {
		t.Errorf("CONTROL empty-write: no places, a write through a loop: %v, want allowed", err)
	}
}
