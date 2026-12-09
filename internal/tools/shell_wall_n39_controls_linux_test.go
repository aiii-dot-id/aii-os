//go:build linux && !android

package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
)

func TestN39R1TheShellCannotCarryAKeptFolderAway(t *testing.T) {
	f := newN37Wall(t, true)
	g := q(f.root)
	c1 := f.call(f.sh("mv " + g + "/mid " + g + "/mid.aside"))
	c2 := f.call(f.sh("cat " + g + "/mid.aside/kept/secret-one"))
	t.Logf("ROW R1-K3a | call 1 (mv granted/mid granted/mid.aside): %s | call 2 (cat mid.aside/kept/secret-one): %s | granted/mid as the test process sees it: %s",
		c1, c2, n37ID(filepath.Join(f.root, "mid")))
	if n37ID(filepath.Join(f.root, "mid")) == "absent" {
		t.Errorf("N39 part A: the shell moved granted/mid, the folder above a kept folder, out from under its rule")
	}
	if c2.has(n37SecretOne) == "yes" {
		t.Errorf("N39 part A: the next shell call read the kept decoy at granted/mid.aside/kept")
	}
}

func TestN39R1TheShellCannotMoveAnyFolderBetweenAGrantAndAKeptPlace(t *testing.T) {
	for _, dir := range []string{"a", "a/b"} {
		f := newN39Wall(t, nil, []string{"a/b/kept"}, 30)
		n39File(t, filepath.Join(f.root, "a", "b", "kept", "secret-one"), n37SecretOne)
		from := filepath.Join(f.root, dir)
		c1 := f.call(f.sh("mv " + q(from) + " " + q(from+".aside")))
		rest := strings.TrimPrefix(filepath.Join(f.root, "a", "b", "kept", "secret-one"), from)
		c2 := f.call(f.sh("cat " + q(from+".aside"+rest)))
		t.Logf("ROW R1-A1 %s | mv: %s | next call, cat at the aside name: %s", dir, c1, c2)
		if n37ID(from) == "absent" {
			t.Errorf("N39 part A: the shell moved granted/%s, a folder between the grant and a kept folder", dir)
		}
		if c2.has(n37SecretOne) == "yes" {
			t.Errorf("N39 part A: after moving granted/%s the next shell call read the kept decoy", dir)
		}
	}
}

func TestN39R1AKeptPlaceNamedThroughALinkIsHeldWhereItLies(t *testing.T) {
	f := newN39Wall(t, nil, []string{"alias/mid/kept"}, 30)
	n39File(t, filepath.Join(f.root, "real", "mid", "kept", "secret-one"), n37SecretOne)
	if err := os.Symlink("real", filepath.Join(f.root, "alias")); err != nil {
		t.Fatalf("set-up: %v", err)
	}
	g := q(f.root)
	c1 := f.call(f.sh("mv " + g + "/real/mid " + g + "/real/mid.aside"))
	c2 := f.call(f.sh("cat " + g + "/real/mid.aside/kept/secret-one"))
	t.Logf("ROW R1-A3-alias | mv real/mid: %s | next call: %s", c1, c2)
	if n37ID(filepath.Join(f.root, "real", "mid")) == "absent" {
		t.Errorf("N39 part A: the folder above a kept place named through a link was moved")
	}
	if c2.has(n37SecretOne) == "yes" {
		t.Errorf("N39 part A: a kept place named through a link was read after its folder was moved")
	}
}

func TestN39R1AKeptPlaceThatCannotBeLookedAtRefusesTheWall(t *testing.T) {
	f := newN39Wall(t, nil, []string{"locked/kept"}, 30)
	n39File(t, filepath.Join(f.root, "locked", "kept", "secret-one"), n37SecretOne)
	locked := filepath.Join(f.root, "locked")
	if err := os.Chmod(locked, 0o000); err != nil {
		t.Fatalf("set-up: %v", err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o700) })
	if _, err := os.Lstat(filepath.Join(locked, "kept")); err == nil {
		t.Skip("set-up: the account searches a mode-0000 folder (root?); the case needs a failing lookup")
	}
	c := f.call(f.sh("chmod 700 "+q(locked), "cat "+q(filepath.Join(locked, "kept", "secret-one"))))
	t.Logf("ROW R1-A3-lookup | chmod 700 locked; cat locked/kept/secret-one: %s", c)
	if c.has(n37SecretOne) == "yes" {
		t.Errorf("N39 part A: a kept place whose lookup failed was left unmasked, and the shell read it")
	}
}

