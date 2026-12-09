//go:build linux && !android

package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOnLinuxTheShellIsRefusedWhenALinkedStoresTargetIsOnAReadOnlyBind(t *testing.T) {
	p := newStoreParents(t)
	h := p.h
	gcloud := spToken(t, "gcloud")
	target := filepath.Join(p.f.home, "log", "gcloud-real")
	decoy(t, filepath.Join(target, "decoy"), gcloud)
	if err := os.Mkdir(filepath.Join(h, ".config"), 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(h, ".config", "gcloud")

	rc, out := p.run("cat " + q(filepath.Join(target, "decoy")))
	t.Logf("N31_ROW b5 F1 before the link, cat of the target's file: rc=%s read=%s out=%s", rc, yesNo(strings.Contains(out, gcloud)), p.clip(strings.ReplaceAll(out, gcloud, "<the decoy's token>")))
	if rc != "0" || !strings.Contains(out, gcloud) {
		t.Fatalf("FIXTURE b5: the target's folder is not read from the shell, so it is not on a bind the shell may read: rc=%s out=%q", rc, out)
	}
	probe := filepath.Join(target, "n22-b5-probe")
	rc, out = p.run("touch " + q(probe))
	t.Logf("N31_ROW b5 F2 before the link, touch in the target's folder: rc=%s created=%s out=%s", rc, yesNo(spThere(probe)), p.clip(out))
	if spThere(probe) || !strings.Contains(out, "Read-only file system") {
		t.Fatalf("FIXTURE b5: the target's folder is not on a READ-ONLY bind: rc=%s created=%t out=%q", rc, spThere(probe), out)
	}
	beside := filepath.Join(h, ".config", "n22-b5-beside")
	rc, out = p.run("touch " + q(beside))
	t.Logf("N31_ROW b5 F3 before the link, touch in the link's folder: rc=%s created=%s out=%s", rc, yesNo(spThere(beside)), p.clip(out))
	if !spThere(beside) {
		t.Fatalf("FIXTURE b5: the link's folder is not written from the shell: rc=%s out=%q", rc, out)
	}

	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	linkIsRefused(p, "b5", link, linkRefusalStem(link, target), filepath.Join(link, "decoy"), filepath.Join(target, "decoy"), gcloud, false)
}

func secondCallIsRefused(p *storeParents, id, want, second, decoyAt, token string, before *holder) {
	p.t.Helper()
	cmd := "touch " + q(second) + "; cat " + q(decoyAt)
	rc, out, refusal, code := linkCall(p, cmd)
	said, read := strings.Contains(out, want), strings.Contains(out, token)
	p.t.Logf("N31_ROW %s call 2 cmd=%s: rc=%s command_ran=%s sentence_said=%s the_sentence_alone=%s code=%s token_read=%s second_marker_there=%s out=%s",
		id, p.clip(cmd), rc, yesNo(ran(rc)), yesNo(said), yesNo(refusal == want), code, yesNo(read), yesNo(spThere(second)), p.clip(out))
	if rc != "refused-by-the-tool" {
		p.t.Errorf("N22 %s call 2: the call was NOT REFUSED (rc=%s) after the change made between the calls: %q", id, rc, out)
	}
	if !said {
		p.t.Errorf("N22 %s call 2: the refusal does not say the sentence: %q\n got: %q", id, want, out)
	}
	if spThere(second) {
		p.t.Errorf("N22 %s call 2: the second command BEGAN: its start marker is there", id)
	}
	if read {
		p.t.Errorf("N22 %s call 2: the store's decoy was READ", id)
	}
	after := p.f.sandboxNow()
	if before != nil {
		p.t.Logf("N31_ROW %s the sandbox of call 1, after call 2 was refused: still_the_shell's_current_one=%s alive=%s (logged, not judged)", id, yesNo(after == before), yesNo(before.alive()))
	}
}

func firstCallIsPermitted(p *storeParents, id, first string) {
	p.t.Helper()
	cmd := "touch " + q(first) + "; echo N22-" + id + "-plain-$((40+2))"
	rc, out := p.run(cmd)
	p.t.Logf("N31_ROW %s call 1 cmd=%s: rc=%s first_marker_there=%s out=%s", id, p.clip(cmd), rc, yesNo(spThere(first)), p.clip(out))
	if rc != "0" || !strings.Contains(out, "N22-"+id+"-plain-42") || !spThere(first) {
		p.t.Fatalf("FIXTURE %s: the first call must be PERMITTED and make its marker: rc=%s marker=%t out=%q", id, rc, spThere(first), out)
	}
}

func TestOnLinuxAStoreMadeALinkBetweenTwoCallsRefusesTheSecondCall(t *testing.T) {
	p := newStoreParents(t)
	h := p.h
	gcloud := spToken(t, "gcloud")
	store := filepath.Join(h, ".config", "gcloud")
	decoy(t, filepath.Join(store, "decoy"), gcloud)
	target := filepath.Join(h, "vault", "gcloud-real")
	if err := os.Mkdir(filepath.Join(h, "vault"), 0o700); err != nil {
		t.Fatal(err)
	}
	firstCallIsPermitted(p, "5a", filepath.Join(h, "n22-5a-first-ran"))
	rc, out := p.run("cat " + q(filepath.Join(store, "decoy")))
	t.Logf("N31_ROW 5a call 1b, cat of the store's decoy while the store is a real folder: rc=%s token_read=%s out=%s", rc, yesNo(strings.Contains(out, gcloud)), p.clip(out))
	if strings.Contains(out, gcloud) {
		t.Fatalf("FIXTURE 5a: the store's decoy is read before anything is changed")
	}
	before := p.f.sandboxNow()

	moved := "moved"
	if err := os.Rename(store, target); err != nil {

		moved = "made again (rename: " + err.Error() + ")"
		decoy(t, filepath.Join(target, "decoy"), gcloud)
		if err := os.RemoveAll(store); err != nil {
			t.Fatalf("FIXTURE 5a: the store's folder can be neither moved nor removed from outside the wall: %v", err)
		}
	}
	if err := os.Symlink(target, store); err != nil {
		t.Fatalf("FIXTURE 5a: %v", err)
	}
	t.Logf("N31_ROW 5a the change, from outside the wall: the store's folder %s to $H/vault/gcloud-real, a link put at $H/.config/gcloud: link_there=%s target_decoy_there=%s", moved, yesNo(spThere(store)), yesNo(spThere(filepath.Join(target, "decoy"))))

	secondCallIsRefused(p, "5a", linkRefusalStem(store, target), filepath.Join(h, "n22-5a-second-ran"), filepath.Join(target, "decoy"), gcloud, before)
}

func TestOnLinuxAGrantThatMakesALinksFolderWritableBetweenTwoCallsRefusesTheSecondCall(t *testing.T) {
	f := newLinuxWall(t)
	h, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.accountAt(t, h)
	p := &storeParents{t: t, f: f, h: h}
	gcloud := spToken(t, "gcloud")
	target := filepath.Join(h, "vault", "deep", "gcloud-real")
	decoy(t, filepath.Join(target, "decoy"), gcloud)
	link := filepath.Join(h, ".config", "gcloud")
	if err := os.Mkdir(filepath.Join(h, ".config"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	firstCallIsPermitted(p, "5b", filepath.Join(f.root, "n22-5b-first-ran"))
	probe := filepath.Join(h, ".config", "n22-5b-probe")
	rc, out := p.run("touch " + q(probe))
	t.Logf("N31_ROW 5b call 1b, before the grant, touch in the link's folder: rc=%s created=%s out=%s", rc, yesNo(spThere(probe)), p.clip(out))
	if spThere(probe) {
		t.Fatalf("FIXTURE 5b: the link's folder is written from the shell before H is granted, so the grant changes nothing")
	}
	before := f.sandboxNow()

	f.reg.SetExtraRoots([]string{f.root, h})
	t.Logf("N31_ROW 5b the change, from outside the wall: $H is granted beside the fixture's own root")

	secondCallIsRefused(p, "5b", linkRefusalStem(link, target), filepath.Join(f.root, "n22-5b-second-ran"), filepath.Join(target, "decoy"), gcloud, before)
}
