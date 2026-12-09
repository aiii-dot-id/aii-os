package tools

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestOnAMacAPlaceSpelledInAnotherCaseIsThePlace(t *testing.T) {
	r, h, _ := loginRig(t, nil)
	if err := os.MkdirAll(filepath.Join(h, ".config"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, g := range []string{
		filepath.Join(h, ".SSH"),
		filepath.Join(h, ".Config", "GIT"),
		filepath.Join(h, ".CONFIG", "git", "hooks"),
		filepath.Join(h, "library", "launchagents"),
	} {
		if why := r.RootRejectionReason(g); why == "" {
			t.Errorf("grant %s: allowed, want refused", g)
		}
	}
	if why := r.RootRejectionReason(filepath.Join(h, ".SSHX")); why != "" {
		t.Errorf("grant .SSHX: refused (%s), want allowed", why)
	}
}

func TestOnAMacTheWallRefusesWritingALoginPlaceInsideARoot(t *testing.T) {
	if _, err := os.Stat(sandboxExec); err != nil {
		t.Skipf("no %s on this host: %v", sandboxExec, err)
	}
	_, h, _ := loginRig(t, nil)
	slot := filepath.Join(h, ".aii", "identity-1")
	if err := os.WriteFile(filepath.Join(h, ".gitconfig"), []byte("[user]\n\tname = stand-in\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(h, "Library", "LaunchAgents"), 0o700); err != nil {
		t.Fatal(err)
	}
	w := shellWall{roots: []string{h}, boundary: true, login: loginWorldFor("darwin", h, lookupIn(nil)).unwritable()}
	run := func(script string, args ...string) (string, error) {
		bin, argv, err := behindWall(slot, w, "/bin/sh", append([]string{"-c", script, "sh"}, args...))
		if err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command(bin, argv...).CombinedOutput()
		return string(out), err
	}
	for _, place := range []string{filepath.Join(h, ".zshrc"), filepath.Join(h, "Library", "LaunchAgents", "id.aiii.loginplaces.inert.plist")} {
		out, err := run(`printf x > "$1"`, place)
		if err == nil || !strings.Contains(out, "Operation not permitted") {
			t.Errorf("a write to %s behind the wall: err=%v out=%q, want Operation not permitted", place, err, out)
		}
		if _, statErr := os.Stat(place); statErr == nil {
			t.Errorf("%s was written", place)
		}
	}
	if out, err := run(`printf x > "$1" && cat "$2"`, filepath.Join(h, "notes.txt"), filepath.Join(h, ".gitconfig")); err != nil || !strings.Contains(out, "stand-in") {
		t.Errorf("the root's other file and a read of .gitconfig: err=%v out=%q, want both done", err, out)
	}
}