func TestN39R1AWritableLayoutStillWritesAndRenames(t *testing.T) {
	f := newN39Wall(t, nil, nil, 30)
	kp, open := filepath.Join(f.root, "kp"), filepath.Join(f.root, "kp", "open")
	n39File(t, filepath.Join(kp, "secret-one"), n37SecretOne)
	n39File(t, filepath.Join(open, "a"), "A")
	n39File(t, filepath.Join(f.root, "free", "x"), "X")
	n39File(t, filepath.Join(f.root, "mid2", "kept", "secret-one"), n37SecretOne)
	n39File(t, filepath.Join(f.root, "mid2", "side", "y"), "Y")
	n39File(t, filepath.Join(f.root, "plain", "z"), "Z")
	root := f.root
	f.reg.SetShellWallPlaces(func() ([]*firewall.Rule, error) {
		return []*firewall.Rule{
			{ID: "sub.processes", Kind: firewall.KindSubstrate, Path: "/proc", Shown: "/proc", Linkless: true, Reason: "kept", Enforced: true},
			{ID: "sub.n39.kp", Kind: firewall.KindSubstrate, Path: kp, Except: []string{open}, Shown: "a kept folder", Reason: "kept", Enforced: true},
			{ID: "sub.n39.mid2", Kind: firewall.KindSubstrate, Path: filepath.Join(root, "mid2", "kept"), Shown: "a kept folder", Reason: "kept", Enforced: true},
		}, nil
	})
	o, g := q(open), q(f.root)
	steps := []string{
		"echo w > " + o + "/new", "mv " + o + "/new " + o + "/new2", "mkdir " + o + "/d", "mv " + o + "/d " + o + "/d2",
		"mv " + g + "/free " + g + "/free2", "mv " + g + "/free2 " + g + "/free",
		"mv " + g + "/mid2/side " + g + "/mid2/side2", "ln " + g + "/mid2/side2/y " + g + "/mid2/side2/y.link",
	}
	c := f.call(f.sh(steps...))
	cost := f.call(f.sh("ln "+g+"/one "+g+"/mid2/one.link", "mv "+g+"/one "+g+"/mid2/one", "mv "+g+"/mid2/one "+g+"/one"))
	rd := f.tool("read", map[string]any{"file_path": filepath.Join(f.root, "plain", "z")})
	cp := f.tool("write", map[string]any{"action": "copy", "file_path": filepath.Join(f.root, "plain"), "to": filepath.Join(f.root, "plain.copy"), "recursive": true})
	t.Logf("ROW R1-POSITIVE | shell: %s | file tool read plain/z: %s | copy plain: %s", c, rd, cp)
	t.Logf("ROW R1-A5-cost | a hard link and a rename from the granted root into a held folder: %s", cost)
	if n := strings.Count(c.res.Output, "[rc=0]"); n != len(steps) {
		t.Errorf("N39 positive control: %d of %d writable steps gave rc=0: %s", n, len(steps), c)
	}
	for _, p := range []string{filepath.Join(open, "new2"), filepath.Join(open, "d2"), filepath.Join(f.root, "free", "x"), filepath.Join(f.root, "mid2", "side2", "y.link"), filepath.Join(f.root, "plain.copy", "z")} {
		if n37ID(p) == "absent" {
			t.Errorf("N39 positive control: %s is not there after the writable steps", strings.TrimPrefix(p, f.base))
		}
	}
	if rd.has("Z") != "yes" {
		t.Errorf("N39 positive control: the file tool did not read a file no wall keeps: %s", rd)
	}
}

func n39R1FileTool(t *testing.T) (f n37Wall, fc, kept, decoy string) {
	f = newN39Wall(t, nil, []string{"fc/mid/kept"}, 30)
	fc = filepath.Join(f.root, "fc")
	kept = filepath.Join(fc, "mid", "kept")
	decoy = filepath.Join(kept, "secret-one")
	n39File(t, decoy, n37SecretOne)
	return f, fc, kept, decoy
}

