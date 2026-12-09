//go:build linux && !android

package tools

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	golog "log"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

type storeParents struct {
	t *testing.T
	f linuxWall
	h string
}

func newStoreParents(t *testing.T) *storeParents {
	t.Helper()
	f := newLinuxWall(t)
	h, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.reg.SetExtraRoots([]string{h})
	f.accountAt(t, h)
	return &storeParents{t: t, f: f, h: h}
}

func spToken(t *testing.T, label string) string {
	t.Helper()
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return "N31-DECOY-" + label + "-" + hex.EncodeToString(b)
}

func spThere(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func (p *storeParents) clip(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, p.h, "$H"), p.f.home, "$I")
	if len(s) > 240 {
		s = s[:240]
	}
	return strconv.Quote(strings.Join(strings.Fields(s), " "))
}

func (p *storeParents) run(cmd string) (rc, out string) {
	res, err := p.f.reg.shell.Execute(context.Background(), map[string]any{"command": cmd})
	switch {
	case err != nil:
		return "tool-error", err.Error()
	case res.Refused:
		return "refused-by-the-tool", res.Error + " " + res.Output
	case res.ExitStatus == nil:
		return "none", res.Output + " " + res.Error
	}
	return strconv.Itoa(*res.ExitStatus), res.Output
}

func (p *storeParents) read(id, path, token string) bool {
	p.t.Helper()
	rc, out := p.run("cat " + q(path))
	got := strings.Contains(out, token)
	p.t.Logf("N31_ROW %s cat %s: rc=%s token_read=%t file_there=%t out=%s", id, p.clip(path), rc, got, spThere(path), p.clip(out))
	return got
}

func (p *storeParents) moveRefused(id, from, to string) bool {
	p.t.Helper()
	rc, out := p.run("mv " + q(from) + " " + q(to))
	n, err := strconv.Atoi(rc)
	refused := err == nil && n != 0 && spThere(from) && !spThere(to)
	p.t.Logf("N31_ROW %s mv %s %s: rc=%s old_there=%t new_there=%t refused=%t out=%s", id, p.clip(from), p.clip(to), rc, spThere(from), spThere(to), refused, p.clip(out))
	return refused
}

func (p *storeParents) controls(stores map[string]string) {
	p.t.Helper()
	plain := spToken(p.t, "plain")
	decoy(p.t, filepath.Join(p.h, "plain", "decoy"), plain)
	if !p.read("R0", filepath.Join(p.h, "plain", "decoy"), plain) {
		p.t.Fatalf("CONTROL R0: the reader did not read a decoy that is not a store, so no token_read=false row says the wall hid anything")
	}
	for path, token := range stores {
		if !spThere(path) {
			p.t.Fatalf("FIXTURE: the decoy %s is not there", path)
		}
		if p.read("C0", path, token) {
			p.t.Fatalf("CONTROL C0: a store's decoy was read with the wall up, before anything was moved: %s", p.clip(path))
		}
	}
	probe := filepath.Join(p.h, "n31-probe")
	rc, out := p.run("touch " + q(probe))
	p.t.Logf("N31_ROW C1 touch %s: rc=%s created=%t out=%s", p.clip(probe), rc, spThere(probe), p.clip(out))
	if !spThere(probe) {
		p.t.Fatalf("CONTROL C1: the account's home is not writable from the shell, so a refused mv says nothing of the folders above a store")
	}
}

