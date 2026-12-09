//go:build !windows

package tools

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
)

// inQuotes quotes a path for a command: a temporary directory's path may
// hold a space.
func inQuotes(path string) string { return `"` + path + `"` }

// WITH THE SANDBOX OFF THE SHELL'S WALL ADMITS A PATH OUTSIDE EVERY ROOT,
// written in full, and the command runs: as an argument and as the
// directory the call runs in. Turned back on, it is outside the sandbox
// again.
func TestWithTheSandboxOffTheShellsWallAdmitsAPathOutsideEveryRoot(t *testing.T) {
	g := newOffRig(t)
	open := filepath.Join(g.elsewhere, "open.txt")

	if why := g.r.shellRefusal("cat " + inQuotes(open)); !strings.Contains(why, "is outside the sandbox") {
		t.Fatalf("with the sandbox on the wall refuses a path outside every root: %q", why)
	}
	if res := shellIn(t, g.r, g.elsewhere, "cat open.txt"); !res.Refused || !strings.Contains(res.Error, "outside sandbox") {
		t.Fatalf("with the sandbox on a working directory outside every root is refused: %+v", res)
	}

	g.r.SetSandboxOff(true)
	if why := g.r.shellRefusal("cat " + inQuotes(open)); why != "" {
		t.Fatalf("with the sandbox off the wall admits it: %s", why)
	}
	if res := shellIn(t, g.r, nil, "cat "+inQuotes(open)); res.Refused || res.Output != "open MARK\n" {
		t.Fatalf("the command runs: %+v", res)
	}
	if res := shellIn(t, g.r, g.elsewhere, "cat open.txt"); res.Refused || res.Output != "open MARK\n" {
		t.Fatalf("a call may run in a directory outside every root, and its relative paths are read from there: %+v", res)
	}
	// What the wall let through with the sandbox on it lets through still:
	// the home, the granted root, and a system directory, even one that
	// holds a place the host keeps.
	g.policy.SetPlaces([]*firewall.Rule{{ID: "sub.binary", Kind: firewall.KindSubstrate, Path: "/usr/lib/aii-rig/aii", Reason: "kept", Enforced: true}})
	for _, command := range []string{"cat notes.txt", "ls .", "cat " + inQuotes(filepath.Join(g.work, "proj", "main.go")), "ls /usr/lib", "cat /dev/null", "git diff HEAD~1"} {
		g.r.SetSandboxOff(false)
		on := g.r.shellRefusal(command)
		g.r.SetSandboxOff(true)
		if off := g.r.shellRefusal(command); on != "" || off != "" {
			t.Errorf("%q: sandbox on %q, off %q; turning the sandbox off refuses nothing it admitted", command, on, off)
		}
	}

	g.r.SetSandboxOff(false)
	if why := g.r.shellRefusal("cat " + inQuotes(open)); !strings.Contains(why, "is outside the sandbox") {
		t.Fatalf("turned back on, the wall holds at once: %q", why)
	}
}

