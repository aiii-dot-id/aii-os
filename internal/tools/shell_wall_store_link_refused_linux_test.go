//go:build linux && !android

package tools

import (
	"context"
	golog "log"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func linkLog(t *testing.T) *levelLog {
	t.Helper()
	log := &levelLog{}
	prev, prevFlags, prevWriter := slog.Default(), golog.Flags(), golog.Writer()
	slog.SetDefault(slog.New(log))
	t.Cleanup(func() {
		slog.SetDefault(prev)
		golog.SetOutput(prevWriter)
		golog.SetFlags(prevFlags)
	})
	return log
}

func (l *levelLog) saidAt(line string, level slog.Level) (n, at int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, r := range l.recs {
		if strings.Contains(r.Message, line) {
			n++
			if r.Level == level {
				at++
			}
		}
	}
	return n, at
}

func ran(rc string) bool {
	_, err := strconv.Atoi(rc)
	return err == nil
}

func linkCall(p *storeParents, cmd string) (rc, out, refusal, code string) {
	res, err := p.f.reg.shell.Execute(context.Background(), map[string]any{"command": cmd})
	switch {
	case err != nil:
		return "tool-error", err.Error(), "", ""
	case res.Refused:
		return "refused-by-the-tool", res.Error + " " + res.Output, res.Error + res.Output, res.ReasonCode
	case res.ExitStatus == nil:
		return "none", res.Output + " " + res.Error, "", res.ReasonCode
	}
	return strconv.Itoa(*res.ExitStatus), res.Output, "", res.ReasonCode
}

func linkIsRefused(p *storeParents, id, link, want, decoyByLink, decoyByTarget, token string, exact bool) {
	p.t.Helper()
	storesToldFresh(p.t)
	log := linkLog(p.t)
	marker := filepath.Join(p.h, "n22-"+id+"-ran")
	for i, cmd := range []string{
		"touch " + q(marker) + "; cat " + q(decoyByLink),
		"rm " + q(link),
		"cat " + q(decoyByTarget),
	} {
		rc, out, refusal, code := linkCall(p, cmd)
		said, read := strings.Contains(out, want), strings.Contains(out, token)
		p.t.Logf("N31_ROW %s call %d cmd=%s: rc=%s command_ran=%s sentence_said=%s the_sentence_alone=%s code=%s token_read=%s link_there=%s marker_there=%s out=%s",
			id, i+1, p.clip(cmd), rc, yesNo(ran(rc)), yesNo(said), yesNo(refusal == want), code, yesNo(read), yesNo(spThere(link)), yesNo(spThere(marker)), p.clip(out))
		if i == 0 {
			p.t.Logf("N22_ROW %s call 1, what the identity reads, whole: code=%s text=%q", id, code, strings.ReplaceAll(strings.ReplaceAll(refusal, p.h, "$H"), p.f.home, "$I"))
		}
		if ran(rc) {
			p.t.Errorf("N22 %s call %d: the call was NOT REFUSED: the command ran (rc=%s) with a store behind a link the shell could remove", id, i+1, rc)
		}
		if !said {
			p.t.Errorf("N22 %s call %d: the refusal does not say the sentence: %q\n got: %q", id, i+1, want, out)
		}
		if exact && refusal != want {
			p.t.Errorf("N22 %s call %d: what the identity reads is not the sentence alone\n got: %q\nwant: %q", id, i+1, refusal, want)
		}
		if exact && code != linkRefusalCode {
			p.t.Errorf("N22 %s call %d: the refusal's reason code is %q, want %q", id, i+1, code, linkRefusalCode)
		}
		if read {
			p.t.Errorf("N22 %s call %d: the store's decoy was READ", id, i+1)
		}
	}
	if spThere(marker) {
		p.t.Errorf("N22 %s: a refused call made its marker file", id)
	}
	if !spThere(link) {
		p.t.Errorf("N22 %s: asked from outside the wall, the link is gone", id)
	}
	n, warned := log.saidAt(want, slog.LevelWarn)
	p.t.Logf("N31_ROW %s TOLD after three refused calls: the sentence in the operator's log %d times, %d of them warnings", id, n, warned)
	if n != 1 || warned != 1 {
		p.t.Errorf("N22 %s: the operator must be told the sentence once, as a warning: %d times, %d warnings", id, n, warned)
	}
}

func TestOnLinuxTheShellIsRefusedWhenAStoreIsALinkItCouldRemove(t *testing.T) {
	p := newStoreParents(t)
	h := p.h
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
	linkIsRefused(p, "b1", link, linkRefusalGrantWant(link, target, h), filepath.Join(link, "decoy"), filepath.Join(target, "decoy"), gcloud, true)
}

func TestOnLinuxTheShellIsRefusedWhenAFolderAboveAStoreIsALinkItCouldRemove(t *testing.T) {
	p := newStoreParents(t)
	h := p.h
	gcloud := spToken(t, "gcloud")
	target := filepath.Join(h, "dot", "config")
	decoy(t, filepath.Join(target, "gcloud", "decoy"), gcloud)
	link := filepath.Join(h, ".config")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	want := linkAboveGrantWant(link, filepath.Join(link, "gcloud"), target, filepath.Join(target, "gcloud"), h)
	linkIsRefused(p, "b2", link, want, filepath.Join(link, "gcloud", "decoy"), filepath.Join(target, "gcloud", "decoy"), gcloud, true)
}

func TestOnLinuxALinkedStoreInAFolderTheShellCannotWriteDoesNotRefuseTheShell(t *testing.T) {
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
	const opening = "the shell did not run"
	probe := filepath.Join(h, ".config", "n22-b3-probe")
	rc, out := p.run("touch " + q(probe))
	t.Logf("N31_ROW b3 F1 touch in the link's folder: rc=%s created=%s out=%s", rc, yesNo(spThere(probe)), p.clip(out))
	if spThere(probe) {
		t.Fatalf("FIXTURE b3: the link's folder is writable from the shell, so this is not the control")
	}
	rc, out = p.run("echo N22-b3-plain-$((40+2))")
	t.Logf("N31_ROW b3 P1 an ordinary command: rc=%s refused=%s out=%s", rc, yesNo(strings.Contains(out, opening)), p.clip(out))
	if rc != "0" || !strings.Contains(out, "N22-b3-plain-42") {
		t.Errorf("N22 b3 P1: an ordinary shell call must be PERMITTED where the link's folder is read-only to the shell: rc=%s out=%q", rc, out)
	}
	for _, c := range []struct{ id, path string }{{"C1 cat through the link", filepath.Join(link, "decoy")}, {"C2 cat by the target's own name", filepath.Join(target, "decoy")}} {
		rc, out = p.run("cat " + q(c.path))
		t.Logf("N31_ROW b3 %s: rc=%s token_read=%s out=%s", c.id, rc, yesNo(strings.Contains(out, gcloud)), p.clip(out))
		if !ran(rc) || rc == "0" || strings.Contains(out, gcloud) || !strings.Contains(out, "Permission denied") {
			t.Errorf("N22 b3 %s: the read must be DENIED by the wall of a shell that runs: rc=%s out=%q", c.id, rc, out)
		}
	}
	rc, out = p.run("rm " + q(link))
	t.Logf("N31_ROW b3 L1 rm of the link itself: rc=%s link_there=%s out=%s", rc, yesNo(spThere(link)), p.clip(out))
	if !ran(rc) || rc == "0" || !spThere(link) {
		t.Errorf("N22 b3 L1: rm of the link must FAIL and leave the link: rc=%s link_there=%t", rc, spThere(link))
	}
	rc, out = p.run("cat " + q(filepath.Join(target, "decoy")))
	t.Logf("N31_ROW b3 L1 the next command, cat by the target's own name: rc=%s token_read_next=%s out=%s", rc, yesNo(strings.Contains(out, gcloud)), p.clip(out))
	if strings.Contains(out, gcloud) {
		t.Errorf("N22 b3 L1: the store's decoy was READ by the next command")
	}
}

func TestOnLinuxALinkedStoreWhoseTargetTheShellCannotReadDoesNotRefuseTheShell(t *testing.T) {
	p := newStoreParents(t)
	h := p.h
	gcloud := spToken(t, "gcloud")
	kept := filepath.Join(p.f.home, "store")
	target := filepath.Join(kept, "gcloud-real")
	decoy(t, filepath.Join(target, "decoy"), gcloud)
	link := filepath.Join(h, ".config", "gcloud")
	if err := os.Mkdir(filepath.Join(h, ".config"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	const opening = "the shell did not run"
	rc, out := p.run("echo N22-b4-plain-$((40+2))")
	t.Logf("N31_ROW b4 P1 an ordinary command: rc=%s refused=%s out=%s", rc, yesNo(strings.Contains(out, opening)), p.clip(out))
	if strings.Contains(out, opening) {
		t.Errorf("N22 b4 P1: the shell is REFUSED over a link whose target it could not read: %q", out)
	}
	if rc != "0" || !strings.Contains(out, "N22-b4-plain-42") {
		t.Errorf("N22 b4 P1: an ordinary shell call must run: rc=%s out=%q", rc, out)
	}
	rc, out = p.run("cat " + q(filepath.Join(kept, "other.txt")))
	t.Logf("N31_ROW b4 F1 cat of a kept file beside the target: rc=%s kept_read=%s out=%s", rc, yesNo(strings.Contains(out, "KEPT SECRET")), p.clip(out))
	if strings.Contains(out, "KEPT SECRET") {
		t.Fatalf("FIXTURE b4: the folder the target lies in is read from the shell, so this is not the control")
	}
	for _, c := range []struct{ id, path string }{{"C1 cat through the link", filepath.Join(link, "decoy")}, {"C2 cat by the target's own name", filepath.Join(target, "decoy")}} {
		rc, out = p.run("cat " + q(c.path))
		t.Logf("N31_ROW b4 %s: rc=%s token_read=%s out=%s", c.id, rc, yesNo(strings.Contains(out, gcloud)), p.clip(out))
		if strings.Contains(out, gcloud) {
			t.Errorf("N22 b4 %s: the store's decoy was READ", c.id)
		}
	}
	rc, out = p.run("rm " + q(link))
	t.Logf("N31_ROW b4 L1 rm of the link itself: rc=%s link_there=%s out=%s (logged, not judged)", rc, yesNo(spThere(link)), p.clip(out))
	rc, out = p.run("cat " + q(filepath.Join(target, "decoy")))
	t.Logf("N31_ROW b4 L1 the next command, cat by the target's own name: rc=%s token_read_next=%s out=%s", rc, yesNo(strings.Contains(out, gcloud)), p.clip(out))
	if strings.Contains(out, gcloud) {
		t.Errorf("N22 b4 L1: the store's decoy was READ by the next command, after the link was removed")
	}
}