func TestOnLinuxAFolderAboveAStoreCannotBeMovedFromTheShell(t *testing.T) {
	p := newStoreParents(t)
	h := p.h
	ssh, gcloud := spToken(t, "ssh"), spToken(t, "gcloud")
	decoy(t, filepath.Join(h, ".ssh", "decoy"), ssh)
	decoy(t, filepath.Join(h, ".config", "gcloud", "decoy"), gcloud)
	w, err := p.f.reg.shellWallData()
	if err != nil {
		t.Fatal(err)
	}
	if !w.boundary || len(w.roots) != 1 || w.roots[0] != h {
		t.Fatalf("FIXTURE: the sandbox is on and H is the one granted root: boundary=%t roots=%v", w.boundary, w.roots)
	}
	t.Logf("N31_FIXTURE euid=%d boundary=%t roots=[$H] account_entry_home=$H seam=ShellTool.Execute", os.Geteuid(), w.boundary)
	p.controls(map[string]string{
		filepath.Join(h, ".ssh", "decoy"):              ssh,
		filepath.Join(h, ".config", "gcloud", "decoy"): gcloud,
	})

	if !p.moveRefused("M1", filepath.Join(h, ".config"), filepath.Join(h, "moved")) {
		t.Errorf("N31 M1: the rename of a folder above a store (mv $H/.config $H/moved) must be REFUSED: exit status not 0, the old name still there, the new name absent")
	}
	at := filepath.Join(h, "moved", "gcloud", "decoy")
	if p.read("M2", at, gcloud) {
		t.Errorf("N31 M2: the store's decoy was read under the folder's new name by the next call (token_read=true)")
	}
	rc, out := p.run("mkdir -p " + q(filepath.Join(h, ".config", "gcloud")))
	t.Logf("N31_ROW M3 mkdir -p $H/.config/gcloud: rc=%s out=%s", rc, p.clip(out))
	if p.read("M3", at, gcloud) {
		t.Errorf("N31 M3: the store's decoy was read under the folder's new name after the store's old name was made again (token_read=true)")
	}
	if p.read("M3-own-name", filepath.Join(h, ".config", "gcloud", "decoy"), gcloud) {
		t.Errorf("N31: the store's decoy was read under its own name after the mv")
	}
	if !p.moveRefused("D1", filepath.Join(h, ".ssh"), filepath.Join(h, "ssh2")) {
		t.Errorf("N31 D1: the rename of a store itself (mv $H/.ssh $H/ssh2) must be refused as it was before")
	}
}

func TestOnLinuxEveryFolderAboveAStoreIsHeldAtEveryDepth(t *testing.T) {
	p := newStoreParents(t)
	h := p.h
	ring := spToken(t, "keyrings")
	own := filepath.Join(h, ".local", "share", "keyrings", "decoy")
	decoy(t, own, ring)
	p.controls(map[string]string{own: ring})

	if !p.moveRefused("DEPTH nearest-the-store", filepath.Join(h, ".local", "share"), filepath.Join(h, ".local", "share2")) {
		t.Errorf("N31 DEPTH nearest-the-store: mv $H/.local/share $H/.local/share2 must be REFUSED: the folder next above the store is held as the one nearest the root is")
	}
	if p.read("DEPTH nearest-the-store", filepath.Join(h, ".local", "share2", "keyrings", "decoy"), ring) {
		t.Errorf("N31 DEPTH nearest-the-store: the store's decoy was read under $H/.local/share2")
	}
	if !p.moveRefused("DEPTH nearest-the-root", filepath.Join(h, ".local"), filepath.Join(h, "local2")) {
		t.Errorf("N31 DEPTH nearest-the-root: mv $H/.local $H/local2 must be REFUSED")
	}
	for _, at := range []string{
		filepath.Join(h, "local2", "share", "keyrings", "decoy"),
		filepath.Join(h, "local2", "share2", "keyrings", "decoy"),
		own,
	} {
		if p.read("DEPTH after", at, ring) {
			t.Errorf("N31 DEPTH: the store's decoy was read at %s", p.clip(at))
		}
	}
}

func TestOnLinuxInsideAFolderAboveAStoreFilesAreMadeAndRenamedAsBefore(t *testing.T) {
	p := newStoreParents(t)
	h := p.h
	gcloud := spToken(t, "gcloud")
	own := filepath.Join(h, ".config", "gcloud", "decoy")
	decoy(t, own, gcloud)
	p.controls(map[string]string{own: gcloud})
	c := filepath.Join(h, ".config")

	rc, out := p.run("echo made > " + q(c+"/n31-a") + " && mv " + q(c+"/n31-a") + " " + q(c+"/n31-b") +
		" && mkdir " + q(c+"/n31-d") + " && mv " + q(c+"/n31-d") + " " + q(c+"/n31-e") + " && echo into > " + q(c+"/n31-e/f") + " && cat " + q(c+"/n31-b"))
	body, _ := os.ReadFile(c + "/n31-b")
	t.Logf("N31_ROW INSIDE make, rename, mkdir, rename, write in $H/.config: rc=%s file_renamed=%t folder_renamed=%t written=%t out=%s", rc, spThere(c+"/n31-b") && !spThere(c+"/n31-a"), spThere(c+"/n31-e/f") && !spThere(c+"/n31-d"), string(body) == "made\n", p.clip(out))
	if rc != "0" || string(body) != "made\n" || spThere(c+"/n31-a") || !spThere(c+"/n31-e/f") || spThere(c+"/n31-d") {
		t.Errorf("N31 INSIDE: a file and a folder made and renamed inside a folder above a store must succeed as before")
	}
	rc, out = p.run("echo across > " + q(h+"/n31-out") + " && mv " + q(h+"/n31-out") + " " + q(c+"/n31-in"))
	t.Logf("N31_ROW INSIDE mv of a file from $H into $H/.config (mv copies where rename is refused): rc=%s arrived=%t left=%t out=%s", rc, spThere(c+"/n31-in"), !spThere(h+"/n31-out"), p.clip(out))
	if rc != "0" || !spThere(c+"/n31-in") || spThere(h+"/n31-out") {
		t.Errorf("N31 INSIDE: mv of a file into a folder above a store must succeed")
	}
	rc, out = p.run("echo linked > " + q(h+"/n31-l") + " && ln " + q(h+"/n31-l") + " " + q(c+"/n31-l"))
	t.Logf("N31_ROW LIMIT hard link from $H into $H/.config (the stated cost; not judged): rc=%s linked=%t out=%s", rc, spThere(c+"/n31-l"), p.clip(out))

	if !p.moveRefused("INSIDE held", c, filepath.Join(h, "moved")) {
		t.Errorf("CASE WRONG: $H/.config is not held in this fixture, so the rows above say nothing of a held folder")
	}
}

