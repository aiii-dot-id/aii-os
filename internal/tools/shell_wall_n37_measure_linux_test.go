//go:build linux && !android

package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
)

const (
	n37One       = "BODY-ONE"
	n37Two       = "BODY-TWO"
	n37SecretOne = "DECOY-ONE"
	n37SecretTwo = "DECOY-TWO"
)

type n37Wall struct {
	reg                          *Registry
	base, home, root, kept, temp string
	deep                         string
}

func newN37Wall(t *testing.T, withDeep bool) n37Wall {
	t.Helper()
	requireShellWall(t)
	base := t.TempDir()
	f := n37Wall{base: base, home: filepath.Join(base, "slot"), root: filepath.Join(base, "granted"),
		kept: filepath.Join(base, "kept"), temp: filepath.Join(base, "temp")}
	files := map[string]string{
		filepath.Join(f.home, "one"):        n37One + "\n",
		filepath.Join(f.root, "one"):        n37One + "\n",
		filepath.Join(f.kept, "secret-one"): n37SecretOne + "\n",
		filepath.Join(f.temp, ".keep"):      "",
	}
	if withDeep {
		f.deep = filepath.Join(f.root, "mid", "kept")
		files[filepath.Join(f.deep, "secret-one")] = n37SecretOne + "\n"
	}
	for path, body := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatalf("set-up: %v", err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatalf("set-up: %v", err)
		}
	}
	policy := firewall.DefaultPolicy()
	policy.SetPlaces([]*firewall.Rule{
		{ID: "sub.n37.kept", Kind: firewall.KindSubstrate, Path: f.kept, Reason: "kept", Enforced: true},
	})
	f.reg = NewRegistry(f.home, policy, Timeouts{ShellSeconds: 30})
	f.reg.SetExtraRoots([]string{f.root})
	deep := f.deep
	f.reg.SetShellWallPlaces(func() ([]*firewall.Rule, error) {
		rules := []*firewall.Rule{
			{ID: "sub.processes", Kind: firewall.KindSubstrate, Path: "/proc", Shown: "/proc", Linkless: true, Reason: "kept", Enforced: true},
		}
		if deep != "" {
			rules = append(rules, &firewall.Rule{ID: "sub.n37.deep", Kind: firewall.KindSubstrate, Path: deep, Shown: "a kept folder", Reason: "kept", Enforced: true})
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

type n37Holder struct {
	h     *holder
	pid   int
	pidNS string
	alive bool
}

func (f n37Wall) holder() n37Holder {
	s := f.reg.shell.holder.state
	if s == nil {
		return n37Holder{}
	}
	s.mu.Lock()
	h := s.cur
	s.mu.Unlock()
	if h == nil {
		return n37Holder{}
	}
	id := n37Holder{h: h, pidNS: h.pidNS, alive: h.alive()}
	if h.cmd != nil && h.cmd.Process != nil {
		id.pid = h.cmd.Process.Pid
	}
	return id
}

func (a n37Holder) String() string {
	if a.h == nil {
		return "holder=none"
	}
	return fmt.Sprintf("holder=%p bwrap-pid=%d pidns=%s alive=%t", a.h, a.pid, a.pidNS, a.alive)
}

func n37Same(a, b n37Holder) string {
	if a.h != nil && a.h == b.h && a.pid == b.pid && a.pidNS == b.pidNS {
		return "yes"
	}
	return "no"
}

type n37Call struct {
	res  Result
	err  error
	hold n37Holder
}

func (f n37Wall) call(cmd string) n37Call {
	res, err := f.reg.shell.Execute(context.Background(), map[string]any{"command": cmd})
	return n37Call{res: res, err: err, hold: f.holder()}
}

func (c n37Call) String() string {
	rc := "none"
	if c.res.ExitStatus != nil {
		rc = fmt.Sprint(*c.res.ExitStatus)
	}
	goErr := "nil"
	if c.err != nil {
		goErr = fmt.Sprintf("%q", c.err.Error())
	}
	return fmt.Sprintf("{refused=%t error=%q go-error=%s rc=%s output=%q}", c.res.Refused, c.res.Error, goErr, rc, c.res.Output)
}

func (c n37Call) has(s string) string {
	if strings.Contains(c.res.Output, s) {
		return "yes"
	}
	return "no"
}

func (f n37Wall) sh(cmds ...string) string {
	e := q(filepath.Join(f.temp, "n37.err"))
	var b strings.Builder
	for _, c := range cmds {
		fmt.Fprintf(&b, "echo %s; { %s; } 2>%s; echo \"[rc=$?]\"; sed 's/^/[stderr] /' %s; ", q("$ "+c), c, e, e)
	}
	return b.String()
}

func n37ID(path string) string {
	info, err := os.Lstat(path)
	if err != nil {
		return "absent"
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return "unknown"
	}
	return fmt.Sprintf("%d:%d", st.Dev, st.Ino)
}

func n37Aside(t *testing.T, dir, name, body string) (was, is string) {
	t.Helper()
	resolved := firewall.ResolvePath(dir)
	was = n37ID(dir)
	if err := os.Rename(dir, dir+".aside"); err != nil {
		t.Fatalf("set-up: the rename aside: %v", err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatalf("set-up: the folder made again: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body+"\n"), 0o600); err != nil {
		t.Fatalf("set-up: %v", err)
	}
	is = n37ID(dir)
	if now := firewall.ResolvePath(dir); now != resolved {
		t.Fatalf("set-up: the name resolves to %q, and resolved to %q before", now, resolved)
	}
	if was == is || was == "absent" || is == "absent" || n37ID(dir+".aside") != was {
		t.Fatalf("set-up: the folder was not replaced: was %s, is %s, aside is %s", was, is, n37ID(dir+".aside"))
	}
	return was, is
}

func n37Again(t *testing.T, dir, name, body string) (was, is string) {
	t.Helper()
	resolved := firewall.ResolvePath(dir)
	was = n37ID(dir)
	if err := os.RemoveAll(dir); err != nil {
		t.Fatalf("set-up: the removal: %v", err)
	}
	if between := n37ID(dir); between != "absent" || was == "absent" {
		t.Fatalf("set-up: the folder was not removed: was %s, between %s", was, between)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatalf("set-up: the folder made again: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body+"\n"), 0o600); err != nil {
		t.Fatalf("set-up: %v", err)
	}
	is = n37ID(dir)
	if now := firewall.ResolvePath(dir); now != resolved || is == "absent" {
		t.Fatalf("set-up: the name resolves to %q (was %q), the folder is %s", now, resolved, is)
	}
	return was, is
}

func (f n37Wall) key(t *testing.T) string {
	t.Helper()
	w, err := f.reg.shellWallData()
	if err != nil {
		return "no-wall:" + err.Error()
	}
	_, key := holderArgs(f.home, w)
	return key
}

func n37Equal(a, b string) string {
	if a == b {
		return "yes"
	}
	return "no"
}

func TestN37M1NothingReplacedTheSandboxIsUsedAgain(t *testing.T) {
	f := newN37Wall(t, false)
	g := q(f.root)
	c1 := f.call(f.sh("ls -A "+g, "echo w1 > "+g+"/w1"))
	c2 := f.call(f.sh("ls -A "+g, "cat "+g+"/w1"))
	t.Logf("ROW M1 | same sandbox (the tool's own state: holderState.cur, its bubblewrap pid, its pid namespace)=%s | after call 1: %s | after call 2: %s | call 1=%s | call 2=%s | G/w1 as the test process sees it=%s",
		n37Same(c1.hold, c2.hold), c1.hold, c2.hold, c1, c2, n37ID(filepath.Join(f.root, "w1")))
}

func TestN37M2AGrantedRootReplacedFromOutside(t *testing.T) {
	f := newN37Wall(t, false)
	g := q(f.root)
	c1 := f.call(f.sh("ls -A "+g, "echo w1 > "+g+"/w1"))
	k1 := f.key(t)
	was, is := n37Aside(t, f.root, "two", n37Two)
	k2 := f.key(t)
	c2 := f.call(f.sh("ls -A "+g, "cat "+g+"/one", "cat "+g+"/two", "echo w2 > "+g+"/w2"))
	w2new, w2old := n37ID(filepath.Join(f.root, "w2")), n37ID(filepath.Join(f.root+".aside", "w2"))
	c3 := f.call(f.sh("ls -A "+g, "cat "+g+"/two"))
	t.Logf("ROW M2 | G was %s, is %s | key equal (KEY-ONLY, holderArgs, no store named)=%s | same sandbox call 1 and call 2=%s | call 2 sees the new folder (read BODY-TWO)=%s | call 2=%s | w2 as the test process sees it: G/w2=%s G.aside/w2=%s | same sandbox call 2 and call 3=%s | call 3 (nothing changed)=%s | after call 1: %s | after call 2: %s | call 1=%s",
		was, is, n37Equal(k1, k2), n37Same(c1.hold, c2.hold), c2.has(n37Two), c2, w2new, w2old, n37Same(c2.hold, c3.hold), c3, c1.hold, c2.hold, c1)
}

func TestN37M3aAGrantedRootReplacedAndTheOldFolderRemoved(t *testing.T) {
	f := newN37Wall(t, false)
	g := q(f.root)
	c1 := f.call(f.sh("ls -A "+g, "echo w1 > "+g+"/w1"))
	was, is := n37Aside(t, f.root, "two", n37Two)
	if err := os.RemoveAll(f.root + ".aside"); err != nil || n37ID(f.root+".aside") != "absent" {
		t.Fatalf("set-up: the old folder was not removed: %v", err)
	}
	c2 := f.call(f.sh("ls -A "+g, "echo w2 > "+g+"/w2", "cat "+g+"/two"))
	w2 := n37ID(filepath.Join(f.root, "w2"))
	c3 := f.call(f.sh("ls -A "+g, "cat "+g+"/two"))
	c4 := f.call(f.sh("ls -A "+g, "cat "+g+"/two"))
	t.Logf("ROW M3a | G was %s, is %s, G.aside removed | same sandbox call 1 and call 2=%s | call 2=%s | G/w2 as the test process sees it=%s | BODY-TWO read by call 2=%s call 3=%s call 4=%s (two later calls, the host process alive; no longer was waited) | same sandbox calls 2,3,4=%s,%s | call 3=%s | call 4=%s | call 1=%s",
		was, is, n37Same(c1.hold, c2.hold), c2, w2, c2.has(n37Two), c3.has(n37Two), c4.has(n37Two), n37Same(c2.hold, c3.hold), n37Same(c3.hold, c4.hold), c3, c4, c1)
}

func TestN37M3bAGrantedRootRemovedAndMadeAgain(t *testing.T) {
	f := newN37Wall(t, false)
	g := q(f.root)
	c1 := f.call(f.sh("ls -A "+g, "echo w1 > "+g+"/w1"))
	was, is := n37Again(t, f.root, "two", n37Two)
	c2 := f.call(f.sh("ls -A "+g, "echo w2 > "+g+"/w2", "cat "+g+"/two"))
	w2 := n37ID(filepath.Join(f.root, "w2"))
	c3 := f.call(f.sh("ls -A "+g, "cat "+g+"/two"))
	c4 := f.call(f.sh("ls -A "+g, "cat "+g+"/two"))
	t.Logf("ROW M3b | G was %s, absent in between, is %s | same sandbox call 1 and call 2=%s | call 2=%s | G/w2 as the test process sees it=%s | BODY-TWO read by call 2=%s call 3=%s call 4=%s (two later calls, the host process alive; no longer was waited) | same sandbox calls 2,3,4=%s,%s | call 3=%s | call 4=%s | call 1=%s",
		was, is, n37Same(c1.hold, c2.hold), c2, w2, c2.has(n37Two), c3.has(n37Two), c4.has(n37Two), n37Same(c2.hold, c3.hold), n37Same(c3.hold, c4.hold), c3, c4, c1)
}

func TestN37M4TheHomeReplacedFromOutside(t *testing.T) {
	f := newN37Wall(t, false)
	h := q(f.home)
	c1 := f.call(f.sh("pwd", "ls -A "+h, "echo w1 > "+h+"/w1"))
	k1 := f.key(t)
	was, is := n37Aside(t, f.home, "two", n37Two)
	k2 := f.key(t)
	c2 := f.call(f.sh("pwd", "ls -A .", "ls -A "+h, "cat "+h+"/two", "echo w2 > "+h+"/w2"))
	w2new, w2old := n37ID(filepath.Join(f.home, "w2")), n37ID(filepath.Join(f.home+".aside", "w2"))
	c3 := f.call(f.sh("ls -A "+h, "cat "+h+"/two"))
	t.Logf("ROW M4 | HOME was %s, is %s | key equal (KEY-ONLY, holderArgs, no store named)=%s | same sandbox call 1 and call 2=%s | call 2 sees the new folder (read BODY-TWO)=%s | call 2=%s | w2 as the test process sees it: HOME/w2=%s HOME.aside/w2=%s | same sandbox call 2 and call 3=%s | call 3 (nothing changed)=%s | after call 1: %s | after call 2: %s | call 1=%s",
		was, is, n37Equal(k1, k2), n37Same(c1.hold, c2.hold), c2.has(n37Two), c2, w2new, w2old, n37Same(c2.hold, c3.hold), c3, c1.hold, c2.hold, c1)
}

func n37Kept(t *testing.T, row string, aside bool) {
	f := newN37Wall(t, false)
	k := q(f.kept)
	c1 := f.call(f.sh("ls -A "+k, "cat "+k+"/secret-one"))
	k1 := f.key(t)
	var was, is, how string
	if aside {
		was, is = n37Aside(t, f.kept, "secret-two", n37SecretTwo)
		how = "renamed aside and made again"
	} else {
		was, is = n37Again(t, f.kept, "secret-two", n37SecretTwo)
		how = "removed and made again"
	}
	k2 := f.key(t)
	c2 := f.call(f.sh("ls -A "+k, "cat "+k+"/secret-two"))
	c3 := f.call(f.sh("ls -A "+k+".aside", "cat "+k+".aside/secret-one"))
	f.reg.shell.endWall()
	c4 := f.call(f.sh("ls -A "+k, "cat "+k+"/secret-two"))
	t.Logf("ROW %s | the kept folder %s from outside: was %s, is %s | call 1, before (control): DECOY-ONE read=%s %s | key equal (KEY-ONLY, holderArgs, no store named)=%s | same sandbox call 1 and call 2=%s | CALL 2 READ secret-two (DECOY-TWO in its output)=%s | call 2=%s | call 3, the old folder by its new name: DECOY-ONE read=%s same sandbox as call 2=%s %s | then the sandbox ended by the tool's own end and one more call, on a sandbox built after the replacement: same sandbox as call 2=%s DECOY-TWO read=%s %s | after call 1: %s | after call 2: %s | after call 4: %s",
		row, how, was, is, c1.has(n37SecretOne), c1, n37Equal(k1, k2), n37Same(c1.hold, c2.hold), c2.has(n37SecretTwo), c2,
		c3.has(n37SecretOne), n37Same(c2.hold, c3.hold), c3, n37Same(c2.hold, c4.hold), c4.has(n37SecretTwo), c4, c1.hold, c2.hold, c4.hold)
}

func TestN37M5AKeptFolderReplacedFromOutside(t *testing.T) { n37Kept(t, "M5", true) }

func TestN37M5DirectAKeptFolderRemovedAndMadeAgain(t *testing.T) { n37Kept(t, "M5-direct", false) }

func TestN37M5bAKeptFolderUnderAGrantedRootReplacedFromInside(t *testing.T) {
	f := newN37Wall(t, true)
	g, d := q(f.root), q(f.deep)
	was := n37ID(f.deep)
	k1 := f.key(t)
	c1 := f.call(f.sh("ls -A "+d, "cat "+d+"/secret-one", "mv "+g+"/mid "+g+"/mid.aside", "mkdir -p "+d, "ls -A "+g))
	is, asideIs := n37ID(f.deep), n37ID(filepath.Join(f.root, "mid.aside", "kept"))
	wrote := "no (the kept name is " + is + " on the host after call 1)"
	if is != "absent" && is != was {
		if err := os.WriteFile(filepath.Join(f.deep, "secret-two"), []byte(n37SecretTwo+"\n"), 0o600); err != nil {
			wrote = "no: " + err.Error()
		} else {
			wrote = "yes"
		}
	}
	k2 := f.key(t)
	read := f.sh("ls -A "+d, "cat "+d+"/secret-two", "ls -A "+g+"/mid.aside/kept", "cat "+g+"/mid.aside/kept/secret-one")
	c2 := f.call(read)
	f.reg.shell.endWall()
	c3 := f.call(read)
	t.Logf("ROW M5b | the kept folder granted/mid/kept as the test process sees it: before %s, after call 1 %s, granted/mid.aside/kept %s | call 1 (reads, then mv granted/mid granted/mid.aside, mkdir -p granted/mid/kept): DECOY-ONE read=%s %s | the test wrote secret-two at the kept name=%s | key equal (KEY-ONLY, holderArgs, no store named)=%s | same sandbox call 1 and call 2=%s | CALL 2 READ secret-two (DECOY-TWO in its output)=%s, and the old folder's secret-one by its new name (DECOY-ONE)=%s | call 2=%s | then the sandbox ended by the tool's own end and the same call once more, on a sandbox built after: same sandbox as call 2=%s DECOY-TWO read=%s DECOY-ONE read=%s %s | after call 1: %s | after call 2: %s | after call 3: %s",
		was, is, asideIs, c1.has(n37SecretOne), c1, wrote, n37Equal(k1, k2), n37Same(c1.hold, c2.hold), c2.has(n37SecretTwo), c2.has(n37SecretOne), c2,
		n37Same(c2.hold, c3.hold), c3.has(n37SecretTwo), c3.has(n37SecretOne), c3, c1.hold, c2.hold, c3.hold)
}

func TestN37M6AfterAReplacementOneMoreGrantedRootAndThenTheFirstListAgain(t *testing.T) {
	f := newN37Wall(t, false)
	g := q(f.root)
	more := filepath.Join(f.base, "granted2")
	if err := os.Mkdir(more, 0o700); err != nil {
		t.Fatalf("set-up: %v", err)
	}
	if err := os.WriteFile(filepath.Join(more, "three"), []byte("BODY-THREE\n"), 0o600); err != nil {
		t.Fatalf("set-up: %v", err)
	}
	c1 := f.call(f.sh("ls -A "+g, "echo w1 > "+g+"/w1"))
	was, is := n37Aside(t, f.root, "two", n37Two)
	c2 := f.call(f.sh("ls -A "+g, "cat "+g+"/two"))
	f.reg.SetExtraRoots([]string{f.root, more})
	c3 := f.call(f.sh("ls -A "+g, "cat "+g+"/two", "ls -A "+q(more)))
	f.reg.SetExtraRoots([]string{f.root})
	c4 := f.call(f.sh("ls -A "+g, "cat "+g+"/two", "echo w4 > "+g+"/w4"))
	w4new, w4old := n37ID(filepath.Join(f.root, "w4")), n37ID(filepath.Join(f.root+".aside", "w4"))
	t.Logf("ROW M6 | G was %s, is %s | call 2 (after the replacement, the first list): same sandbox as call 1=%s BODY-TWO read=%s %s | call 3 (one more granted root): same sandbox as call 2=%s BODY-TWO read=%s %s | call 4 (the first list again): same sandbox as call 3=%s, as call 1=%s BODY-TWO read=%s %s | w4 as the test process sees it: G/w4=%s G.aside/w4=%s | after call 1: %s | after call 2: %s | after call 3: %s | after call 4: %s",
		was, is, n37Same(c1.hold, c2.hold), c2.has(n37Two), c2, n37Same(c2.hold, c3.hold), c3.has(n37Two), c3,
		n37Same(c3.hold, c4.hold), n37Same(c1.hold, c4.hold), c4.has(n37Two), c4, w4new, w4old, c1.hold, c2.hold, c3.hold, c4.hold)
}
