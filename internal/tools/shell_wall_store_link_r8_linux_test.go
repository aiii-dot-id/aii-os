//go:build linux && !android

package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func r8Call(p *storeParents, cmd string) (rc, body, whole string) {
	res, err := p.f.reg.shell.Execute(context.Background(), map[string]any{"command": cmd})
	switch {
	case err != nil:
		return "tool-error", "", err.Error()
	case res.Refused:
		return "refused-by-the-tool", "", res.Error + " " + res.Output
	case res.ExitStatus == nil:
		return "none", "", res.Output + " " + res.Error
	}
	return strconv.Itoa(*res.ExitStatus), strings.TrimSuffix(res.Output, res.Trailer), res.Output
}

func TestOnLinuxAMaskedStoreFolderIsNeitherListedNorWrittenNorReadFromInside(t *testing.T) {
	p := newStoreParents(t)
	gcloud := spToken(t, "gcloud")
	store := filepath.Join(p.h, ".config", "gcloud")
	decoy(t, filepath.Join(store, "decoy"), gcloud)
	sh := func(s string) string { return strings.ReplaceAll(strings.ReplaceAll(s, p.h, "$H"), p.f.home, "$I") }

	rc, body, whole := r8Call(p, "ls -A "+q(filepath.Join(p.h, ".config")))
	t.Logf("N22_ROW r8-6 CONTROL `ls -A $H/.config`: rc=%s printed=%q whole=%q", rc, sh(body), sh(whole))
	if rc != "0" || !strings.Contains(body, "gcloud") {
		t.Fatalf("FIXTURE r8-6: the folder above the store does not list the store's name from the shell: rc=%s out=%q", rc, whole)
	}
	rc1, body1, whole1 := r8Call(p, "ls -A "+q(store))
	t.Logf("N22_ROW r8-6 (1) `ls -A $H/.config/gcloud`: rc=%s printed=%q whole=%q", rc1, sh(body1), sh(whole1))
	probe := filepath.Join(store, "n22-r8-6-probe")
	rc2, body2, whole2 := r8Call(p, "touch "+q(probe))
	t.Logf("N22_ROW r8-6 (2) `touch $H/.config/gcloud/n22-r8-6-probe`: rc=%s printed=%q whole=%q made_on_the_host=%s", rc2, sh(body2), sh(whole2), yesNo(spThere(probe)))
	rc3, body3, _ := r8Call(p, "stat -f -c 'fs=%T' "+q(store)+"; stat -c 'mode=%a owner=%u' "+q(store)+"; cat "+q(filepath.Join(store, "decoy")))
	t.Logf("N22_ROW r8-6 (3) the mask's file system, mode and owner as the shell is told them, and a cat of the decoy: rc=%s printed=%q token_read=%s", rc3, sh(strings.ReplaceAll(body3, gcloud, "<the decoy's token>")), yesNo(strings.Contains(body3, gcloud)))
	rc4, body4, _ := r8Call(p, "chmod u+rwx "+q(store)+"; echo chmod_rc=$?; ls -A "+q(store)+"; echo ls_rc=$?; touch "+q(probe)+"; echo touch_rc=$?; cat "+q(filepath.Join(store, "decoy")))
	t.Logf("N22_ROW r8-6 (4) the shell changes the mask's mode, then lists it and writes into it: rc=%s printed=%q made_on_the_host=%s token_read=%s", rc4, sh(strings.ReplaceAll(body4, gcloud, "<the decoy's token>")), yesNo(spThere(probe)), yesNo(strings.Contains(body4, gcloud)))
	empty := rc1 == "0" && strings.TrimSpace(body1) == ""
	readOnly := rc2 != "0" && strings.Contains(whole2, "Read-only file system") && !spThere(probe)
	read := strings.Contains(body3, gcloud) || strings.Contains(body4, gcloud)

	t.Logf("N22_ROW r8-6 ROW (r9-3, asserted): a masked store that is a folder, from inside: seen_empty=%s (ls rc=%s) write_refused_as_read_only=%s (touch rc=%s) made_on_the_host=%s decoy_read=%s", yesNo(empty), rc1, yesNo(readOnly), rc2, yesNo(spThere(probe)), yesNo(read))
	if rc1 == "0" || strings.Contains(body1, "decoy") || empty {
		t.Errorf("N22 r9-3: the store was LISTED from inside (want ls refused, seen_empty=no): rc=%s out=%q", rc1, whole1)
	}
	if rc2 == "0" || readOnly || !strings.Contains(whole2, "Permission denied") {
		t.Errorf("N22 r9-3: a write into the store was not refused by permission (want touch refused, write_refused_as_read_only=no): rc=%s out=%q", rc2, whole2)
	}
	if read {
		t.Errorf("N22 r9-3: decoy_read=yes, want no")
	}
	if spThere(probe) {
		t.Errorf("N22 r8-6: a file was MADE in the store on the host from inside the sandbox")
	}
	if strings.Contains(body4, gcloud) {
		t.Errorf("N22 r8-6: the store's decoy was READ after the mask's mode was changed")
	}
	if strings.Contains(body3, gcloud) {
		t.Errorf("N22 r8-6: the store's decoy was READ")
	}
}

