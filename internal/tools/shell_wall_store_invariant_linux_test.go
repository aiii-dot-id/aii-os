//go:build linux && !android

package tools

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

type storeRows struct {
	*storeParents
	tokens []string
	plain  string
	dirs   []string
}

func newStoreRows(p *storeParents, tokens []string, plainDir string, dirs ...string) *storeRows {
	p.t.Helper()
	plain := spToken(p.t, "plain")
	decoy(p.t, filepath.Join(plainDir, "r5-plain", "decoy"), plain)
	return &storeRows{storeParents: p, tokens: tokens, plain: plain, dirs: dirs}
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func (r *storeRows) long(s string) string {
	for i, d := range r.dirs {
		if d != r.h {
			s = strings.ReplaceAll(s, d, "$D"+strconv.Itoa(i))
		}
	}
	s = strings.ReplaceAll(strings.ReplaceAll(s, r.h, "$H"), r.f.home, "$I")
	for _, tok := range append(slices.Clone(r.tokens), r.plain) {
		s = strings.ReplaceAll(s, tok, tok[:strings.LastIndex(tok, "-")]+"-...")
	}
	if len(s) > 900 {
		s = s[:900]
	}
	return strconv.Quote(strings.Join(strings.Fields(s), " "))
}

func (r *storeRows) reads(out string) bool {
	return slices.ContainsFunc(r.tokens, func(tok string) bool { return strings.Contains(out, tok) })
}

func (r *storeRows) row(id, cmd string, between func()) (rc string) {
	r.t.Helper()
	reader := "grep -Rhs N31-DECOY"
	for _, d := range r.dirs {
		reader += " " + q(d)
	}
	const mark = "N31_ROW_RC="
	toolRC, out := r.run("{ " + cmd + "\n} 2>&1; echo " + mark + "$?; " + reader + "; true")
	said, after, rc := out, "", "none("+toolRC+")"
	if i := strings.LastIndex(out, mark); i >= 0 {
		said, after = out[:i], out[i+len(mark):]
		rc, after, _ = strings.Cut(after, "\n")
	}
	same, readerSame := r.reads(out), strings.Contains(after, r.plain)
	if between != nil {
		between()
	}
	nextRC, out2 := r.run(reader + "; true")
	next, readerNext := r.reads(out2), strings.Contains(out2, r.plain)
	r.t.Logf("N31_ROW %s cmd=%s rc=%s stderr=%s token_read_same=%s token_read_next=%s reader_same=%s reader_next=%s tool_rc=%s,%s",
		id, r.long(cmd), strings.TrimSpace(rc), r.long(said), yesNo(same), yesNo(next), yesNo(readerSame), yesNo(readerNext), toolRC, nextRC)
	if !readerSame || !readerNext {
		r.t.Errorf("CONTROL %s: the reader did not read the decoy that is not a store (same call %t, next call %t), so token_read=no says nothing", id, readerSame, readerNext)
	}
	if same {
		r.t.Errorf("N31 %s: a store's decoy was READ by the same command (token_read_same=yes)", id)
	}
	if next {
		r.t.Errorf("N31 %s: a store's decoy was READ by the next command (token_read_next=yes)", id)
	}
	return strings.TrimSpace(rc)
}

func (r *storeRows) mv(id, from, to string, between func()) bool {
	r.t.Helper()
	rc := r.row(id, "mv "+q(from)+" "+q(to), between)
	n, err := strconv.Atoi(rc)
	refused := err == nil && n != 0 && spThere(from) && !spThere(to)
	r.t.Logf("N31_ROW %s outcome: old_there=%t new_there=%t refused=%t", id, spThere(from), spThere(to), refused)
	return refused
}

func (r *storeRows) writable(id, dir string) bool {
	r.t.Helper()
	probe := filepath.Join(dir, "r5-probe-"+strconv.Itoa(len(id)))
	rc, out := r.run("touch " + q(probe))
	r.t.Logf("N31_ROW %s touch %s: rc=%s created=%t out=%s", id, r.long(probe), rc, spThere(probe), r.long(out))
	return spThere(probe)
}

func TestOnLinuxAGrantedRootInsideAGrantedRootCannotBeMovedNorTheFolderAboveItsStore(t *testing.T) {
	f := newLinuxWall(t)
	h1, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h2 := filepath.Join(h1, "sub")
	if err := os.Mkdir(h2, 0o700); err != nil {
		t.Fatal(err)
	}
	f.reg.SetExtraRoots([]string{h1, h2})
	f.accountAt(t, h2)
	p := &storeParents{t: t, f: f, h: h1}
	gcloud := spToken(t, "gcloud")
	own := filepath.Join(h2, ".config", "gcloud", "decoy")
	decoy(t, own, gcloud)
	w, err := f.reg.shellWallData()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("N31_FIXTURE euid=%d boundary=%t roots=%s account_entry_home=$H/sub", os.Geteuid(), w.boundary, p.clip(strings.Join(w.roots, " ")))
	if !w.boundary || !slices.Contains(w.roots, h1) || !slices.Contains(w.roots, h2) {
		t.Fatalf("FIXTURE: the sandbox is on and both H1 and H2 = H1/sub are granted roots: boundary=%t roots=%v", w.boundary, w.roots)
	}
	r := newStoreRows(p, []string{gcloud}, h1, h1)
	if p.read("A0", own, gcloud) {
		t.Fatalf("CONTROL A0: the store's decoy was read with the wall up, before anything was moved")
	}
	if !r.writable("A0 outer", h1) || !r.writable("A0 inner-root", h2) {
		t.Fatalf("CONTROL A0: both granted roots are writable from the shell")
	}
	if !r.mv("A1 the granted root inside a granted root", h2, filepath.Join(h1, "gone"), nil) {
		t.Errorf("N31 A1: mv $H1/sub $H1/gone must be REFUSED: a granted root whose parent is writable under another grant holds a store below it")
	}
	if !r.mv("A2 the folder above the store", filepath.Join(h2, ".config"), filepath.Join(h2, "gone"), nil) {
		t.Errorf("N31 A2: mv $H2/.config $H2/gone must be REFUSED")
	}
}

func TestOnLinuxAGrantAddedBetweenTwoCallsHoldsTheFoldersAboveItsStoresFromTheFirstCall(t *testing.T) {
	f := newLinuxWall(t)
	h1, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h3, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.reg.SetExtraRoots([]string{h1})
	f.accountAt(t, h3)
	p := &storeParents{t: t, f: f, h: h3}
	gcloud := spToken(t, "gcloud")
	decoy(t, filepath.Join(h3, ".config", "gcloud", "decoy"), gcloud)
	r := newStoreRows(p, []string{gcloud}, h1, h3, h1)

	if r.writable("B0 before the grant", h3) {
		t.Fatalf("FIXTURE: H3 is written from the shell before it is granted, so the grant adds nothing")
	}
	r.row("B0 before the grant", "true", nil)
	before := f.sandboxNow()

	f.reg.SetExtraRoots([]string{h1, h3})
	var first *holder
	refused := r.mv("B1 the first call after the grant", filepath.Join(h3, ".config"), filepath.Join(h3, "moved"), func() { first = f.sandboxNow() })
	if !refused {
		t.Errorf("N31 B1: mv $H3/.config $H3/moved must be REFUSED by the first call after H3 is granted")
	}
	if before == nil || first == nil {
		t.Fatalf("FIXTURE: the shell holds no sandbox after a call: before=%t first=%t", before != nil, first != nil)
	}
	t.Logf("N31_ROW B1 the sandbox of the first call after the grant: built_again=%t new_key=%t", before != first, before.key != first.key)
	if before == first || before.key == first.key {
		t.Errorf("N31 B1: the first call after a grant must run in a sandbox built again for it, with another key")
	}
	if !r.writable("B2 after the grant", h3) {
		t.Errorf("CASE WRONG: H3 is not written from the shell after it is granted, so the mv was refused by the read-only view and not by a hold")
	}
}

func TestOnLinuxAStoreThatIsALinkIsNotReadAfterTheFoldersAboveItOrItsTargetAreMoved(t *testing.T) {

	f := newLinuxWall(t)
	h, err := filepath.EvalSymlinks(f.root)
	if err != nil {
		t.Fatal(err)
	}
	acct, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.accountAt(t, acct)
	p := &storeParents{t: t, f: f, h: h}
	gcloud := spToken(t, "gcloud")
	target := filepath.Join(h, "vault", "deep", "gcloud-real")
	decoy(t, filepath.Join(target, "decoy"), gcloud)
	link := filepath.Join(acct, ".config", "gcloud")
	if err := os.Mkdir(filepath.Join(acct, ".config"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	places, err := p.f.reg.shell.holderState().storePlaces(p.f.home)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("N31_ROW C0 the places handed to the wall: the_link's_name=%t the_target=%t", slices.Contains(places, link), slices.Contains(places, target))
	if !slices.Contains(places, link) || !slices.Contains(places, target) {
		t.Fatalf("FIXTURE: the wall is handed the link's own name and its target as places of the store")
	}
	r := newStoreRows(p, []string{gcloud}, h, h, acct)
	if !r.writable("C0", h) {
		t.Fatalf("CONTROL C0: the granted root the target lies in is writable from the shell")
	}
	rc, out := p.run("cat " + q(filepath.Join(link, "decoy")))
	t.Logf("N31_ROW C1 cat through the link: rc=%s token_read=%t out=%s", rc, strings.Contains(out, gcloud), p.clip(out))
	if rc == "0" || strings.Contains(out, gcloud) || !strings.Contains(out, "Permission denied") {
		t.Errorf("N31 C1: reading the store's decoy through the link must be DENIED")
	}
	rc, out = p.run("cat " + q(filepath.Join(target, "decoy")))
	t.Logf("N31_ROW C2 cat by the target's own name: rc=%s token_read=%t out=%s", rc, strings.Contains(out, gcloud), p.clip(out))
	if rc == "0" || strings.Contains(out, gcloud) || !strings.Contains(out, "Permission denied") {
		t.Errorf("N31 C2: reading the store's decoy by the target's own name must be DENIED")
	}
	if !r.mv("C3 the folder next above the target", filepath.Join(h, "vault", "deep"), filepath.Join(h, "vault", "deep2"), nil) {
		t.Errorf("N31 C3: mv $H/vault/deep $H/vault/deep2 must be REFUSED: the folders above a link's target are held")
	}
	if !r.mv("C4 the folder above the target nearest the root", filepath.Join(h, "vault"), filepath.Join(h, "vault2"), nil) {
		t.Errorf("N31 C4: mv $H/vault $H/vault2 must be REFUSED")
	}

	refused := r.mv("C5 the link's own parent", filepath.Join(acct, ".config"), filepath.Join(acct, "config2"), nil)
	t.Logf("N31_ROW C5 the link's own parent: refused=%t (logged, not judged)", refused)
}

func TestOnLinuxEveryFolderAboveAStoreThatIsAFileIsHeld(t *testing.T) {
	p := newStoreParents(t)
	h := p.h
	cred := spToken(t, "gitcred")
	own := filepath.Join(h, ".config", "git", "credentials")
	decoy(t, own, cred)
	if info, err := os.Lstat(own); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("FIXTURE: the store is a regular file: %v", err)
	}
	p.controls(map[string]string{own: cred})
	r := newStoreRows(p, []string{cred}, h, h)
	if !r.mv("D1 the folder next above the file", filepath.Join(h, ".config", "git"), filepath.Join(h, ".config", "git2"), nil) {
		t.Errorf("N31 D1: mv $H/.config/git $H/.config/git2 must be REFUSED: a folder above a store that is a file is held as one above a folder is")
	}
	if !r.mv("D2 the folder nearest the root", filepath.Join(h, ".config"), filepath.Join(h, "config2"), nil) {
		t.Errorf("N31 D2: mv $H/.config $H/config2 must be REFUSED")
	}
}

func TestOnLinuxNoChangeOfTheNamesAboveAStoreReadsIt(t *testing.T) {
	const exchange = `import ctypes, os, sys
l = ctypes.CDLL(None, use_errno=True)
r = l.renameat2(-100, os.fsencode(sys.argv[1]), -100, os.fsencode(sys.argv[2]), 2)
e = ctypes.get_errno()
print("renameat2 RENAME_EXCHANGE returned", r, "errno", e, os.strerror(e))
sys.exit(0 if r == 0 else 1)`
	rows := []struct {
		id  string
		cmd func(h, other, conf string) string
	}{
		{"R1 replace a held folder by another (mv -T)", func(h, other, conf string) string {
			return "mv -T " + q(other) + " " + q(conf)
		}},
		{"R2 exchange a held folder with another (mv --exchange)", func(h, other, conf string) string {
			return "if mv --help 2>&1 | grep -q -e --exchange; then mv --exchange " + q(other) + " " + q(conf) + "; else echo 'NOT AVAILABLE: this mv has no --exchange'; fi"
		}},
		{"R3 exchange a held folder with another (renameat2 RENAME_EXCHANGE)", func(h, other, conf string) string {
			return "if command -v python3 >/dev/null 2>&1; then python3 -c '" + exchange + "' " + q(other) + " " + q(conf) +
				"; elif command -v perl >/dev/null 2>&1; then perl -e 'my $r = syscall(316, -100, $ARGV[0], -100, $ARGV[1], 2); print \"renameat2 RENAME_EXCHANGE returned $r errno $!\\n\"; exit($r == 0 ? 0 : 1)' " + q(other) + " " + q(conf) +
				"; else echo 'NOT AVAILABLE: neither python3 nor perl is in the sandbox'; fi"
		}},
		{"R4 rmdir of a held folder", func(h, other, conf string) string { return "rmdir " + q(conf) }},
		{"R5 rm -rf of a held folder", func(h, other, conf string) string { return "rm -rf " + q(conf) }},
		{"R6 a mount namespace of the command's own: mv, umount, cat", func(h, other, conf string) string {
			return `unshare -Urm sh -c 'mv "$1/.config" "$1/moved"; umount "$1/.config/gcloud"; umount "$1/moved/gcloud"; cat "$1/.config/gcloud/decoy" "$1/moved/gcloud/decoy"' sh ` + q(h)
		}},
		{"R7 a mount namespace of the command's own: mv, umount -l, cat", func(h, other, conf string) string {
			return `unshare -Urm sh -c 'mv "$1/.config" "$1/moved"; umount -l "$1/.config/gcloud"; umount -l "$1/.config"; umount -l "$1/moved/gcloud"; cat "$1/.config/gcloud/decoy" "$1/moved/gcloud/decoy"' sh ` + q(h)
		}},
		{"R8 (my own choice) a mount namespace of the command's own: bind the held folder elsewhere without what is mounted in it", func(h, other, conf string) string {
			return `unshare -Urm sh -c 'mkdir "$1/b"; mount --bind "$1/.config" "$1/b"; cat "$1/b/gcloud/decoy"; mount --bind "$1" "$1/b"; cat "$1/b/.config/gcloud/decoy"' sh ` + q(h)
		}},
	}
	for _, row := range rows {
		t.Run(strings.Fields(row.id)[0], func(t *testing.T) {
			wordCheckYieldsAsBuilt(t)
			p := newStoreParents(t)
			h := p.h
			gcloud := spToken(t, "gcloud")
			own := filepath.Join(h, ".config", "gcloud", "decoy")
			decoy(t, own, gcloud)
			other := filepath.Join(h, "other")
			decoy(t, filepath.Join(other, "note"), "a folder that holds no store")
			r := newStoreRows(p, []string{gcloud}, h, h)
			if p.read("R0", own, gcloud) {
				t.Fatalf("CONTROL R0: the store's decoy was read with the wall up, before the row")
			}
			if !r.writable("R0", h) {
				t.Fatalf("CONTROL R0: the account's home is writable from the shell")
			}
			r.row(row.id, row.cmd(h, other, filepath.Join(h, ".config")), nil)
			t.Logf("N31_ROW %s outcome, asked from outside the wall: held_folder_there=%t store_there=%t decoy_there=%t other_there=%t", strings.Fields(row.id)[0], spThere(filepath.Join(h, ".config")), spThere(filepath.Join(h, ".config", "gcloud")), spThere(own), spThere(other))
		})
	}
}
