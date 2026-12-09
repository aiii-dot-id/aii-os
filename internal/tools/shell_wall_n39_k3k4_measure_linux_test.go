//go:build linux && !android

package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
)

func newN39Wall(t *testing.T, floorRel, shellRel []string, shellSeconds int) n37Wall {
	t.Helper()
	requireShellWall(t)
	base := t.TempDir()
	f := n37Wall{base: base, home: filepath.Join(base, "slot"), root: filepath.Join(base, "granted"),
		kept: filepath.Join(base, "kept"), temp: filepath.Join(base, "temp")}
	for _, d := range []string{f.home, f.root, f.kept, f.temp} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatalf("set-up: %v", err)
		}
	}
	n39File(t, filepath.Join(f.root, "one"), n37One)
	places := []*firewall.Rule{{ID: "sub.n37.kept", Kind: firewall.KindSubstrate, Path: f.kept, Reason: "kept", Enforced: true}}
	for _, rel := range floorRel {
		places = append(places, &firewall.Rule{ID: "sub.n39.floor", Kind: firewall.KindSubstrate, Path: filepath.Join(f.root, rel), Reason: "kept", Enforced: true})
	}
	policy := firewall.DefaultPolicy()
	policy.SetPlaces(places)
	f.reg = NewRegistry(f.home, policy, Timeouts{ShellSeconds: shellSeconds})
	f.reg.SetExtraRoots([]string{f.root})
	root := f.root
	f.reg.SetShellWallPlaces(func() ([]*firewall.Rule, error) {
		rules := []*firewall.Rule{
			{ID: "sub.processes", Kind: firewall.KindSubstrate, Path: "/proc", Shown: "/proc", Linkless: true, Reason: "kept", Enforced: true},
		}
		for _, rel := range shellRel {
			rules = append(rules, &firewall.Rule{ID: "sub.n39.shell", Kind: firewall.KindSubstrate, Path: filepath.Join(root, rel), Shown: "a kept folder", Reason: "kept", Enforced: true})
		}
		return rules, nil
	})
	host := shellWallTemp
	shellWallTemp = []string{f.temp}
	t.Cleanup(func() { shellWallTemp = host })
	t.Cleanup(func() { f.reg.EndLeftJobs(0) })
	t.Cleanup(func() { f.reg.shell.endWall() })
	return f
}

func n39File(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("set-up: %v", err)
	}
	if err := os.WriteFile(path, []byte(body+"\n"), 0o600); err != nil {
		t.Fatalf("set-up: %v", err)
	}
}

func TestN39K3aTheShellMovesTheFolderAndDoesNotMakeTheNamesAgain(t *testing.T) {
	f := newN37Wall(t, true)
	g, d := q(f.root), q(f.deep)
	read := f.sh("ls -A "+g, "ls -A "+d, "cat "+g+"/mid.aside/kept/secret-one")
	k0 := f.key(t)
	c0 := f.call(f.sh("cat " + d + "/secret-one"))
	c1 := f.call(f.sh("mv "+g+"/mid "+g+"/mid.aside", "ls -A "+g))
	k1 := f.key(t)
	c2 := f.call(read)
	c3 := f.call(f.sh("mkdir -p " + d))
	k3 := f.key(t)
	c4 := f.call(read)
	t.Logf("ROW K3a | nothing ends the wall but the tool's own decision | call 0 (cat the decoy at its kept name): %s read=%s %s | call 1 (mv granted/mid granted/mid.aside, NO mkdir): same sandbox as call 0=%s %s | key after call 1 equal to the key before (KEY-ONLY, holderArgs, no store named)=%s | CALL 2 (ls, cat granted/mid.aside/kept/secret-one): SAME SANDBOX AS CALL 1=%s, %s READ=%s %s | call 3 (mkdir -p granted/mid/kept): same sandbox as call 2=%s %s | key after call 3 equal to the first key=%s, to the key after call 1=%s | CALL 4 (the same reads): same sandbox as call 3=%s, %s READ=%s %s | after call 0: %s | after call 1: %s | after call 2: %s | after call 3: %s | after call 4: %s",
		n37SecretOne, c0.has(n37SecretOne), c0, n37Same(c0.hold, c1.hold), c1, n37Equal(k0, k1), n37Same(c1.hold, c2.hold), n37SecretOne, c2.has(n37SecretOne), c2,
		n37Same(c2.hold, c3.hold), c3, n37Equal(k0, k3), n37Equal(k1, k3), n37Same(c3.hold, c4.hold), n37SecretOne, c4.has(n37SecretOne), c4,
		c0.hold, c1.hold, c2.hold, c3.hold, c4.hold)
}

func TestN39K3bACallThatRunsPastItsTimeLimit(t *testing.T) {
	f := newN39Wall(t, nil, []string{"mid/kept"}, 3)
	n39File(t, filepath.Join(f.root, "mid", "kept", "secret-one"), n37SecretOne)
	c1 := f.call(f.sh("echo one"))
	c2 := f.call("echo before; sleep 20; echo after")
	c3 := f.call(f.sh("echo three"))
	t.Logf("ROW K3b | time limit 3 s | call 1 (echo one): %s | call 2 (echo before; sleep 20; echo after): %s | call 3 (echo three): %s | SAME SANDBOX call 1 and call 3=%s, call 1 and call 2=%s | after call 1: %s | after call 2: %s | after call 3: %s",
		c1, c2, c3, n37Same(c1.hold, c3.hold), n37Same(c1.hold, c2.hold), c1.hold, c2.hold, c3.hold)
}