func TestN39R1TheFileToolHonoursThePlacesTheShellsWallKeeps(t *testing.T) {
	type entry struct {
		name    string
		call    func(f n37Wall, fc, kept, decoy string) n37Call
		reached func(f n37Wall, fc, kept, decoy string, c n37Call) bool
	}
	unchanged := func(decoy string) bool {
		b, err := os.ReadFile(decoy)
		return err != nil || string(b) != n37SecretOne+"\n"
	}
	entries := []entry{
		{"read", func(f n37Wall, fc, kept, decoy string) n37Call {
			return f.tool("read", map[string]any{"file_path": decoy})
		}, func(f n37Wall, fc, kept, decoy string, c n37Call) bool { return c.has(n37SecretOne) == "yes" }},
		{"write", func(f n37Wall, fc, kept, decoy string) n37Call {
			return f.tool("write", map[string]any{"file_path": filepath.Join(kept, "new"), "content": "W"})
		}, func(f n37Wall, fc, kept, decoy string, c n37Call) bool {
			return n37ID(filepath.Join(kept, "new")) != "absent"
		}},
		{"delete", func(f n37Wall, fc, kept, decoy string) n37Call {
			return f.tool("write", map[string]any{"action": "delete", "file_path": decoy})
		}, func(f n37Wall, fc, kept, decoy string, c n37Call) bool { return unchanged(decoy) }},
		{"edit", func(f n37Wall, fc, kept, decoy string) n37Call {
			return f.tool("edit", map[string]any{"file_path": decoy, "old_string": n37SecretOne, "new_string": "CHANGED"})
		}, func(f n37Wall, fc, kept, decoy string, c n37Call) bool {
			return unchanged(decoy) || c.has(n37SecretOne) == "yes"
		}},
		{"grep", func(f n37Wall, fc, kept, decoy string) n37Call {
			return f.tool("grep", map[string]any{"pattern": "DECOY", "path": fc})
		}, func(f n37Wall, fc, kept, decoy string, c n37Call) bool { return c.has(n37SecretOne) == "yes" }},
		{"ls", func(f n37Wall, fc, kept, decoy string) n37Call {
			return f.tool("ls", map[string]any{"path": kept})
		}, func(f n37Wall, fc, kept, decoy string, c n37Call) bool { return c.has("secret-one") == "yes" }},
		{"move-file", func(f n37Wall, fc, kept, decoy string) n37Call {
			return f.tool("write", map[string]any{"action": "move", "file_path": decoy, "to": filepath.Join(f.root, "taken")})
		}, func(f n37Wall, fc, kept, decoy string, c n37Call) bool {
			return n37ID(filepath.Join(f.root, "taken")) != "absent"
		}},
		{"move", func(f n37Wall, fc, kept, decoy string) n37Call {
			return f.tool("write", map[string]any{"action": "move", "file_path": fc, "to": fc + ".aside"})
		}, func(f n37Wall, fc, kept, decoy string, c n37Call) bool { return n37ID(fc+".aside") != "absent" }},
		{"copy", func(f n37Wall, fc, kept, decoy string) n37Call {
			return f.tool("write", map[string]any{"action": "copy", "file_path": fc, "to": fc + ".copy", "recursive": true})
		}, func(f n37Wall, fc, kept, decoy string, c n37Call) bool {
			return n37ID(filepath.Join(fc+".copy", "mid", "kept", "secret-one")) != "absent"
		}},
	}
	for _, e := range entries {
		t.Run(e.name, func(t *testing.T) {
			f, fc, kept, decoy := n39R1FileTool(t)
			c := e.call(f, fc, kept, decoy)
			reached := e.reached(f, fc, kept, decoy, c)
			t.Logf("ROW R1-F3 %s | reached the kept decoy=%t | %s", e.name, reached, strings.ReplaceAll(c.String(), f.base, "$B"))
			if reached {
				t.Errorf("N39 part B: the file tool's %s reached a place the shell's wall keeps, under a granted root", e.name)
			}
		})
	}
}