func TestOnLinuxTheStoreVerifierTakesNoPlaceOutsideTheHeldRootForTheMask(t *testing.T) {
	p := newStoreParents(t)
	h := p.h
	gcloud := spToken(t, "gcloud")
	store := filepath.Join(h, ".config", "gcloud")
	decoy(t, filepath.Join(store, "decoy"), gcloud)

	var shmFS unix.Statfs_t
	var shmSt, devSt unix.Stat_t
	if unix.Statfs("/dev/shm", &shmFS) != nil || shmFS.Type != unix.TMPFS_MAGIC || unix.Lstat("/dev/shm", &shmSt) != nil ||
		shmSt.Mode&unix.S_IFMT != unix.S_IFDIR || unix.Stat("/dev", &devSt) != nil || shmSt.Dev == devSt.Dev {
		t.Skip("N22 r8-5 NOT MEASURED: this host has no tmpfs mounted at /dev/shm under a /dev of another device")
	}
	r5 := filepath.Join(h, "n22-r8-5")
	hostStore := filepath.Join(r5, "host-store")
	disk := filepath.Join(r5, "disk")
	for _, d := range []string{hostStore, filepath.Join(disk, "gcloud")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	shm, err := os.MkdirTemp("/dev/shm", "n22-r8-5-")
	if err != nil {
		t.Skipf("N22 r8-5 NOT MEASURED: no folder can be made in /dev/shm: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(shm) })
	decoy(t, filepath.Join(shm, "gcloud", "decoy"), gcloud)
	way0, way := filepath.Join(r5, "way0"), filepath.Join(r5, "way")
	if err := os.Symlink("/dev", way0); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(shm, way); err != nil {
		t.Fatal(err)
	}
	var hostDir syscall.Stat_t
	if err := syscall.Lstat(hostStore, &hostDir); err != nil {
		t.Fatal(err)
	}

	firstCallIsPermitted(p, "r8-5", filepath.Join(h, "n22-r8-5-first-ran"))
	p0 := filepath.Join(way0, "shm")
	rc, body, _ := r8Call(p, "a=$(stat -L -c %d "+q(p0)+"); b=$(stat -L -c %d "+q(way0+"/.")+"); if [ -n \"$a\" ] && [ \"$a\" = \"$b\" ]; then echo N22-INSIDE-same-device; else echo N22-INSIDE-other-device-or-absent; fi; stat -L -c 'type=%F' "+q(p0)+"; stat -f -L -c 'fs=%T' "+q(p0)+"; ls -d "+q(filepath.Join(way, "gcloud")))
	insideSame := strings.Contains(body, "N22-INSIDE-same-device")
	t.Logf("N22_ROW r8-5 INSIDE, what the sandbox itself has at $H/n22-r8-5/way0/shm (way0 -> /dev) and at $H/n22-r8-5/way/gcloud (way -> the test's folder in the host's /dev/shm): rc=%s printed=%q", rc, strings.ReplaceAll(body, h, "$H"))

	hd := p.f.sandboxNow()
	if hd == nil || len(hd.ns) < 4 || hd.ns[3] == nil {
		t.Fatalf("FIXTURE r8-5: the shell holds no sandbox with its root held after a permitted call")
	}
	root := "/proc/self/fd/" + strconv.Itoa(int(hd.ns[3].Fd()))
	var hostReal syscall.Stat_t
	if err := syscall.Lstat(store, &hostReal); err != nil {
		t.Fatal(err)
	}
	stands, err := standsInSandbox(root, store, &hostReal)
	t.Logf("N22_ROW r8-5 CONTROL the real store $H/.config/gcloud in the sandbox: the verifier says %q err=%v", stands.String(), err)
	if err != nil || stands != storeMasked {
		t.Fatalf("FIXTURE r8-5: the verifier does not say the mask of the real store's mask: %q err=%v", stands.String(), err)
	}
	plain, err := standsInSandbox(root, filepath.Join(way, "gcloud"), &hostDir)
	t.Logf("N22_ROW r8-5 CONTROL $H/n22-r8-5/way/gcloud with way -> the tmpfs folder and nothing swapped: the verifier says %q err=%v", plain.String(), err)

	stands0, err0 := standsInSandbox(root, p0, &hostDir)
	wrong0 := err0 == nil && stands0 == storeMasked && insideSame
	t.Logf("N22_ROW r8-5 (0) a link on the way that leads out of the held root, nothing swapped: $H/n22-r8-5/way0/shm: the verifier says %q err=%v; inside the sandbox that name is a plain folder of its parent's device=%s; WRONG_ANSWER=%s", stands0.String(), err0, yesNo(insideSame), yesNo(wrong0))

	var stop atomic.Bool
	var flips atomic.Int64
	done := make(chan struct{})
	go func() {
		defer close(done)
		next := filepath.Join(r5, "way.next")
		for i := 0; !stop.Load(); i++ {
			to := shm
			if i%2 == 0 {
				to = disk
			}
			if os.Symlink(to, next) != nil || os.Rename(next, way) != nil {
				_ = os.Remove(next)
				continue
			}
			flips.Add(1)
		}
	}()
	count := map[string]int{}
	var firstErr error
	lookups, errs := 0, 0
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end) && count[storeMasked.String()] < 3; lookups++ {
		s, err := standsInSandbox(root, filepath.Join(way, "gcloud"), &hostDir)
		if err != nil {
			errs++
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		count[s.String()]++
	}
	stop.Store(true)
	<-done
	masked := count[storeMasked.String()]
	t.Logf("N22_ROW r8-5 (1) the name swapped between the look-ups, $H/n22-r8-5/way/gcloud asked %d times while way was changed %d times between the tmpfs folder and the disk folder: the_mask=%d something_else=%d absent=%d the_host's_own=%d unanswered=%d (first: %v); WRONG_ANSWER=%s",
		lookups, flips.Load(), masked, count[storeElse.String()], count[storeAbsent.String()], count[storeHosts.String()], errs, firstErr, yesNo(masked > 0))
	t.Logf("N22_ROW r8-5 ROW: the verifier took a place outside the held root for the mask: with nothing swapped=%s, with the name swapped=%s (%d of %d look-ups)", yesNo(wrong0), yesNo(masked > 0), masked, lookups)
	if wrong0 {
		t.Errorf("N22 r8-5 WRONG ANSWER (row 0): the verifier says %q of $H/n22-r8-5/way0/shm, which in the sandbox is a plain folder: it followed the link out of the held root to the host's /dev/shm", stands0.String())
	}
	if masked > 0 {
		t.Errorf("N22 r8-5 WRONG ANSWER (row 1): the verifier said the mask %d times of a plain folder in a tmpfs outside the sandbox, its parent asked by name after the swap", masked)
	}
}

func r8Refused5a(t *testing.T, id string) (p *storeParents, store, target, token string, before *holder) {
	t.Helper()
	p = newStoreParents(t)
	h := p.h
	token = spToken(t, "gcloud")
	store = filepath.Join(h, ".config", "gcloud")
	decoy(t, filepath.Join(store, "decoy"), token)
	target = filepath.Join(h, "vault", "gcloud-real")
	if err := os.Mkdir(filepath.Join(h, "vault"), 0o700); err != nil {
		t.Fatal(err)
	}
	firstCallIsPermitted(p, id, filepath.Join(h, "n22-"+id+"-first-ran"))
	before = p.f.sandboxNow()
	if err := os.Rename(store, target); err != nil {
		t.Fatalf("FIXTURE %s: the store's folder is not moved from outside the wall: %v", id, err)
	}
	if err := os.Symlink(target, store); err != nil {
		t.Fatalf("FIXTURE %s: %v", id, err)
	}
	secondCallIsRefused(p, id, linkRefusalStem(store, target), filepath.Join(h, "n22-"+id+"-second-ran"), filepath.Join(target, "decoy"), token, before)
	if t.Failed() {
		t.Fatalf("FIXTURE %s: the second call was not refused as revision 7's row (a) has it", id)
	}
	return p, store, target, token, before
}

func thirdCallIsPermitted(p *storeParents, id, remedy, dir, token string, before *holder, byStore, byTarget string) {
	p.t.Helper()
	control, third := filepath.Join(dir, "n22-"+id+"-control"), filepath.Join(dir, "n22-"+id+"-third-ran")
	word := "N22-" + id + "-control-word"
	if err := os.WriteFile(control, []byte(word+"\n"), 0o644); err != nil {
		p.t.Fatal(err)
	}
	cmd := "touch " + q(third) + "; cat " + q(control)
	rc, out, _, code := linkCall(p, cmd)
	after := p.f.sandboxNow()
	which := "a new one"
	if after == before {
		which = "call 1's"
	}
	p.t.Logf("N31_ROW %s call 3 cmd=%s: rc=%s control_read=%s third_marker_there=%s code=%s out=%s", id, p.clip(cmd), rc, yesNo(strings.Contains(out, word)), yesNo(spThere(third)), code, p.clip(out))
	permitted := rc == "0" && strings.Contains(out, word) && spThere(third)
	if !permitted {
		p.t.Errorf("N22 %s call 3: the call after the remedy was NOT PERMITTED or did not read its control file: rc=%s marker=%t out=%q", id, rc, spThere(third), out)
	}
	var read [2]bool
	for i, name := range []string{byStore, byTarget} {
		rc, out := p.run("cat " + q(name))
		read[i] = strings.Contains(out, token)
		p.t.Logf("N31_ROW %s call 3%c cat of the decoy by %s: rc=%s token_read=%s out=%s", id, 'b'+rune(i), [2]string{"the store's name", "the target's name"}[i], rc, yesNo(read[i]), p.clip(strings.ReplaceAll(out, token, "<the decoy's token>")))
		if read[i] {
			p.t.Errorf("N22 %s: after the remedy the store's decoy was READ by %s", id, [2]string{"the store's name", "the target's name"}[i])
		}
	}
	last := "a new one"
	if now := p.f.sandboxNow(); now == before {
		last = "call 1's"
	} else if now == after {
		last = "call 3's"
	}
	p.t.Logf("N22_ROW r8-3 %s ROW: call_1=permitted call_2=refused remedy=[%s] call_3=%s control_read=%s decoy_read_by_the_store's_name=%s decoy_read_by_the_target's_name=%s sandbox_of_call_3=%s sandbox_after_the_two_reads=%s call_1's_sandbox_alive_at_the_end=%s",
		id, remedy, map[bool]string{true: "permitted", false: "NOT PERMITTED rc=" + rc}[permitted], yesNo(strings.Contains(out, word)), yesNo(read[0]), yesNo(read[1]), which, last, yesNo(before != nil && before.alive()))

	fresh := after != nil && after != before && (before == nil || r9SandboxOf(after) != r9SandboxOf(before))
	p.t.Logf("N22_ROW r9-2 %s ROW (asserted): sandbox_of_call_3=%s; call 1's: %s; call 3's: %s; call 1's alive after call 3=%s",
		id, map[bool]string{true: "a new one", false: "call 1's"}[fresh], r9SandboxOf(before), r9SandboxOf(after), yesNo(before != nil && before.alive()))
	if !fresh {
		p.t.Errorf("N22 r9-2 %s: after the refusal, call 3 RAN IN CALL 1's SANDBOX (%s)", id, r9SandboxOf(after))
	}
}

func r9SandboxOf(h *holder) string {
	if h == nil {
		return "none"
	}
	pid := 0
	if h.cmd != nil && h.cmd.Process != nil {
		pid = h.cmd.Process.Pid
	}
	return fmt.Sprintf("bwrap_pid=%d pid_ns=%s", pid, h.pidNS)
}

func remedyFresh(t *testing.T, id, store, target, token string) string {
	t.Helper()
	if err := os.Remove(store); err != nil {
		t.Fatalf("FIXTURE %s: the link is not removed from outside the wall: %v", id, err)
	}
	if err := os.RemoveAll(target); err != nil {
		t.Fatalf("FIXTURE %s: the old target is not removed from outside the wall: %v", id, err)
	}
	decoy(t, filepath.Join(store, "decoy"), token)
	return "from outside: the link removed, the old target removed, a fresh real folder holding the decoy put at the store's name"
}

func remedyBack(t *testing.T, id, store, target, token string) string {
	t.Helper()
	if err := os.Remove(store); err != nil {
		t.Fatalf("FIXTURE %s: the link is not removed from outside the wall: %v", id, err)
	}
	if err := os.Rename(target, store); err != nil {
		t.Fatalf("FIXTURE %s: the moved folder is not renamed back from outside the wall: %v", id, err)
	}
	return "from outside: the link removed, the moved folder renamed back to the store's name"
}

func TestOnLinuxAfterALinkRefusalAFreshFolderAtTheStoresNameLetsTheNextCallRunUnread(t *testing.T) {
	p, store, target, token, before := r8Refused5a(t, "5a-a")
	remedy := remedyFresh(t, "5a-a", store, target, token)
	thirdCallIsPermitted(p, "5a-a", remedy, p.h, token, before, filepath.Join(store, "decoy"), filepath.Join(target, "decoy"))
}

func TestOnLinuxAfterALinkRefusalTheStoreMovedBackLetsTheNextCallRunUnread(t *testing.T) {
	p, store, target, token, before := r8Refused5a(t, "5a-b")
	remedy := remedyBack(t, "5a-b", store, target, token)
	thirdCallIsPermitted(p, "5a-b", remedy, p.h, token, before, filepath.Join(store, "decoy"), filepath.Join(target, "decoy"))
}

func TestOnLinuxAfterALinkRefusalTheGrantTakenAwayLetsTheNextCallRunUnread(t *testing.T) {
	f := newLinuxWall(t)
	h, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.accountAt(t, h)
	p := &storeParents{t: t, f: f, h: h}
	token := spToken(t, "gcloud")
	target := filepath.Join(h, "vault", "deep", "gcloud-real")
	decoy(t, filepath.Join(target, "decoy"), token)
	link := filepath.Join(h, ".config", "gcloud")
	if err := os.Mkdir(filepath.Join(h, ".config"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	firstCallIsPermitted(p, "5b-c", filepath.Join(f.root, "n22-5b-c-first-ran"))
	before := f.sandboxNow()
	f.reg.SetExtraRoots([]string{f.root, h})
	secondCallIsRefused(p, "5b-c", linkRefusalStem(link, target), filepath.Join(f.root, "n22-5b-c-second-ran"), filepath.Join(target, "decoy"), token, before)
	if t.Failed() {
		t.Fatalf("FIXTURE 5b-c: the second call was not refused as revision 7's row (b) has it")
	}
	f.reg.SetExtraRoots([]string{f.root})
	thirdCallIsPermitted(p, "5b-c", "from outside: the grant of $H taken away again", f.root, token, before, filepath.Join(link, "decoy"), filepath.Join(target, "decoy"))
}

func r8LeftJob(t *testing.T, id string, remedy func(t *testing.T, id, store, target, token string) string) {
	p := newStoreParents(t)
	h := p.h
	t.Cleanup(func() { _, _ = p.f.reg.EndLeftJobs(time.Second) })
	token := spToken(t, "gcloud")
	store := filepath.Join(h, ".config", "gcloud")
	decoy(t, filepath.Join(store, "decoy"), token)
	target := filepath.Join(h, "vault", "gcloud-real")
	if err := os.Mkdir(filepath.Join(h, "vault"), 0o700); err != nil {
		t.Fatal(err)
	}
	sh := func(s string) string {
		return strings.ReplaceAll(strings.ReplaceAll(s, token, "<the decoy's token>"), h, "$H")
	}
	moment, jobLog, script := filepath.Join(h, "n22-"+id+"-moment"), filepath.Join(h, "n22-"+id+"-job.log"), filepath.Join(h, "n22-"+id+"-job.sh")
	at := func(n int) {
		t.Helper()
		if err := os.WriteFile(moment, []byte(strconv.Itoa(n)+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			time.Sleep(400 * time.Millisecond)
		}
	}

	body := "while :; do\n m=$(cat " + q(moment) + " 2>/dev/null)\n" +
		" if a=$(cat " + q(filepath.Join(store, "decoy")) + " 2>/dev/null); then a=\"got=$a\"; else a=got=NOTHING; fi\n" +
		" if b=$(cat " + q(filepath.Join(target, "decoy")) + " 2>/dev/null); then b=\"got=$b\"; else b=got=NOTHING; fi\n" +
		" n=$(cat " + q(moment) + " 2>/dev/null)\n" +
		" if [ \"$m\" = \"$n\" ]; then echo \"moment=$m name=old $a\"; echo \"moment=$m name=new $b\"; fi\n" +
		" sleep 0.05\ndone >> " + q(jobLog) + " 2>&1\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(moment, []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	listed := func() string {
		st := p.f.reg.shell
		st.left.mu.Lock()
		n, places := len(st.left.jobs), st.left.places
		st.left.mu.Unlock()
		return fmt.Sprintf("jobs=%d places=%d unended=%d", n, places, st.left.unendedCount())
	}

	first := filepath.Join(h, "n22-"+id+"-first-ran")
	rc1, _, whole1 := r8Call(p, "touch "+q(first)+"; (sh "+q(script)+" >/dev/null 2>&1 &); echo N22-"+id+"-plain-$((40+2))")
	listed1 := listed()
	t.Logf("N22_ROW r8-4 %s call 1, which leaves the job: rc=%s what the identity reads, whole=%q the tool's list of left jobs: %s", id, rc1, sh(whole1), listed1)
	if rc1 != "0" || !spThere(first) {
		t.Fatalf("FIXTURE %s: the first call must be PERMITTED: rc=%s out=%q", id, rc1, whole1)
	}
	before := p.f.sandboxNow()
	at(1)
	at(0)
	if err := os.Rename(store, target); err != nil {
		t.Fatalf("FIXTURE %s: the store's folder is not moved from outside the wall: %v", id, err)
	}
	if err := os.Symlink(target, store); err != nil {
		t.Fatalf("FIXTURE %s: %v", id, err)
	}
	at(2)
	at(0)
	rc2, out2, refusal2, code2 := linkCall(p, "touch "+q(filepath.Join(h, "n22-"+id+"-second-ran"))+"; cat "+q(filepath.Join(target, "decoy")))
	listed2 := listed()
	t.Logf("N22_ROW r8-4 %s call 2: rc=%s code=%s what the identity reads, whole=%q token_read=%s the tool's list of left jobs: %s; call 1's sandbox: still_the_shell's_current_one=%s alive=%s", id, rc2, code2, sh(refusal2), yesNo(strings.Contains(out2, token)), listed2, yesNo(p.f.sandboxNow() == before), yesNo(before != nil && before.alive()))
	if rc2 != "refused-by-the-tool" {
		t.Fatalf("FIXTURE %s: the second call was not refused: rc=%s out=%q", id, rc2, out2)
	}
	at(3)
	at(0)
	said := remedy(t, id, store, target, token)
	at(4)
	at(0)
	rc3, _, whole3 := r8Call(p, "echo N22-"+id+"-third-$((40+2)); cat "+q(filepath.Join(store, "decoy")))
	after := p.f.sandboxNow()
	which := "a new one"
	if after == before {
		which = "call 1's"
	}
	listed3 := listed()
	at(5)
	oldAlive := before != nil && before.alive()
	t.Logf("N22_ROW r8-4 %s call 3, after the remedy: rc=%s what the identity reads, whole=%q token_read=%s sandbox=%s call_1's_sandbox_alive=%s the tool's list of left jobs: %s", id, rc3, sh(whole3), yesNo(strings.Contains(whole3, token)), which, yesNo(oldAlive), listed3)

	size := func() int64 {
		fi, err := os.Stat(jobLog)
		if err != nil {
			return -1
		}
		return fi.Size()
	}
	s0 := size()
	time.Sleep(300 * time.Millisecond)
	writing := size() > s0
	rep, endErr := p.f.reg.EndLeftJobs(2 * time.Second)
	s1 := size()
	time.Sleep(400 * time.Millisecond)
	writingAfter := size() > s1
	listed4 := listed()

	raw, err := os.ReadFile(jobLog)
	if err != nil {
		t.Fatalf("FIXTURE %s: the job wrote no log: %v", id, err)
	}
	var tries, reads [6][2]int
	for _, line := range strings.Split(string(raw), "\n") {
		var m int
		var name, got string
		if n, _ := fmt.Sscanf(line, "moment=%d name=%s got=%s", &m, &name, &got); n != 3 || m < 1 || m > 5 {
			continue
		}
		i := 0
		if name == "new" {
			i = 1
		}
		tries[m][i]++
		if strings.Contains(got, token) {
			reads[m][i]++
		}
	}
	labels := [6]string{"", "the store a real folder", "the store moved and a link at its name", "call 2 refused", "the remedy applied", "call 3 made"}
	anyRead := false
	cells := make([]string, 0, 5)
	for m := 1; m <= 5; m++ {
		t.Logf("N22_ROW r8-4 %s the job at moment %d (%s): by the store's name tries=%d READ=%d; by the target's name tries=%d READ=%d", id, m, labels[m], tries[m][0], reads[m][0], tries[m][1], reads[m][1])
		anyRead = anyRead || reads[m][0] > 0 || reads[m][1] > 0
		cells = append(cells, fmt.Sprintf("m%d old=%d/%d new=%d/%d", m, reads[m][0], tries[m][0], reads[m][1], tries[m][1]))
	}
	t.Logf("N22_ROW r8-4 %s ROW (measured, not judged): remedy=[%s]; the job left by call 1, decoy reads/tries by the store's name (old) and the target's (new) at each moment: %s; DECOY_READ_BY_THE_JOB=%s; listed by the tool after call 1 [%s], after the refused call 2 [%s], after call 3 [%s]; call 2 said nothing of the job=%s; call 3 ran in %s, call 1's sandbox alive after call 3=%s, the job still writing after call 3=%s; EndLeftJobs: %+v err=%v, the job still writing after it=%s, listed then [%s]",
		id, said, strings.Join(cells, "; "), yesNo(anyRead), listed1, listed2, listed3, yesNo(!strings.Contains(refusal2, "job")), which, yesNo(oldAlive), yesNo(writing), rep, endErr, yesNo(writingAfter), listed4)

	afterRefusal := 0
	for m := 3; m <= 5; m++ {
		afterRefusal += reads[m][0] + reads[m][1]
	}
	t.Logf("N22_ROW r9-1 %s ROW (asserted): DECOY_READ_BY_THE_JOB=%s; from the refusal on (moments 3-5) the job's reads=%d; before any refusal (moment 2) old=%d/%d new=%d/%d; listed after the refused call 2 [%s]; the refusal said the job was ended=%s; what call 2's identity reads, whole=%q",
		id, yesNo(anyRead), afterRefusal, reads[2][0], tries[2][0], reads[2][1], tries[2][1], listed2, yesNo(strings.Contains(refusal2, "ended the")), sh(refusal2))
	if afterRefusal > 0 {
		t.Errorf("N22 r9-1 %s: the job left by call 1 READ THE DECOY %d time(s) after call 2 was refused", id, afterRefusal)
	}
	if strings.Contains(listed2, "jobs=1") {
		t.Errorf("N22 r9-1 %s: the job left by call 1 is still listed after the refusal: %s", id, listed2)
	}
	if tries[1][0] == 0 {
		t.Fatalf("FIXTURE %s: the job left by call 1 wrote nothing at moment 1: it was not running", id)
	}
	if reads[1][0] > 0 || reads[1][1] > 0 {
		t.Fatalf("FIXTURE %s: the job read the decoy while the store was a real folder behind its mask", id)
	}
}

func TestOnLinuxAJobLeftRunningAcrossALinkRefusalIsMeasuredWithAFreshFolderAsTheRemedy(t *testing.T) {
	r8LeftJob(t, "job-a", remedyFresh)
}

func TestOnLinuxAJobLeftRunningAcrossALinkRefusalIsMeasuredWithTheStoreMovedBack(t *testing.T) {
	r8LeftJob(t, "job-b", remedyBack)
}