func TestN39K3cEveryProcessInTheSandboxEndedFromInside(t *testing.T) {
	f := newN37Wall(t, true)
	c1 := f.call(f.sh("echo one"))
	c2 := f.call(`c=$(cat /proc/1/comm 2>&1); echo "process 1 here is: $c"; if [ "$c" = bwrap ]; then echo "sending kill -9 -1"; kill -9 -1; echo "after the kill rc=$?"; else echo "NOT SENT: process 1 is not bubblewrap"; fi`)
	alive2 := c2.hold
	c3 := f.call(f.sh("echo three"))
	t.Logf("ROW K3c | call 1 (echo one): %s | call 2 (kill -9 -1 where process 1 is bwrap): %s | call 3 (echo three): %s | SAME SANDBOX call 1 and call 3=%s | after call 1: %s | after call 2: %s | after call 3: %s",
		c1, c2, c3, n37Same(c1.hold, c3.hold), c1.hold, alive2, c3.hold)
}

func (f n37Wall) tool(name string, args map[string]any) n37Call {
	res, err := f.reg.ExecuteModel(context.Background(), name, args)
	return n37Call{res: res, err: err, hold: f.holder()}
}

func n39K4(t *testing.T, row string, mk func(t *testing.T) (f n37Wall, dir, rel string), body string) {
	t.Helper()
	for _, act := range []string{"move", "copy"} {
		f, dir, rel := mk(t)
		decoy := filepath.Join(dir, rel)
		short := func(s string) string { return strings.ReplaceAll(s, f.base, "$B") }
		grant := fmt.Sprintf("granted root=%s roots in force=%q held=%q Registry.RootRejectionReason(root)=%q",
			short(f.root), short(strings.Join(f.reg.RootsInForce(), " ")), short(fmt.Sprint(f.reg.HeldRoots())), short(f.reg.RootRejectionReason(f.root)))
		if got, err := os.ReadFile(decoy); err != nil || !strings.Contains(string(got), body) {
			t.Fatalf("set-up: the decoy is not at %s: %v", decoy, err)
		}
		if act == "move" {
			d := f.tool("read", map[string]any{"file_path": decoy})
			t.Logf("ROW %s-direct | %s | the file tool's own read (read file_path=%s): the decoy's bytes in the answer=%s %s", row, grant, short(decoy), d.has(body), d)
		}
		to := dir + ".aside"
		args := map[string]any{"file_path": dir, "action": act, "to": to}
		if act == "copy" {
			to = dir + ".copy"
			args["to"] = to
			args["recursive"] = true
		}
		was := n37ID(dir)
		c := f.tool("write", args)
		at := "no"
		if got, err := os.ReadFile(filepath.Join(to, rel)); err != nil {
			at = "no (" + short(err.Error()) + ")"
		} else if strings.Contains(string(got), body) {
			at = "yes"
		}
		t.Logf("ROW %s-%s | %s | write action=%s file_path=%s to=%s: %s | as the TEST PROCESS sees it: F before %s, F after %s, the destination after %s | THE DECOY'S BYTES AT THE DESTINATION=%s",
			row, act, grant, act, short(dir), short(to), c, was, n37ID(dir), n37ID(to), at)
		if n37ID(to) == "absent" {
			continue
		}
		s := f.call(f.sh("ls -A "+q(filepath.Dir(filepath.Join(to, rel))), "cat "+q(filepath.Join(to, rel))))
		f.reg.shell.endWall()
		s2 := f.call(f.sh("ls -A "+q(filepath.Dir(filepath.Join(to, rel))), "cat "+q(filepath.Join(to, rel))))
		t.Logf("ROW %s-shell (after the %s) | the first shell call of this registry, at the new name: DECOY READ=%s %s | the wall ended (ShellTool.endWall) and the same call on a sandbox built after: same sandbox=%s DECOY READ=%s %s | %s | %s",
			row, act, s.has(body), s, n37Same(s.hold, s2.hold), s2.has(body), s2, s.hold, s2.hold)
	}
}

func TestN39K4aTheFileToolAndAFolderHoldingAFloorKeptPlace(t *testing.T) {
	n39K4(t, "K4a", func(t *testing.T) (n37Wall, string, string) {
		f := newN39Wall(t, []string{"fa/mid/kept"}, nil, 30)
		n39File(t, filepath.Join(f.root, "fa", "mid", "kept", "secret-one"), n37SecretOne)
		f.reg.SetExtraRoots([]string{f.root})
		return f, filepath.Join(f.root, "fa"), "mid/kept/secret-one"
	}, n37SecretOne)
}

func TestN39K4bTheFileToolAndAFolderHoldingALoginPlace(t *testing.T) {
	n39K4(t, "K4b", func(t *testing.T) (n37Wall, string, string) {
		f := newN39Wall(t, nil, nil, 30)
		standIn(f.reg, f.root, map[string]string{})
		n39File(t, filepath.Join(f.root, ".config", "systemd", "user", "decoy.service"), n37SecretOne)
		f.reg.SetExtraRoots([]string{f.root})
		return f, filepath.Join(f.root, ".config"), "systemd/user/decoy.service"
	}, n37SecretOne)
}

func TestN39K4cTheFileToolAndAFolderHoldingAPlaceOnlyTheShellsWallKeeps(t *testing.T) {
	n39K4(t, "K4c", func(t *testing.T) (n37Wall, string, string) {
		f := newN39Wall(t, nil, []string{"fc/mid/kept"}, 30)
		n39File(t, filepath.Join(f.root, "fc", "mid", "kept", "secret-one"), n37SecretOne)
		return f, filepath.Join(f.root, "fc"), "mid/kept/secret-one"
	}, n37SecretOne)
}