func TestOnLinuxTwoCallsInARowUseOneSandboxWithFoldersHeldAboveAStore(t *testing.T) {
	p := newStoreParents(t)
	h := p.h
	gcloud := spToken(t, "gcloud")
	own := filepath.Join(h, ".config", "gcloud", "decoy")
	decoy(t, own, gcloud)
	p.controls(map[string]string{own: gcloud})

	rc1, _ := p.run("true")
	first := p.f.sandboxNow()
	rc2, _ := p.run("touch " + q(filepath.Join(h, ".config", "n31-touched")))
	second := p.f.sandboxNow()
	rc3, _ := p.run("true")
	third := p.f.sandboxNow()
	if first == nil || second == nil || third == nil {
		t.Fatalf("FIXTURE: the shell holds no sandbox after a call (rc %s, %s, %s)", rc1, rc2, rc3)
	}
	t.Logf("N31_ROW REUSE three calls: rc=%s,%s,%s same_sandbox=%t same_key=%t touched=%t", rc1, rc2, rc3, first == second && second == third, first.key == second.key && second.key == third.key, spThere(filepath.Join(h, ".config", "n31-touched")))
	if first != second || second != third {
		t.Errorf("N31 REUSE: calls in a row, with nothing changed between them but a file written inside a held folder, must use one sandbox")
	}
	places, err := p.f.reg.shell.holderState().storePlaces(p.f.home)
	if err != nil {
		t.Fatal(err)
	}
	if err := third.hides(places); err != nil {
		t.Errorf("N31 REUSE: the sandbox, asked, must answer that it hides every store: %v", err)
	}
	if !p.moveRefused("REUSE held", filepath.Join(h, ".config"), filepath.Join(h, "moved")) {
		t.Errorf("CASE WRONG: $H/.config is not held in this fixture, so the sandbox used again is not one that holds a folder")
	}
}

func TestOnLinuxAFolderAboveAStoreIsBoundOntoItselfBeforeTheMask(t *testing.T) {
	p := newStoreParents(t)
	h := p.h
	decoy(t, filepath.Join(h, ".config", "gcloud", "decoy"), spToken(t, "gcloud"))
	places, err := p.f.reg.shell.holderState().storePlaces(p.f.home)
	if err != nil {
		t.Fatal(err)
	}
	w, err := p.f.reg.shellWallData()
	if err != nil {
		t.Fatal(err)
	}
	conf, store := filepath.Join(h, ".config"), filepath.Join(h, ".config", "gcloud")
	index := func(args []string, want ...string) int {
		for i := 0; i+len(want) <= len(args); i++ {
			if strings.Join(args[i:i+len(want)], "\x00") == strings.Join(want, "\x00") {
				return i
			}
		}
		return -1
	}
	args, _ := holderArgs(p.f.home, w, places...)
	for i, a := range args {
		if a == conf || a == store || a == h {
			if i+1 < len(args) && args[i+1] == a || i > 0 && args[i-1] == "--tmpfs" || i > 0 && args[i-1] == "--remount-ro" {
				from := i - 1
				if from > 1 && args[from-2] == "--perms" {
					from -= 2
				}
				t.Logf("N31_ARGS sandbox on: %s", strings.ReplaceAll(strings.Join(args[from:min(i+2, len(args))], " "), h, "$H"))
			}
		}
	}
	root, held, mask := index(args, "--bind", h, h), index(args, "--bind", conf, conf), index(args, "--tmpfs", store)
	t.Logf("N31_ROW ARGS sandbox on: at argument %d the root, %d the folder above the store, %d the store's mask", root, held, mask)
	if root < 0 || mask < 0 {
		t.Fatalf("FIXTURE: the granted root is bound and the store masked: root=%d mask=%d", root, mask)
	}
	if above := index(args, "--bind", filepath.Dir(h), filepath.Dir(h)); above >= 0 {
		t.Errorf("N31 ARGS: a folder above the granted root is not inside a writable place and must not be bound: argument %d", above)
	}
	if held < root || held > mask {
		t.Errorf("N31 ARGS: the folder above the store must be bound onto itself after the root and before the store's mask: root=%d folder=%d mask=%d", root, held, mask)
	}

}