// WITH THE SANDBOX OFF THE SHELL REACHES THE SUBSTRATE, AND WITH IT ON IS
// REFUSED IT (A11P2; J91 (a); D399). Each way a command reached a kept
// place that the wall refused with the sandbox off is asked both ways, the
// same command each time: a kept file by its full path; a kept directory;
// a folder that holds the home or a kept place, as an argument, as a
// glob's expansion or as the directory the call runs in; a directory
// changed into above the home; a relative path that walks up out of where
// the call runs; and ~ or $HOME, which the check cannot resolve. With the
// sandbox off the wall asks none of them, and the command runs and reads
// what it names; with it on each is refused.
func TestTheShellReachesTheSubstrateWithTheSandboxOffAndIsRefusedItWithItOn(t *testing.T) {
	g := newOffRig(t)
	holders := []string{string(filepath.Separator), g.base, filepath.Dir(g.base)}
	for _, sub := range []string{"keys", "store", "etc", "bin", "creds"} {
		holders = append(holders, filepath.Join(g.base, sub))
	}
	var commands []string
	for _, f := range g.kept {
		commands = append(commands, "cat "+inQuotes(f), "cp "+inQuotes(f)+" "+inQuotes(filepath.Join(g.elsewhere, "taken")), "echo x > "+inQuotes(f))
	}
	for _, dir := range []string{filepath.Join(g.home, "data"), filepath.Join(g.base, "machine")} {
		commands = append(commands, "ls "+inQuotes(dir), "cd "+inQuotes(dir), "tar cf - "+inQuotes(dir))
	}
	for _, dir := range holders {
		commands = append(commands, "grep -r KEPT "+inQuotes(dir), "cd "+inQuotes(dir)+" && ls", "find "+inQuotes(dir)+" -type f")
	}
	commands = append(commands,
		"ls -R "+inQuotes(filepath.Join(g.base, "ke*")),
		"cat "+inQuotes(filepath.Join(g.base, "mach*", "state.json")),
		"cd sub && cat ../data/credentials/k.key", "cat ../elsewhere/open.txt", "cat ../../x", "ls ..",
		"cat ~/data/credentials/k.key", "cat $HOME/data/credentials/k.key",
		"cd "+inQuotes(g.base)+" && cat example/data/credentials/k.key")
	for _, command := range commands {
		g.r.SetSandboxOff(false)
		on := g.r.shellRefusal(command)
		g.r.SetSandboxOff(true)
		if off := g.r.shellRefusal(command); on == "" || off != "" {
			t.Errorf("%q: sandbox on %q, want a refusal; off %q, want none", command, on, off)
		}
	}
	for _, dir := range holders {
		g.r.SetSandboxOff(false)
		_, on := g.r.shellBase(g.r.policy.Look(), map[string]any{"cwd": dir})
		g.r.SetSandboxOff(true)
		got, off := g.r.shellBase(g.r.policy.Look(), map[string]any{"cwd": dir})
		if on == nil || !on.Refused || off != nil || got != dir {
			t.Errorf("cwd %s: sandbox on %+v, want a refusal; off %q %+v, want the folder itself", dir, on, got, off)
		}
	}
	// From a working directory outside every root, a walk up is read from
	// there, and nothing it reaches is asked.
	g.r.SetSandboxOff(true)
	for _, command := range []string{"cat open.txt made/x.txt", "cat ../keys/identity.sec", "cat ../store/x"} {
		if why, _ := g.r.shellWallFrom(g.r.policy.Look(), g.elsewhere, command); why != "" {
			t.Errorf("%q from %s with the sandbox off: %s", command, g.elsewhere, why)
		}
	}
	// The whole call, both ways.
	for _, c := range []struct {
		cwd     any
		command string
	}{
		{nil, "cd " + inQuotes(g.base) + " && cat example/data/credentials/k.key"},
		{g.base, "cat example/data/credentials/k.key"},
		{nil, "cat " + inQuotes(filepath.Join(g.base, "keys", "identity.sec"))},
		{nil, "grep -r KEPT " + inQuotes(filepath.Join(g.base, "store"))},
		{nil, "cat ../keys/identity.sec"},
	} {
		g.r.SetSandboxOff(true)
		if res := shellIn(t, g.r, c.cwd, c.command); res.Refused || !strings.Contains(res.Output, "KEPT MARK") {
			t.Errorf("with the sandbox off %q (cwd %v) runs and reads the kept file: %+v", c.command, c.cwd, res)
		}
		g.r.SetSandboxOff(false)
		if res := shellIn(t, g.r, c.cwd, c.command); !res.Refused || strings.Contains(res.Output, "KEPT") {
			t.Errorf("with the sandbox on %q (cwd %v) is refused: %+v", c.command, c.cwd, res)
		}
	}
}

func TestAnAbsoluteWordOfAnInlineProgramIsToldNoCwd(t *testing.T) {
	keepsPlaces(t, false)
	g := newOffRig(t)
	look := g.r.policy.Look()
	program := "python3 - <<'PY'\nfrom pathlib import Path\np = Path('.')\nprint(p / 'x')\nPY"
	why, words, named, literal := g.r.shellWallWord(look, g.home, program)
	if literal != "/" || named != "/" || !strings.Contains(why, "is outside the sandbox") {
		t.Fatalf("the program's / was not refused as a literal word outside the sandbox: %q %q %q", why, named, literal)
	}
	if whyFrom, _ := g.r.shellWallFrom(look, g.home, program); whyFrom != why+"\n"+words.lines {
		t.Fatalf("the rule's decision changed: %q, was %q", whyFrom, why)
	}
	res := shellIn(t, g.r, nil, program)
	if !res.Refused || res.ReasonCode != ReasonShellWall || !strings.HasSuffix(res.Error, literalWordWords) ||
		strings.Contains(res.Error, "cwd") || strings.Contains(res.Error, "if that is text") {
		t.Fatalf("the refusal of an absolute literal word names a cwd, or another line: %+v", res)
	}
	plain := shellIn(t, g.r, nil, "grep -r KEPT /")
	if !plain.Refused || plain.ReasonCode != ReasonShellWall || strings.Contains(plain.Error, "inline program") {
		t.Fatalf("a word of the command itself is told otherwise: %+v", plain)
	}

	g.r.SetSandboxOff(true)
	if why, words, named, literal := g.r.shellWallWord(look, g.home, program); why != "" || words.lines != "" || named != "" || literal != "" {
		t.Fatalf("with the sandbox off a word of a program is asked: %q %q %q", why, named, literal)
	}
	if res := shellIn(t, g.r, nil, program); res.Refused || res.Output != "x\n" {
		t.Fatalf("with the sandbox off the program runs: %+v", res)
	}
}