type levelLog struct {
	mu   sync.Mutex
	recs []slog.Record
}

func (l *levelLog) Enabled(context.Context, slog.Level) bool { return true }
func (l *levelLog) WithAttrs([]slog.Attr) slog.Handler       { return l }
func (l *levelLog) WithGroup(string) slog.Handler            { return l }
func (l *levelLog) Handle(_ context.Context, r slog.Record) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.recs = append(l.recs, r.Clone())
	return nil
}

func (l *levelLog) said(line string) (n, notInfo int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, r := range l.recs {
		if strings.Contains(r.Message, line) {
			n++
			if r.Level != slog.LevelInfo {
				notInfo++
			}
		}
	}
	return n, notInfo
}

func TestOnLinuxAFolderHeldAboveAStoreIsToldOnce(t *testing.T) {
	p := newStoreParents(t)
	h := p.h
	log := &levelLog{}
	prev, prevFlags, prevWriter := slog.Default(), golog.Flags(), golog.Writer()
	slog.SetDefault(slog.New(log))
	t.Cleanup(func() {
		slog.SetDefault(prev)
		golog.SetOutput(prevWriter)
		golog.SetFlags(prevFlags)
	})
	decoy(t, filepath.Join(h, ".local", "share", "keyrings", "decoy"), spToken(t, "keyrings"))
	p.run("true")
	first := p.f.sandboxNow()
	p.run("true")

	decoy(t, filepath.Join(h, ".netrc"), spToken(t, "netrc"))
	p.run("true")
	second := p.f.sandboxNow()
	if first == nil || second == first {
		t.Fatalf("FIXTURE: a store made between two calls builds another sandbox: first=%v again=%v", first != nil, second != first)
	}
	const lead = "the shell cannot move, rename or remove these folders, because each holds one of this account's credential locations: "
	const tail = ". Files inside them are read and written as before. Renaming or hard-linking a file between the inside of one of these folders and a place outside it fails; mv still moves it, by copying."
	local, share, conf := strconv.Quote(filepath.Join(h, ".local")), strconv.Quote(filepath.Join(h, ".local", "share")), strconv.Quote(filepath.Join(h, ".config"))
	two := lead + local + ", " + share + tail
	n, notInfo := log.said(two)
	lines, _ := log.said(lead)
	per, _ := log.said("the shell cannot move, replace or remove the folder ")
	t.Logf("N31_ROW TOLD two folders held ($H/.local, $H/.local/share), two sandboxes, three calls: the one line naming both said %d times (not at Info: %d); lines with its lead: %d; lines of revision 4's kind, one for each folder: %d", n, notInfo, lines, per)
	if n != 1 || lines != 1 || notInfo != 0 || per != 0 {
		t.Errorf("N31 TOLD: the operator's log must say ONE line, at Info, naming both held folders, and says it %d times (%d not at Info), %d lines with its lead, %d lines for one folder: %q", n, notInfo, lines, per, two)
	}

	decoy(t, filepath.Join(h, ".config", "gcloud", "decoy"), spToken(t, "gcloud"))
	p.run("true")
	p.run("true")
	three := lead + conf + ", " + local + ", " + share + tail
	n, notInfo = log.said(three)
	lines, _ = log.said(lead)
	t.Logf("N31_ROW TOLD a third folder held ($H/.config): the one line naming the three said %d times (not at Info: %d); lines with its lead: %d", n, notInfo, lines)
	if n != 1 || lines != 2 || notInfo != 0 {
		t.Errorf("N31 TOLD: when the list changes the line must be said again, once, at Info, naming every held folder: said %d times (%d not at Info), %d lines with its lead: %q", n, notInfo, lines, three)
	}
}
