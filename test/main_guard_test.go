package test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// main_guard_test.go — one gate at a time, and only a gated commit on main,
// held by the gate and by the repository instead of by notes.
//
// The lock is test/gate-lock.sh, taken by a full gate and by a landing
// chain; the hook is test/support/landing/main-guard.sh, the shared
// checkout's reference-transaction hook. Both are driven here as they ship:
// the gate script itself, and a real repository with the hook in it.

// guardRig is where flock exists: the lock is util-linux's, and the gate
// says once that it is not serialized where there is none.
func guardRig(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the gate lock is flock(1), and the shared checkout it guards is on Linux: nothing to prove on " + runtime.GOOS)
	}
	for _, tool := range []string{"flock", "git", "sha256sum"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Fatalf("%s is not on the path, and the guard cannot be proved without it: %v", tool, err)
		}
	}
}

// cleanEnv is the environment without any gate lock a surrounding gate or
// chain handed down: the rig's lock is its own.
func cleanEnv(extra ...string) []string {
	var env []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "AII_GATE_") || strings.HasPrefix(kv, "GATE_ONLY=") || strings.HasPrefix(kv, "EVIDENCE_DIR=") || strings.HasPrefix(kv, "GIT_") {
			continue
		}
		env = append(env, kv)
	}
	return append(env, extra...)
}

func lockFree(lock string) bool {
	return exec.Command("flock", "-n", lock, "true").Run() == nil
}

func waitFor(t *testing.T, what string, within time.Duration, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(within); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("waited %s for %s", within, what)
}

// TWO GATES STARTED TOGETHER: THE SECOND WAITS, AND SAYS FOR WHOM. The
// stage is the gate's own self-test stage, which holds the lock exactly as
// a full gate does; a one-stage run of anything else takes no lock.
func TestTwoGatesStartedTogetherTheSecondWaitsAndSaysForWhom(t *testing.T) {
	guardRig(t)
	root := repoRoot(t)
	if err := exec.Command("git", "-C", root, "rev-parse", "--git-dir").Run(); err != nil {
		t.Skip("an extracted source archive: the gate refuses without a tree, which the gate's own test proves")
	}
	scratch := t.TempDir()
	lock, hold := filepath.Join(scratch, "gate.lock"), filepath.Join(scratch, "hold")
	gate := func(who, only, hold string) (*exec.Cmd, *lockedBuffer) {
		cmd := gateCommand(t, context.Background(), root, gateTmpParent(t), cleanEnv("GATE_ONLY="+only, "AII_GATE_LOCK="+lock, "AII_GATE_WHO="+who, "AII_GATE_SELFTEST_HOLD="+hold))
		out := &lockedBuffer{}
		cmd.Stdout, cmd.Stderr = out, out
		return cmd, out
	}
	// The first gate holds for as long as the file stands.
	write(t, scratch, "hold", "the first gate runs while this stands\n")
	first, firstOut := gate("first", "selftest-lock", hold)
	if err := first.Start(); err != nil {
		t.Fatal(err)
	}
	firstEnded := make(chan struct{})
	go func() { _ = first.Wait(); close(firstEnded) }()
	running := func(ended chan struct{}) bool {
		select {
		case <-ended:
			return false
		default:
			return true
		}
	}
	waitFor(t, "the first gate to hold the lock", 60*time.Second, func() bool {
		holder, _ := os.ReadFile(lock + ".holder")
		return strings.HasPrefix(string(holder), "who=first ") && !lockFree(lock)
	})

	// A one-stage run is not a gate: it takes no lock and waits on none.
	stage, stageOut := gate("stage", "selftest", "")
	if err := stage.Run(); err != nil || !running(firstEnded) || strings.Contains(stageOut.String(), "gate lock") {
		t.Fatalf("A ONE-STAGE RUN WAITED ON THE GATE LOCK, OR TOOK IT (%v; the first gate still running: %v)\n%s", err, running(firstEnded), stageOut)
	}

	second, secondOut := gate("second", "selftest-lock", "")
	if err := second.Start(); err != nil {
		t.Fatal(err)
	}
	secondEnded := make(chan struct{})
	go func() { _ = second.Wait(); close(secondEnded) }()
	waitFor(t, "the second gate to say it is waiting", 60*time.Second, func() bool {
		return strings.Contains(secondOut.String(), "gate lock: waiting; held by: who=first what=gate of ")
	})
	if !running(secondEnded) || !running(firstEnded) || strings.Contains(secondOut.String(), "gate-selftest-lock") || strings.Contains(secondOut.String(), "GATE_RESULT") {
		t.Fatalf("THE SECOND GATE DID NOT WAIT FOR THE FIRST:\n%s", secondOut)
	}
	if strings.Contains(secondOut.String(), "token=") {
		t.Errorf("the waiting gate printed the holder's token:\n%s", secondOut)
	}

	// The first ends; the second takes the lock and runs.
	if err := os.Remove(hold); err != nil {
		t.Fatal(err)
	}
	for name, ended := range map[string]chan struct{}{"first": firstEnded, "second": secondEnded} {
		select {
		case <-ended:
		case <-time.After(120 * time.Second):
			t.Fatalf("the %s gate did not end:\nfirst:\n%s\nsecond:\n%s", name, firstOut, secondOut)
		}
	}
	for name, out := range map[string]*lockedBuffer{"first": firstOut, "second": secondOut} {
		if !strings.Contains(out.String(), "GATE_RESULT_PASS") || !strings.Contains(out.String(), "gate lock: held (") {
			t.Errorf("the %s gate did not take the lock and pass:\n%s", name, out)
		}
	}
	// Nothing has to remember to release: the holder goes with its gate.
	waitFor(t, "the lock to be free once both gates are gone", 10*time.Second, func() bool { return lockFree(lock) })
}

// lockedBuffer is output read while its process still writes.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// guardedRepo is a repository with the guard in force as it is installed:
// main at one commit, and the hook a copy of the shipped file.
type guardedRepo struct {
	t                   *testing.T
	dir, lock, evidence string
	token               string // a holder's token, when the mover is to hold the lock
}

func newGuardedRepo(t *testing.T) *guardedRepo {
	t.Helper()
	return newGuardedRepoFrom(t, filepath.Join(repoRoot(t), "test", "support", "landing"))
}

// newGuardedRepoFrom is newGuardedRepo with the guard installed from another
// landing folder: a changed copy of the shipped guard, for a control.
func newGuardedRepoFrom(t *testing.T, landing string) *guardedRepo {
	t.Helper()
	guardRig(t)
	base := t.TempDir()
	r := &guardedRepo{t: t, dir: filepath.Join(base, "repo"), lock: filepath.Join(base, "gate.lock"), evidence: filepath.Join(base, "records")}
	for _, d := range []string{r.dir, r.evidence} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	r.git("init", "-q", "-b", "main")
	r.commit("the first commit")
	install := exec.Command("sh", filepath.Join(landing, "install-main-guard.sh"), r.dir)
	if out, err := install.CombinedOutput(); err != nil || !strings.Contains(string(out), "main guard in force") {
		t.Fatalf("installing the guard: %v\n%s", err, out)
	}
	return r
}

// guardOperator stands in for the operator's address in every rig command
// (AII_OPERATOR_ADDRESS): the guard's own default names the real one, which
// no file under test/ may hold.
const guardOperator = "operator@example.invalid"

func (r *guardedRepo) run(args ...string) (string, error) { return r.runWith(nil, args...) }

// runWith is run with more environment: a commit's author and committer.
func (r *guardedRepo) runWith(extra []string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-c", "user.name=rig", "-c", "user.email=rig@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = r.dir
	env := cleanEnv("AII_GATE_LOCK="+r.lock, "AII_GATE_EVIDENCE="+filepath.Join(r.evidence, "*-evidence.*"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
		"AII_OPERATOR_ADDRESS="+guardOperator)
	if r.token != "" {
		env = append(env, "AII_GATE_LOCK_TOKEN="+r.token)
	}
	cmd.Env = append(env, extra...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (r *guardedRepo) git(args ...string) string {
	r.t.Helper()
	out, err := r.run(args...)
	if err != nil {
		r.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(out)
}

var guardCommits int

// commit makes one commit on the current branch and returns it.
func (r *guardedRepo) commit(subject string) string {
	r.t.Helper()
	guardCommits++
	name := fmt.Sprintf("file-%d.txt", guardCommits) // a file of its own: a rebase of one commit over another never conflicts
	write(r.t, r.dir, name, subject+"\n")
	r.git("add", name)
	r.git("commit", "-q", "-m", subject)
	return r.git("rev-parse", "HEAD")
}

// candidate is a commit one ahead of main on a branch of its own, with
// main checked out again: what a landing fast-forwards to.
func (r *guardedRepo) candidate(name string) string {
	r.t.Helper()
	r.git("checkout", "-q", "-b", name, "main")
	c := r.commit("the work of " + name)
	r.git("checkout", "-q", "main")
	return c
}

// record writes a gate's record for commit as test/gate.sh writes one, and
// seals it with the shipped sealer. alter changes it first.
func (r *guardedRepo) record(name, commit string, alter func(header, verdict *string)) string {
	r.t.Helper()
	dir := filepath.Join(r.evidence, name+"-evidence.rig")
	header := fmt.Sprintf(`gate commit=%s tree=%s dirty=no go="go version rig" toolchain=/rig/go asked=/rig/go host=rig scope=full started=2026-10-12T00:00:00Z`,
		commit, r.git("rev-parse", commit+"^{tree}"))
	verdict := "verdict=PASS ended=2026-10-12T00:10:00Z"
	if alter != nil {
		alter(&header, &verdict)
	}
	write(r.t, dir, "gate.log", header+"\nstage=scope start=x end=y exit=0 log=scope.log\n"+verdict+"\n")
	write(r.t, dir, "scope.log", "ok\n")
	seal := exec.Command("sh", filepath.Join(repoRoot(r.t), "test", "evidence-seal.sh"), dir)
	if out, err := seal.CombinedOutput(); err != nil {
		r.t.Fatalf("sealing the rig's record: %v\n%s", err, out)
	}
	return dir
}

// refused is a move of main that the guard refuses: it returns what was
// said, and puts the checkout back as the refusal says how. A refused
// fast-forward or reset has already written its files (git runs no hook
// before that), which is why the refusal carries the remedy.
func (r *guardedRepo) refused(args ...string) string {
	r.t.Helper()
	out, err := r.run(args...)
	if err == nil || !strings.Contains(out, "main-guard: REFUSED: ") {
		r.t.Fatalf("MAIN MOVED, OR THE GUARD DID NOT SAY IT REFUSED (git %s): %v\n%s", strings.Join(args, " "), err, out)
	}
	if !strings.Contains(out, "'git reset --hard HEAD' in this checkout puts them back") {
		r.t.Fatalf("the refusal does not say how the checkout is put back:\n%s", out)
	}
	r.git("reset", "-q", "--hard", "HEAD")
	if left := r.git("status", "--porcelain"); left != "" {
		r.t.Fatalf("the remedy the refusal names left the checkout dirty:\n%s", left)
	}
	return out
}

func (r *guardedRepo) mainIs(want, why string) {
	r.t.Helper()
	if got := r.git("rev-parse", "main"); got != want {
		r.t.Fatalf("%s: main is %s, want %s", why, got, want)
	}
}

// A FAST-FORWARD OF AN UNGATED COMMIT IS REFUSED BY NAME, by whatever
// command moves main; a gated one lands; and nothing else in the
// repository is held.
func TestMainTakesOnlyACommitWithASealedFullScopePassRecord(t *testing.T) {
	r := newGuardedRepo(t)
	first := r.git("rev-parse", "main")
	c := r.candidate("ungated")

	if out, err := r.run("branch", "-f", "elsewhere", "ungated"); err != nil {
		t.Fatalf("A BRANCH THAT IS NOT MAIN WAS HELD: %v\n%s", err, out)
	}
	for _, move := range [][]string{
		{"merge", "-q", "--ff-only", "ungated"},
		{"update-ref", "refs/heads/main", c},
		{"reset", "-q", "--hard", c},
	} {
		if out := r.refused(move...); !strings.Contains(out, "main-guard: REFUSED: "+c+" has no sealed, full-scope PASS record") {
			t.Fatalf("AN UNGATED COMMIT WAS REFUSED WITHOUT ITS NAME (git %s):\n%s", strings.Join(move, " "), out)
		}
		r.mainIs(first, "after the refused git "+move[0])
	}
	// What a refused fast-forward leaves, before the remedy: the files of
	// the commit that did not land, staged. Said, not hidden.
	if _, err := r.run("merge", "-q", "--ff-only", "ungated"); err == nil {
		t.Fatal("rig: the fast-forward is refused")
	}
	if left := r.git("status", "--porcelain"); left == "" {
		t.Log("this git left a refused fast-forward's checkout clean; the refusal's remedy is then a no-op")
	}
	r.git("reset", "-q", "--hard", "HEAD")
	// A commit made on main itself is a move of main like any other.
	write(t, r.dir, "direct.txt", "typed on main\n")
	r.git("add", "direct.txt")
	r.refused("commit", "-q", "-m", "a commit made on main")
	r.mainIs(first, "after the refused commit on main")
	if out := r.refused("update-ref", "-d", "refs/heads/main"); !strings.Contains(out, "main is not deleted") {
		t.Fatalf("the refusal of a deletion does not say so:\n%s", out)
	}

	// Every record that is not a sealed, full-scope PASS of this commit and
	// tree is no record.
	other := r.candidate("another")
	short := map[string]func(header, verdict *string){
		"a one-stage receipt":   func(h, _ *string) { *h = strings.Replace(*h, "scope=full", "scope=sdkcompat", 1) },
		"a dirty tree":          func(h, _ *string) { *h = strings.Replace(*h, "dirty=no", "dirty=yes", 1) },
		"a failed gate":         func(_, v *string) { *v = "verdict=FAIL ended=2026-10-12T00:10:00Z" },
		"a pass later unsealed": func(_, v *string) { *v += "\nverdict=FAIL ended=2026-10-12T00:10:01Z (unsealed)" },
		"another commit's tree": func(h, _ *string) {
			*h = strings.Replace(*h, r.git("rev-parse", c+"^{tree}"), r.git("rev-parse", other+"^{tree}"), 1)
		},
		"another commit": func(h, _ *string) { *h = strings.Replace(*h, c, other, 1) },
	}
	for name, alter := range short {
		dir := r.record("short", c, alter)
		r.refused("merge", "-q", "--ff-only", "ungated")
		r.mainIs(first, "after "+name)
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
	// A record changed after its seal.
	dir := r.record("broken", c, nil)
	write(t, dir, "scope.log", "FAIL, edited after the seal\n")
	r.refused("merge", "-q", "--ff-only", "ungated")
	r.mainIs(first, "after the broken seal")
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}

	// The gated commit lands, and says under which record.
	good := r.record("good", c, nil)
	out, err := r.run("merge", "-q", "--ff-only", "ungated")
	if err != nil || !strings.Contains(out, "main-guard: main moves to "+c) || !strings.Contains(out, good) {
		t.Fatalf("A GATED COMMIT DID NOT LAND, OR DID NOT SAY UNDER WHICH RECORD: %v\n%s", err, out)
	}
	r.mainIs(c, "after the gated fast-forward")
	if !lockFree(r.lock) {
		t.Errorf("the hook kept the gate lock after the move")
	}
}

// A GATED COMMIT FROM A SESSION THAT DOES NOT HOLD THE LOCK IS REFUSED
// WHILE A CUT HOLDS IT; whoever holds it moves main; and the same commit
// lands after the cut with no note posted.
func TestMainDoesNotMoveUnderSomeoneElsesHoldOfTheGateLock(t *testing.T) {
	r := newGuardedRepo(t)
	first := r.git("rev-parse", "main")
	c := r.candidate("gated")
	r.record("gated", c, nil)

	// The cut: a shell that takes the lock as a chain does, says its token
	// (what it hands to what it starts), and holds until its input closes.
	cut := exec.Command("sh", "-c", `. "$1/test/gate-lock.sh"; gate_lock_take cut "the release cut" || exit 1; echo "$AII_GATE_LOCK_TOKEN"; read -r _`, "cut", repoRoot(t))
	cut.Env = cleanEnv("AII_GATE_LOCK=" + r.lock)
	stdin, err := cut.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cut.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cut.Start(); err != nil {
		t.Fatal(err)
	}
	ended := false
	end := func() {
		if !ended {
			ended = true
			_ = stdin.Close()
			_ = cut.Wait()
		}
	}
	defer end()
	line := make([]byte, 256)
	n, err := stdout.Read(line)
	token := strings.TrimSpace(string(line[:n]))
	if err != nil || token == "" || lockFree(r.lock) {
		t.Fatalf("rig: the cut holds the lock and says its token: %q, %v, lock free %v", token, err, lockFree(r.lock))
	}

	out := r.refused("merge", "-q", "--ff-only", "gated")
	if !strings.Contains(out, "main-guard: REFUSED: the gate lock is held by: who=cut what=the release cut") {
		t.Fatalf("THE REFUSAL UNDER A CUT'S HOLD DID NOT SAY WHO HOLDS THE LOCK:\n%s", out)
	}
	if strings.Contains(out, token) {
		t.Errorf("the refusal printed the holder's token:\n%s", out)
	}
	r.mainIs(first, "under the cut's hold")

	// Whoever holds the lock moves main: the cut's own commit, gated.
	mine := r.candidate("the-cuts-own")
	r.record("cuts-own", mine, nil)
	r.token = token
	if out, err := r.run("merge", "-q", "--ff-only", "the-cuts-own"); err != nil {
		t.Fatalf("THE HOLDER OF THE LOCK COULD NOT MOVE MAIN: %v\n%s", err, out)
	}
	r.mainIs(mine, "by the holder")
	// A token is not a record: the holder's ungated commit is refused too.
	r.git("checkout", "-q", "-b", "the-cuts-ungated", "main")
	r.commit("ungated, by the holder")
	r.git("checkout", "-q", "main")
	if out := r.refused("merge", "-q", "--ff-only", "the-cuts-ungated"); !strings.Contains(out, "has no sealed, full-scope PASS record") {
		t.Fatalf("the holder's ungated commit was refused for another reason:\n%s", out)
	}
	r.token = ""

	// The cut ends. Nobody posts anything; the first session's commit, now
	// rebased onto main as a landing rebases it, is gated and lands.
	end()
	waitFor(t, "the lock to be free once the cut is gone", 5*time.Second, func() bool { return lockFree(r.lock) })
	r.git("checkout", "-q", "gated")
	r.git("rebase", "-q", "main")
	rebased := r.git("rev-parse", "HEAD")
	r.git("checkout", "-q", "main")
	r.record("gated-again", rebased, nil)
	if out, err := r.run("merge", "-q", "--ff-only", "gated"); err != nil {
		t.Fatalf("THE SAME WORK DID NOT LAND AFTER THE CUT: %v\n%s", err, out)
	}
	r.mainIs(rebased, "after the cut")
}

// MAIN ONLY MOVES FORWARD. A record says a commit passed its gate, not that
// it holds what landed after it was gated. A gated commit drawn on an
// earlier main moved main back over everything since, with a valid record
// and no word; the landing chain asks for ancestry of its own branch, and
// a move by hand runs no chain.
func TestMainMovesOnlyToACommitThatContainsIt(t *testing.T) {
	r := newGuardedRepo(t)
	first := r.git("rev-parse", "main")

	landed := r.candidate("landed")
	r.record("landed", landed, nil)
	if out, err := r.run("merge", "-q", "--ff-only", "landed"); err != nil {
		t.Fatalf("rig: a gated commit ahead of main did not land: %v\n%s", err, out)
	}
	r.mainIs(landed, "after the first landing")

	// Work drawn on the first commit, gated there, and never rebased.
	r.git("checkout", "-q", "-b", "stale", first)
	stale := r.commit("work drawn on an earlier main")
	r.git("checkout", "-q", "main")
	r.record("stale", stale, nil)
	for _, move := range [][]string{
		{"update-ref", "refs/heads/main", stale},
		{"reset", "-q", "--hard", stale},
	} {
		out := r.refused(move...)
		if !strings.Contains(out, "main-guard: REFUSED: "+stale+" does not contain main ("+landed+")") {
			t.Fatalf("A GATED COMMIT THAT LEAVES OUT WHAT LANDED WAS REFUSED FOR ANOTHER REASON (git %s):\n%s", strings.Join(move, " "), out)
		}
		r.mainIs(landed, "after the refused git "+move[0])
	}
	// Going back to an earlier commit of main's own history is the same move.
	if out := r.refused("update-ref", "refs/heads/main", first); !strings.Contains(out, "does not contain main") {
		t.Fatalf("main moved back along its own history, or was refused for another reason:\n%s", out)
	}

	// Rebased onto main and gated again, the same work lands.
	r.git("checkout", "-q", "stale")
	r.git("rebase", "-q", "main")
	rebased := r.git("rev-parse", "HEAD")
	r.git("checkout", "-q", "main")
	r.record("stale-again", rebased, nil)
	if out, err := r.run("merge", "-q", "--ff-only", "stale"); err != nil {
		t.Fatalf("THE SAME WORK, REBASED AND GATED, DID NOT LAND: %v\n%s", err, out)
	}
	r.mainIs(rebased, "after the rebased landing")
}

// A COMMIT CARRYING THE OPERATOR'S ADDRESS DOES NOT REACH MAIN, BY ANY
// ROUTE IT WAS MADE (2026-11-14). That night the address was on eight
// admitted commits and four on main, made by commit, commit-tree,
// cherry-pick and rebase; no commit hook sees the last three, and every
// one reaches main through the guard. Each route here makes a commit whose
// author or committer is the address, written in any case, and gives it a
// sealed full-scope PASS record, so the address is all that stops it; the
// same route under an agent's own name then lands. What main already holds
// is not read again: a commit carrying the address that reached main
// without the guard does not stop the next landing.
func TestMainTakesNoCommitCarryingTheOperatorsAddressByAnyRoute(t *testing.T) {
	r := newGuardedRepo(t)
	do := func(env []string, args ...string) string {
		t.Helper()
		out, err := r.runWith(env, args...)
		if err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(out)
	}
	as := func(author, committer string) []string {
		return []string{"GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=" + author, "GIT_COMMITTER_NAME=c", "GIT_COMMITTER_EMAIL=" + committer}
	}
	const agent = "agent@example.invalid"
	work := func(branch string, env []string) {
		t.Helper()
		guardCommits++
		name := fmt.Sprintf("file-%d.txt", guardCommits)
		write(t, r.dir, name, branch+"\n")
		do(nil, "add", name)
		do(env, "commit", "-q", "-m", branch)
	}
	// Each route makes one commit from main, as the identity given, and
	// says how main is moved to it.
	routes := []struct {
		route, field      string
		author, committer string // of the refused commit
		make              func(branch string, env []string) (tip string, move []string)
	}{
		{"commit", "author", strings.ToUpper(guardOperator), agent, func(branch string, env []string) (string, []string) {
			do(nil, "checkout", "-q", "-b", branch, "main")
			work(branch, env)
			do(nil, "checkout", "-q", "main")
			return do(nil, "rev-parse", branch), []string{"merge", "-q", "--ff-only", branch}
		}},
		{"commit-tree", "committer", agent, guardOperator, func(branch string, env []string) (string, []string) {
			tip := do(env, "commit-tree", "-p", "main", "-m", branch, "main^{tree}")
			return tip, []string{"update-ref", "refs/heads/main", tip}
		}},
		{"cherry-pick", "committer", agent, guardOperator, func(branch string, env []string) (string, []string) {
			do(nil, "checkout", "-q", "-b", branch+"-source", "main")
			work(branch, as(agent, agent))
			do(nil, "checkout", "-q", "-b", branch, "main")
			do(env, "cherry-pick", branch+"-source")
			do(nil, "checkout", "-q", "main")
			return do(nil, "rev-parse", branch), []string{"merge", "-q", "--ff-only", branch}
		}},
		{"rebase", "committer", agent, guardOperator, func(branch string, env []string) (string, []string) {
			do(nil, "checkout", "-q", "-b", branch, "main")
			work(branch, as(agent, agent))
			do(env, "rebase", "-q", "--force-rebase", "main")
			do(nil, "checkout", "-q", "main")
			return do(nil, "rev-parse", branch), []string{"merge", "-q", "--ff-only", branch}
		}},
	}
	for _, c := range routes {
		before := r.git("rev-parse", "main")
		tip, move := c.make(c.route+"-carrying", as(c.author, c.committer))
		if who := do(nil, "log", "-1", "--format=%ae %ce", tip); who != c.author+" "+c.committer {
			t.Fatalf("rig: the %s route made a commit by %q, want %q", c.route, who, c.author+" "+c.committer)
		}
		r.record(c.route+"-carrying", tip, nil)
		out := r.refused(move...)
		if !strings.Contains(out, "whose author or committer is the operator's address") || !strings.Contains(out, " "+do(nil, "rev-parse", "--short", tip)+" "+c.field) {
			t.Fatalf("A COMMIT MADE BY %s WITH THE OPERATOR'S ADDRESS AS ITS %s WAS NOT REFUSED FOR IT (git %s):\n%s", strings.ToUpper(c.route), strings.ToUpper(c.field), strings.Join(move, " "), out)
		}
		if strings.Contains(strings.ToLower(out), guardOperator) {
			t.Errorf("the refusal printed the address it refuses:\n%s", out)
		}
		r.mainIs(before, "after the refused "+c.route)

		tip, move = c.make(c.route+"-own", as(agent, agent))
		r.record(c.route+"-own", tip, nil)
		if out, err := r.run(move...); err != nil {
			t.Fatalf("A COMMIT MADE BY %s UNDER AN AGENT'S OWN NAME DID NOT LAND: %v\n%s", strings.ToUpper(c.route), err, out)
		}
		r.mainIs(tip, "after the "+c.route+" made under an agent's own name")
	}

	// A commit carrying the address that is on main already (put there here
	// with the hooks turned off, as the four of 2026-11-14 got there before
	// this check) does not stop the next landing.
	do(nil, "checkout", "-q", "-b", "already", "main")
	work("already", as(guardOperator, guardOperator))
	do(nil, "checkout", "-q", "main")
	do(nil, "-c", "core.hooksPath="+t.TempDir(), "merge", "-q", "--ff-only", "already")
	next := r.candidate("after-already")
	r.record("after-already", next, nil)
	if out, err := r.run("merge", "-q", "--ff-only", "after-already"); err != nil {
		t.Fatalf("A COMMIT MAIN ALREADY HOLDS WAS READ AGAIN, AND STOPPED THE NEXT LANDING: %v\n%s", err, out)
	}
	r.mainIs(next, "after landing on top of what main already held")
}

// THE GUARD GOES WHERE GIT RUNS HOOKS (2026-11-14). The shared checkout sets
// core.hooksPath, and the installer wrote into.git/hooks whatever it said:
// a reinstall there would have left the old guard in force and said the new
// one was. Here the repository sets core.hooksPath; the installer puts the
// guard there, says so, and an ungated move of main is refused by it.
func TestTheGuardIsInstalledWhereGitRunsHooks(t *testing.T) {
	guardRig(t)
	base := t.TempDir()
	r := &guardedRepo{t: t, dir: filepath.Join(base, "repo"), lock: filepath.Join(base, "gate.lock"), evidence: filepath.Join(base, "records")}
	for _, d := range []string{r.dir, r.evidence} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	r.git("init", "-q", "-b", "main")
	first := r.commit("the first commit")
	hooks := filepath.Join(base, "hooks-in-force")
	r.git("config", "core.hooksPath", hooks)
	install := exec.Command("sh", filepath.Join(repoRoot(t), "test", "support", "landing", "install-main-guard.sh"), r.dir)
	out, err := install.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "main guard in force: "+filepath.Join(hooks, "reference-transaction")) {
		t.Fatalf("THE GUARD WAS NOT PUT WHERE core.hooksPath SAYS GIT RUNS HOOKS: %v\n%s", err, out)
	}
	c := r.candidate("ungated")
	if out := r.refused("merge", "-q", "--ff-only", "ungated"); !strings.Contains(out, c+" has no sealed, full-scope PASS record") {
		t.Fatalf("an ungated move of main was refused for another reason:\n%s", out)
	}
	r.mainIs(first, "after the refused move under core.hooksPath")
}

// "NONE" IS TRUE ONLY WHEN EVERY COMMIT WAS COMPARED, WITH THE OPERATOR'S
// OWN ADDRESS. Each case is a fresh rig with a sealed full-scope PASS record for
// the commit it would land, so only check 4 can stop it.
func TestTheGuardsAuthorshipCheckComparesEveryCommitWithTheOperatorsOwnAddress(t *testing.T) {
	landing := filepath.Join(repoRoot(t), "test", "support", "landing")
	raw, err := os.ReadFile(filepath.Join(landing, "main-guard.sh"))
	if err != nil {
		t.Fatal(err)
	}
	// The guard's own address, read from the guard so that no file under
	// test/ names it. Only the cases that need it ask for it, so every other
	// case runs against a guard without such a line.
	own := ""
	if m := regexp.MustCompile(`(?m)^operator=(\S+@\S+)$`).FindSubmatch(raw); m != nil {
		own = string(m[1])
	}
	needOwn := func(t *testing.T) {
		t.Helper()
		if own == "" {
			t.Fatal("main-guard.sh does not set operator= to an address on a line of its own; this case cannot read it")
		}
	}
	path := func(shim string) string { return "PATH=" + shim + string(os.PathListSeparator) + os.Getenv("PATH") }
	// landed makes one commit from main on a branch of its own as env, gives
	// it a record, and returns it.
	landed := func(t *testing.T, r *guardedRepo, branch string, env []string) string {
		t.Helper()
		r.git("checkout", "-q", "-b", branch, "main")
		write(t, r.dir, branch+".txt", branch+"\n")
		r.git("add", branch+".txt")
		if out, err := r.runWith(env, "commit", "-q", "-m", branch); err != nil {
			t.Fatalf("commit: %v\n%s", err, out)
		}
		tip := r.git("rev-parse", "HEAD")
		r.git("checkout", "-q", "main")
		r.record(branch, tip, nil)
		return tip
	}
	refusedWith := func(t *testing.T, r *guardedRepo, env []string, branch, want string) {
		t.Helper()
		before := r.git("rev-parse", "main")
		out, err := r.runWith(env, "merge", "-q", "--ff-only", branch)
		if err == nil || !strings.Contains(out, "main-guard: REFUSED: ") || !strings.Contains(out, want) {
			t.Fatalf("MAIN MOVED, OR WAS REFUSED FOR ANOTHER REASON THAN %q: %v\n%s", want, err, out)
		}
		if (own != "" && strings.Contains(strings.ToLower(out), strings.ToLower(own))) || strings.Contains(strings.ToLower(out), guardOperator) {
			t.Errorf("the refusal printed an address it refuses:\n%s", out)
		}
		r.git("reset", "-q", "--hard", "HEAD")
		r.mainIs(before, "after the refusal")
	}
	short := func(r *guardedRepo, c string) string { return r.git("rev-parse", "--short", c) }

	t.Run("(a) the operator's own address is refused while a stand-in is set", func(t *testing.T) {
		needOwn(t)
		r := newGuardedRepo(t)
		c := landed(t, r, "own", []string{"GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=" + strings.ToUpper(own)})
		refusedWith(t, r, nil, "own", " "+short(r, c)+" author")
	})
	t.Run("(b) a comparison that fails refuses", func(t *testing.T) {
		r := newGuardedRepo(t)
		landed(t, r, "clean", nil)
		refusedWith(t, r, []string{path(failingTool(t, "awk", "tolower", 2))}, "clean", "could not be compared")
		if out, err := r.run("merge", "-q", "--ff-only", "clean"); err != nil {
			t.Fatalf("the same commit, compared, did not land: %v\n%s", err, out)
		}
	})
	t.Run("(b) a comparison that compares nothing refuses", func(t *testing.T) {
		r := newGuardedRepo(t)
		landed(t, r, "clean", nil)
		refusedWith(t, r, []string{path(failingTool(t, "awk", "tolower", 0))}, "clean", "but the comparison of their authors read none")
	})
	t.Run("(c) a case fold that fails does not empty the address", func(t *testing.T) {
		r := newGuardedRepo(t)
		c := landed(t, r, "folded", []string{"GIT_COMMITTER_NAME=c", "GIT_COMMITTER_EMAIL=" + guardOperator})
		refusedWith(t, r, []string{path(failingTool(t, "tr", "", 2))}, "folded", " "+short(r, c)+" committer")
	})
	t.Run("(c) an empty address refuses", func(t *testing.T) {
		needOwn(t)
		mutant := t.TempDir()
		line := regexp.MustCompile(`(?m)^operator=\S+$`)
		if !line.Match(raw) {
			t.Fatal("the control could not be made: main-guard.sh has no operator= line to empty")
		}
		write(t, mutant, "main-guard.sh", string(line.ReplaceAll(raw, []byte("operator="))))
		installer, err := os.ReadFile(filepath.Join(landing, "install-main-guard.sh"))
		if err != nil {
			t.Fatal(err)
		}
		write(t, mutant, "install-main-guard.sh", string(installer))
		r := newGuardedRepoFrom(t, mutant)
		landed(t, r, "clean", nil)
		refusedWith(t, r, nil, "clean", "holds no operator's address to compare with")
	})
	t.Run("(d) an address with a space does not hide the other field", func(t *testing.T) {
		r := newGuardedRepo(t)
		c := landed(t, r, "spaced", []string{"GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=x y@example.invalid", "GIT_COMMITTER_NAME=c", "GIT_COMMITTER_EMAIL=" + guardOperator})
		if kept := r.git("log", "-1", "--format=%ae", c); kept != "x y@example.invalid" {
			t.Fatalf("rig: this git did not keep the space in the author's address (%q)", kept)
		}
		refusedWith(t, r, nil, "spaced", " "+short(r, c)+" committer")
	})
}

// A COPY THAT FAILS IS NOT AN INSTALL. The
// installer chained its copy, mode and rename with && under set -e, which
// does not stop at a failed step inside such a list, and then said "in
// force" whatever had happened. Here the copy cannot be made (the guard it
// copies is a folder, in a landing copy of its own): the installer must
// fail, must not say the guard is in force, and no hook may stand.
func TestTheGuardsInstallerSaysInForceOnlyOfWhatItInstalled(t *testing.T) {
	guardRig(t)
	repo, hooks := installerRepo(t)
	landing := t.TempDir()
	installer, err := os.ReadFile(filepath.Join(repoRoot(t), "test", "support", "landing", "install-main-guard.sh"))
	if err != nil {
		t.Fatal(err)
	}
	write(t, landing, "install-main-guard.sh", string(installer))
	if err := os.MkdirAll(filepath.Join(landing, "main-guard.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("sh", filepath.Join(landing, "install-main-guard.sh"), repo).CombinedOutput()
	if err == nil || strings.Contains(string(out), "main guard in force") {
		t.Fatalf("A COPY THAT FAILED WAS REPORTED AS AN INSTALL: %v\n%s", err, out)
	}
	if _, err := os.Lstat(filepath.Join(hooks, "reference-transaction")); err == nil {
		t.Errorf("a hook stands after an install that failed")
	}
}

// THE INSTALLER WRITES NO FILE IT DID NOT MAKE. It
// staged its copy under a fixed name beside the hook, so whatever already
// stood at that name took part: a link was written through to its target
// and then moved into place as the hook; a folder was moved into place.
// Here each of those stands at the old staging name before the install. The
// install must leave it untouched (the link's target keeps its bytes) and
// put an executable regular file that is this guard at the hook's name.
func TestTheGuardsInstallerWritesNoFileItDidNotMake(t *testing.T) {
	guardRig(t)
	guard, err := os.ReadFile(filepath.Join(repoRoot(t), "test", "support", "landing", "main-guard.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for name, plant := range map[string]func(t *testing.T, staging string) func() string{
		"a link to a writable file": func(t *testing.T, staging string) func() string {
			target := filepath.Join(t.TempDir(), "sentinel")
			write(t, filepath.Dir(target), "sentinel", "sentinel\n")
			if err := os.Symlink(target, staging); err != nil {
				t.Fatal(err)
			}
			return func() string {
				raw, err := os.ReadFile(target)
				if err != nil || string(raw) != "sentinel\n" {
					return fmt.Sprintf("the link's target was written through (%q, %v)", raw, err)
				}
				return ""
			}
		},
		"a folder": func(t *testing.T, staging string) func() string {
			if err := os.MkdirAll(staging, 0o755); err != nil {
				t.Fatal(err)
			}
			return func() string {
				if fi, err := os.Lstat(staging); err != nil || !fi.IsDir() {
					return fmt.Sprintf("the folder at the old staging name was moved or changed (%v)", err)
				}
				return ""
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			repo, hooks := installerRepo(t)
			untouched := plant(t, filepath.Join(hooks, "reference-transaction.new"))
			out, err := exec.Command("sh", filepath.Join(repoRoot(t), "test", "support", "landing", "install-main-guard.sh"), repo).CombinedOutput()
			if err != nil || !strings.Contains(string(out), "main guard in force") {
				t.Fatalf("the install did not succeed beside a name it does not use: %v\n%s", err, out)
			}
			if why := untouched(); why != "" {
				t.Errorf("THE INSTALLER WROTE THROUGH A NAME IT DID NOT MAKE: %s\n%s", why, out)
			}
			hook := filepath.Join(hooks, "reference-transaction")
			fi, err := os.Lstat(hook)
			if err != nil || !fi.Mode().IsRegular() || fi.Mode()&0o111 == 0 {
				t.Fatalf("THE HOOK IS NOT AN EXECUTABLE REGULAR FILE: %v %v", fi, err)
			}
			if raw, err := os.ReadFile(hook); err != nil || string(raw) != string(guard) {
				t.Fatalf("the hook is not this guard (%v)", err)
			}
		})
	}
}

// AN OLDER GUARD IS REPLACED IN ONE STEP, AND ONLY WHEN NAMED. Removing the hook in force and then installing leaves
// main with no guard if any step in between fails. The installer instead
// renames the new guard over a hook whose sha256 the caller names; without
// that name, or with another, the hook in force stays as it was.
func TestTheGuardsInstallerReplacesOnlyTheHookItIsNamed(t *testing.T) {
	guardRig(t)
	guard, err := os.ReadFile(filepath.Join(repoRoot(t), "test", "support", "landing", "main-guard.sh"))
	if err != nil {
		t.Fatal(err)
	}
	repo, hooks := installerRepo(t)
	hook := filepath.Join(hooks, "reference-transaction")
	const older = "#!/bin/sh\n# an older copy of the guard\nexit 0\n"
	if err := os.WriteFile(hook, []byte(older), 0o755); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(older))
	named := hex.EncodeToString(sum[:])
	install := func(args ...string) (string, error) {
		out, err := exec.Command("sh", append([]string{filepath.Join(repoRoot(t), "test", "support", "landing", "install-main-guard.sh"), repo}, args...)...).CombinedOutput()
		return string(out), err
	}
	for _, args := range [][]string{nil, {strings.Repeat("0", 64)}} {
		out, err := install(args...)
		if err == nil || strings.Contains(out, "main guard in force") {
			t.Fatalf("A HOOK NOT NAMED BY ITS HASH WAS REPLACED (args %q): %v\n%s", args, err, out)
		}
		if !strings.Contains(out, "("+named+")") || !strings.Contains(out, "is unchanged") {
			t.Fatalf("the refusal does not name the hash of the hook it left in force (args %q):\n%s", args, out)
		}
		if raw, _ := os.ReadFile(hook); string(raw) != older {
			t.Fatalf("a refused install changed the hook in force (args %q)", args)
		}
	}
	// Named by its hash but not executable, it is no hook git runs, and so
	// no older guard.
	if err := os.Chmod(hook, 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := install(named); err == nil || strings.Contains(out, "main guard in force") {
		t.Fatalf("A HOOK THAT IS NOT EXECUTABLE WAS REPLACED AS AN OLDER GUARD: %v\n%s", err, out)
	}
	if err := os.Chmod(hook, 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := install(named)
	if err != nil || !strings.Contains(out, "main guard in force: "+hook) {
		t.Fatalf("THE OLDER GUARD, NAMED BY ITS HASH, WAS NOT REPLACED: %v\n%s", err, out)
	}
	fi, err := os.Lstat(hook)
	if err != nil || !fi.Mode().IsRegular() || fi.Mode()&0o111 == 0 {
		t.Fatalf("the hook is not an executable regular file after the replace: %v %v", fi, err)
	}
	if raw, err := os.ReadFile(hook); err != nil || string(raw) != string(guard) {
		t.Fatalf("the hook is not this guard after the replace (%v)", err)
	}
}

// A LINK AT THE HOOK'S NAME IS REFUSED, even one that points at this guard's own bytes: the
// file git runs would be whatever the link's target later holds.
func TestTheGuardsInstallerRefusesALinkAtTheHooksName(t *testing.T) {
	guardRig(t)
	guard, err := os.ReadFile(filepath.Join(repoRoot(t), "test", "support", "landing", "main-guard.sh"))
	if err != nil {
		t.Fatal(err)
	}
	repo, hooks := installerRepo(t)
	target := filepath.Join(t.TempDir(), "guard-elsewhere")
	if err := os.WriteFile(target, guard, 0o755); err != nil {
		t.Fatal(err)
	}
	hook := filepath.Join(hooks, "reference-transaction")
	if err := os.Symlink(target, hook); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("sh", filepath.Join(repoRoot(t), "test", "support", "landing", "install-main-guard.sh"), repo).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "is a link") {
		t.Fatalf("A LINK AT THE HOOK'S NAME WAS NOT REFUSED: %v\n%s", err, out)
	}
	if fi, err := os.Lstat(hook); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the refused install changed what stands at the hook's name (%v)", err)
	}
}

// A STOP AFTER THE RENAME PUTS THE OLD GUARD BACK: the hook that stood is kept in a file of the
// installer's own until the new one is read back. Here an mv stands first on
// the path that renames the staged guard into place and then takes its
// execute bit away, so the reading after the rename fails. The hook that
// stood must be in force again, byte for byte and executable, and no file
// of the installer's own may be left behind.
func TestTheGuardsInstallerPutsTheOldGuardBackWhenAReadingAfterTheRenameFails(t *testing.T) {
	guardRig(t)
	repo, hooks := installerRepo(t)
	hook := filepath.Join(hooks, "reference-transaction")
	const older = "#!/bin/sh\n# an older copy of the guard\nexit 0\n"
	if err := os.WriteFile(hook, []byte(older), 0o755); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(older))
	named := hex.EncodeToString(sum[:])
	realMv, err := exec.LookPath("mv")
	if err != nil {
		t.Fatal(err)
	}
	shim := t.TempDir()
	write(t, shim, "mv", "#!/bin/sh\n'"+realMv+"' \"$@\" || exit $?\nfor last; do :; done\n"+
		"case \"$*\" in *.reference-transaction.kept.*) ;; *.reference-transaction.*) chmod 644 \"$last\" ;; esac\n")
	if err := os.Chmod(filepath.Join(shim, "mv"), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", filepath.Join(repoRoot(t), "test", "support", "landing", "install-main-guard.sh"), repo, named)
	cmd.Env = append(os.Environ(), "PATH="+shim+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "the hook that stood is back in force ("+named+")") {
		t.Fatalf("A STOP AFTER THE RENAME DID NOT PUT THE OLD GUARD BACK: %v\n%s", err, out)
	}
	fi, err := os.Lstat(hook)
	if err != nil || !fi.Mode().IsRegular() || fi.Mode()&0o111 == 0 {
		t.Fatalf("the hook put back is not an executable regular file: %v %v", fi, err)
	}
	if raw, err := os.ReadFile(hook); err != nil || string(raw) != older {
		t.Fatalf("the hook put back is not the hook that stood (%v)", err)
	}
	left, _ := filepath.Glob(filepath.Join(hooks, ".reference-transaction.*"))
	if len(left) != 0 {
		t.Errorf("the installer left files of its own behind: %v", left)
	}
}

// A KEPT COPY THAT CANNOT BE REMOVED IS NO REFUSAL.
// After the new guard is read back, the installer removes its kept copy of
// the hook that stood. Here an rm that fails on that copy alone stands first
// on the path: the new guard must be in force and said so with its hash,
// the copy's path named, and the exit 3, not 1, so no caller reads it as
// "the old guard is back".
func TestTheGuardsInstallerSaysWhatStandsWhenItsKeptCopyCannotBeRemoved(t *testing.T) {
	guardRig(t)
	guard, err := os.ReadFile(filepath.Join(repoRoot(t), "test", "support", "landing", "main-guard.sh"))
	if err != nil {
		t.Fatal(err)
	}
	repo, hooks := installerRepo(t)
	hook := filepath.Join(hooks, "reference-transaction")
	const older = "#!/bin/sh\n# an older copy of the guard\nexit 0\n"
	if err := os.WriteFile(hook, []byte(older), 0o755); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(older))
	cmd := exec.Command("sh", filepath.Join(repoRoot(t), "test", "support", "landing", "install-main-guard.sh"), repo, hex.EncodeToString(sum[:]))
	cmd.Env = append(os.Environ(), "PATH="+failingTool(t, "rm", ".reference-transaction.kept.", 1)+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 3 {
		t.Fatalf("A KEPT COPY THAT COULD NOT BE REMOVED DID NOT EXIT 3: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "main guard in force: "+hook) || !strings.Contains(string(out), "could not be removed: "+hooks) {
		t.Fatalf("the installer did not say what stands and which copy is left:\n%s", out)
	}
	if raw, err := os.ReadFile(hook); err != nil || string(raw) != string(guard) {
		t.Fatalf("the hook is not this guard (%v)", err)
	}
}

// installerRepo is a fresh repository and the folder git runs its hooks from.
func installerRepo(t *testing.T) (repo, hooks string) {
	t.Helper()
	repo = filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", repo, "init", "-q", "-b", "main").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	out, err := exec.Command("git", "-C", repo, "rev-parse", "--path-format=absolute", "--git-path", "hooks").Output()
	if err != nil {
		t.Fatal(err)
	}
	hooks = strings.TrimSpace(string(out))
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	return repo, hooks
}

// A COPY THAT GIT DID NOT RUN IS PUT BACK AS IT WAS.
// This guard's own bytes stand at the hook's name, but not executable: the
// installer reinstalls over it, and when a reading after the rename fails it
// puts the file back with its mode, and says so as that, not as a failure to
// put it back.
func TestTheGuardsInstallerPutsANonExecutableCopyBackAsItWas(t *testing.T) {
	guardRig(t)
	guard, err := os.ReadFile(filepath.Join(repoRoot(t), "test", "support", "landing", "main-guard.sh"))
	if err != nil {
		t.Fatal(err)
	}
	repo, hooks := installerRepo(t)
	hook := filepath.Join(hooks, "reference-transaction")
	if err := os.WriteFile(hook, guard, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(guard)
	realMv, err := exec.LookPath("mv")
	if err != nil {
		t.Fatal(err)
	}
	shim := t.TempDir()
	write(t, shim, "mv", "#!/bin/sh\n'"+realMv+"' \"$@\" || exit $?\nfor last; do :; done\n"+
		"case \"$*\" in *.reference-transaction.kept.*) ;; *.reference-transaction.*) chmod 644 \"$last\" ;; esac\n")
	if err := os.Chmod(filepath.Join(shim, "mv"), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", filepath.Join(repoRoot(t), "test", "support", "landing", "install-main-guard.sh"), repo)
	cmd.Env = append(os.Environ(), "PATH="+shim+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "the file that stood is back as it was ("+hex.EncodeToString(sum[:])+"), not executable") {
		t.Fatalf("A NON-EXECUTABLE COPY PUT BACK AS IT WAS WAS NOT SAID AS THAT: %v\n%s", err, out)
	}
	fi, err := os.Lstat(hook)
	if err != nil || !fi.Mode().IsRegular() || fi.Mode()&0o111 != 0 {
		t.Fatalf("the file put back is not as it stood, a non-executable regular file: %v %v", fi, err)
	}
	if raw, err := os.ReadFile(hook); err != nil || string(raw) != string(guard) {
		t.Fatalf("the file put back is not the file that stood (%v)", err)
	}
}

// ONE INSTALLER AT A TIME. The lock is
// flock(1) on a file of its own. While another process holds it, an
// installer refuses before it reads what stands, names the lock, and leaves
// the hook as it was and the holder holding. Once the holder lets go, the
// same installer puts the guard in force and lets the lock go itself; the
// file it locked stays, and a later installer is not stopped by it.
func TestTheGuardsInstallerRefusesWhileAnotherHoldsItsLock(t *testing.T) {
	guardRig(t)
	repo, hooks := installerRepo(t)
	hook := filepath.Join(hooks, "reference-transaction")
	const older = "#!/bin/sh\n# an older copy of the guard\nexit 0\n"
	if err := os.WriteFile(hook, []byte(older), 0o755); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(older))
	named := hex.EncodeToString(sum[:])
	lock := filepath.Join(hooks, ".install-main-guard.lock")
	// --no-fork: the sleeper is the process that holds the lock, so its end
	// lets the lock go; a forked child would keep it.
	holder := exec.Command("flock", "--no-fork", lock, "sleep", "60")
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = holder.Process.Kill(); _ = holder.Wait() })
	waitFor(t, "the holder to take the lock", 10*time.Second, func() bool { return !lockFree(lock) })
	install := filepath.Join(repoRoot(t), "test", "support", "landing", "install-main-guard.sh")
	out, err := exec.Command("sh", install, repo, named).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "another installer holds "+lock) {
		t.Fatalf("AN INSTALLER RAN WHILE ANOTHER HELD THE LOCK: %v\n%s", err, out)
	}
	if raw, _ := os.ReadFile(hook); string(raw) != older {
		t.Fatal("an installer that was refused the lock changed the hook")
	}
	if lockFree(lock) {
		t.Fatal("an installer that was refused the lock took it from its holder")
	}
	_ = holder.Process.Kill()
	_ = holder.Wait()
	if !lockFree(lock) {
		t.Fatal("rig: the holder's end did not let the lock go")
	}
	if out, err := exec.Command("sh", install, repo, named).CombinedOutput(); err != nil || !strings.Contains(string(out), "main guard in force") {
		t.Fatalf("with the lock free the installer did not put the guard in force: %v\n%s", err, out)
	}
	if !lockFree(lock) {
		t.Fatal("an installer that held the lock did not let it go")
	}
	if out, err := exec.Command("sh", install, repo).CombinedOutput(); err != nil || !strings.Contains(string(out), "main guard in force") {
		t.Fatalf("the lock file a finished installer leaves stopped the next one: %v\n%s", err, out)
	}
}

// TWO INSTALLERS AT ONCE: EXACTLY ONE. The first
// installer is held inside its critical section, at its copy of the guard,
// by a cp that waits; while it waits a second starts, and must refuse with
// the lock named and nothing changed. Only then is the first let go, and it
// puts the guard in force. A fresh installer after both takes the lock.
func TestTwoGuardInstallersAtOnceOnlyOneGoesOn(t *testing.T) {
	guardRig(t)
	repo, hooks := installerRepo(t)
	hook := filepath.Join(hooks, "reference-transaction")
	lock := filepath.Join(hooks, ".install-main-guard.lock")
	install := filepath.Join(repoRoot(t), "test", "support", "landing", "install-main-guard.sh")
	realCp, err := exec.LookPath("cp")
	if err != nil {
		t.Fatal(err)
	}
	shim, gate := t.TempDir(), t.TempDir()
	entered, release := filepath.Join(gate, "entered"), filepath.Join(gate, "release")
	write(t, shim, "cp", fmt.Sprintf("#!/bin/sh\n: > '%s'\nn=0\nwhile [ ! -e '%s' ] && [ $n -lt 600 ]; do sleep 0.1; n=$((n+1)); done\nexec '%s' \"$@\"\n", entered, release, realCp))
	if err := os.Chmod(filepath.Join(shim, "cp"), 0o700); err != nil {
		t.Fatal(err)
	}
	first := exec.Command("sh", install, repo)
	first.Env = append(os.Environ(), "PATH="+shim+string(os.PathListSeparator)+os.Getenv("PATH"))
	var firstOut bytes.Buffer
	first.Stdout, first.Stderr = &firstOut, &firstOut
	if err := first.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.WriteFile(release, nil, 0o600); _ = first.Wait() })
	waitFor(t, "the first installer to reach its critical section", 30*time.Second, func() bool {
		_, err := os.Stat(entered)
		return err == nil
	})
	out, err := exec.Command("sh", install, repo).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "another installer holds "+lock) {
		t.Fatalf("A SECOND INSTALLER WENT ON WHILE THE FIRST WAS IN ITS CRITICAL SECTION: %v\n%s", err, out)
	}
	if _, err := os.Lstat(hook); !os.IsNotExist(err) {
		t.Fatalf("the refused installer put a hook in place: %v", err)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := first.Wait(); err != nil || !strings.Contains(firstOut.String(), "main guard in force") {
		t.Fatalf("the first installer, let go, did not put the guard in force: %v\n%s", err, firstOut.String())
	}
	if out, err := exec.Command("sh", install, repo).CombinedOutput(); err != nil || !strings.Contains(string(out), "main guard in force") {
		t.Fatalf("a fresh installer after both did not take the lock: %v\n%s", err, out)
	}
}

// TWO INSTALLERS STARTED TOGETHER NEVER BOTH GO ON. 100
// pairs. Each installer is started behind a barrier: it marks itself ready,
// then waits, bounded, for the one release file of its pair, and both are
// reaped by a cleanup registered as each starts. A cp on PATH marks the
// critical section exclusively (an O_EXCL create of "inside") and holds it
// 0.2 s; a second installer inside at the same time writes "DOUBLE". Each
// pair must have at least one installer in force and the other in force or
// refused as held, and must leave the guard as the hook, byte for byte and
// executable. The run fails on any DOUBLE, and the overlap mark's absence is
// read as not-found only.
func TestGuardInstallersStartedTogetherNeverBothHoldTheLock(t *testing.T) {
	guardRig(t)
	r := newInstallerRace(t)
	ran := 0
	for i := 0; i < 100; i++ {
		repo, hooks := installerRepo(t)
		if err := r.pair(i, repo, hooks); err != nil {
			t.Fatalf("%v (after %d pairs ran)", err, ran)
		}
		ran++
	}
	raw, err := os.ReadFile(r.double)
	switch {
	case err == nil:
		t.Fatalf("ROW %d pairs ran: TWO INSTALLERS WERE INSIDE AT ONCE %d times", ran, strings.Count(string(raw), "DOUBLE"))
	case !errors.Is(err, os.ErrNotExist):
		t.Fatalf("the overlap mark could not be read: %v", err)
	}
	t.Logf("ROW %d pairs ran: never two inside; %d installers refused as held", ran, r.held)
}

// THE PAIR JUDGE CALLS A PAIR REFUSED TWICE BAD, in
// a test of its own so that it says nothing about the race: with the lock
// held throughout by another process, both installers of a pair are
// refused, and the judge must say so though no DOUBLE is written.
func TestTheInstallerPairJudgeCallsAPairRefusedTwiceBad(t *testing.T) {
	guardRig(t)
	r := newInstallerRace(t)
	repo, hooks := installerRepo(t)
	holder := exec.Command("flock", "--no-fork", filepath.Join(hooks, ".install-main-guard.lock"), "sleep", "60")
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if holder.ProcessState == nil {
			_ = holder.Process.Kill()
			_ = holder.Wait()
		}
	})
	waitFor(t, "the control's holder to take the lock", 10*time.Second, func() bool { return !lockFree(filepath.Join(hooks, ".install-main-guard.lock")) })
	err := r.pair(-1, repo, hooks)
	_ = holder.Process.Kill()
	_ = holder.Wait()
	if err == nil || !strings.Contains(err.Error(), "both installers were refused") {
		t.Fatalf("control: a pair refused twice was not judged bad: %v", err)
	}
}

// installerRace is the started-together rig: pair runs one pair of
// installers released together and says what is wrong with it (nil is a
// good pair); held counts installers refused as held; double is the
// overlap mark a second installer inside the critical section writes.
type installerRace struct {
	pair   func(i int, repo, hooks string) error
	held   int
	double string
}

// mark says what the overlap mark holds now: absent, a count of DOUBLE
// lines, or why it could not be read.
func (r *installerRace) mark() string {
	raw, err := os.ReadFile(r.double)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return "absent"
	case err != nil:
		return "unreadable: " + err.Error()
	}
	return fmt.Sprintf("%d DOUBLE line(s)", strings.Count(string(raw), "DOUBLE"))
}

func newInstallerRace(t *testing.T) *installerRace {
	t.Helper()
	install := filepath.Join(repoRoot(t), "test", "support", "landing", "install-main-guard.sh")
	guard, err := os.ReadFile(filepath.Join(repoRoot(t), "test", "support", "landing", "main-guard.sh"))
	if err != nil {
		t.Fatal(err)
	}
	realCp, err := exec.LookPath("cp")
	if err != nil {
		t.Fatal(err)
	}
	shim, marks := t.TempDir(), t.TempDir()
	inside, double := filepath.Join(marks, "inside"), filepath.Join(marks, "double")
	write(t, shim, "cp", fmt.Sprintf("#!/bin/sh\nif ( set -C; : > '%s' ) 2>/dev/null; then sleep 0.2; rm -- '%s'; else echo DOUBLE >> '%s'; fi\nexec '%s' \"$@\"\n", inside, inside, double, realCp))
	if err := os.Chmod(filepath.Join(shim, "cp"), 0o700); err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(), "PATH="+shim+string(os.PathListSeparator)+os.Getenv("PATH"))
	r := &installerRace{double: double}
	r.pair = func(i int, repo, hooks string) error {
		gate := t.TempDir()
		release := filepath.Join(gate, "release")
		start := func(name string) (*exec.Cmd, *bytes.Buffer) {
			ready := filepath.Join(gate, "ready-"+name)
			c := exec.Command("sh", "-c", ": > \"$1\"; n=0; while [ ! -e \"$2\" ]; do n=$((n+1)); [ $n -lt 200000 ] || exit 99; done; exec sh \"$3\" \"$4\"", "_", ready, release, install, repo)
			c.Env = env
			var out bytes.Buffer
			c.Stdout, c.Stderr = &out, &out
			if err := c.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				_ = os.WriteFile(release, nil, 0o600)
				if c.ProcessState == nil {
					_ = c.Process.Kill()
					_ = c.Wait()
				}
			})
			waitFor(t, "installer "+name+" to reach its barrier", 30*time.Second, func() bool {
				_, err := os.Stat(ready)
				return err == nil
			})
			return c, &out
		}
		a, aout := start("a")
		b, bout := start("b")
		if err := os.WriteFile(release, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		aerr, berr := a.Wait(), b.Wait()
		runs := []struct {
			name string
			err  error
			out  string
		}{{"a", aerr, aout.String()}, {"b", berr, bout.String()}}
		// A failed pair says what both installers did and what the overlap
		// mark held at that moment.
		fault := func(why string) error {
			var b strings.Builder
			fmt.Fprintf(&b, "pair %d: %s; overlap mark: %s", i, why, r.mark())
			for _, run := range runs {
				fmt.Fprintf(&b, "\ninstaller %s: exit %v:\n%s", run.name, run.err, run.out)
			}
			return errors.New(b.String())
		}
		inForce, odd := 0, 0
		for _, run := range runs {
			switch {
			case run.err == nil && strings.Contains(run.out, "main guard in force"):
				inForce++
			case run.err != nil && strings.Contains(run.out, "another installer holds"):
				r.held++
			default:
				odd++
			}
		}
		if odd > 0 {
			return fault(fmt.Sprintf("%d installer(s) neither went on nor were refused as held", odd))
		}
		if inForce == 0 {
			return fault("both installers were refused, and no guard went in")
		}
		hook := filepath.Join(hooks, "reference-transaction")
		fi, err := os.Stat(hook)
		raw, rerr := os.ReadFile(hook)
		if err != nil || rerr != nil || fi.Mode()&0o111 == 0 || !bytes.Equal(raw, guard) {
			return fault(fmt.Sprintf("the hook is not this guard, executable: %v %v", err, rerr))
		}
		return nil
	}
	return r
}

// WHAT STANDS AT THE LOCK'S NAME IS LEFT AS IT IS. A
// link, a FIFO and the folder an earlier version of this installer made are
// each refused before anything opens them, with the hook as it was and the
// object unchanged; a FIFO is never opened, so the refusal does not wait.
// And a lock that could not be taken (flock failing) is said as that, never
// as another installer.
func TestTheGuardsInstallerRefusesWhatItDidNotMakeAtItsLock(t *testing.T) {
	guardRig(t)
	install := filepath.Join(repoRoot(t), "test", "support", "landing", "install-main-guard.sh")
	for _, c := range []struct {
		name, want string
		make       func(lock string) error
		is         func(fi os.FileInfo) bool
	}{
		{"link to a folder", "is a link", func(l string) error {
			dir := filepath.Join(filepath.Dir(l), "elsewhere")
			if err := os.Mkdir(dir, 0o700); err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(dir, "sentinel"), []byte("kept"), 0o600); err != nil {
				return err
			}
			return os.Symlink(dir, l)
		}, func(fi os.FileInfo) bool { return fi.Mode()&os.ModeSymlink != 0 }},
		{"fifo", "is not a regular file", func(l string) error { return exec.Command("mkfifo", l).Run() }, func(fi os.FileInfo) bool { return fi.Mode()&os.ModeNamedPipe != 0 }},
		{"old folder", "a folder, the lock an earlier version of this installer made", func(l string) error {
			if err := os.Mkdir(l, 0o700); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(l, "sentinel"), []byte("kept"), 0o600)
		}, func(fi os.FileInfo) bool { return fi.IsDir() }},
	} {
		t.Run(c.name, func(t *testing.T) {
			repo, hooks := installerRepo(t)
			hook := filepath.Join(hooks, "reference-transaction")
			lock := filepath.Join(hooks, ".install-main-guard.lock")
			if err := c.make(lock); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("sh", install, repo)
			done := make(chan struct{})
			var out []byte
			var err error
			go func() { out, err = cmd.CombinedOutput(); close(done) }()
			select {
			case <-done:
			case <-time.After(30 * time.Second):
				_ = cmd.Process.Kill()
				t.Fatalf("the installer waited on what stands at its lock (%s)", c.name)
			}
			if err == nil || !strings.Contains(string(out), c.want) || strings.Contains(string(out), "another installer") {
				t.Fatalf("%s at the lock's name was not refused as that: %v\n%s", c.name, err, out)
			}
			if fi, err := os.Lstat(lock); err != nil || !c.is(fi) {
				t.Fatalf("the %s at the lock's name was changed: %v", c.name, err)
			}
			// What a link points at, and what a folder holds, are left as
			// they were.
			switch c.name {
			case "link to a folder":
				dir := filepath.Join(hooks, "elsewhere")
				if target, err := os.Readlink(lock); err != nil || target != dir {
					t.Fatalf("the link now points at %q (%v), not %q", target, err, dir)
				}
				if raw, err := os.ReadFile(filepath.Join(dir, "sentinel")); err != nil || string(raw) != "kept" {
					t.Fatalf("the folder the link points at was changed: %q %v", raw, err)
				}
				if names, _ := os.ReadDir(dir); len(names) != 1 {
					t.Fatalf("something was made in the folder the link points at: %v", names)
				}
			case "old folder":
				if names, _ := os.ReadDir(lock); len(names) != 1 || names[0].Name() != "sentinel" {
					t.Fatalf("the old lock folder's contents changed: %v", names)
				}
			}
			if _, err := os.Lstat(hook); !os.IsNotExist(err) {
				t.Fatalf("an installer that had no lock put a hook in place: %v", err)
			}
		})
	}
	repo, hooks := installerRepo(t)
	cmd := exec.Command("sh", install, repo)
	// One token, since failingTool puts it unquoted in a case pattern
	// : only the installer's flock call names -E.
	cmd.Env = append(os.Environ(), "PATH="+failingTool(t, "flock", "-E", 1)+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "could not be taken (flock exit 1)") || strings.Contains(string(out), "another installer") {
		t.Fatalf("A LOCK THAT COULD NOT BE TAKEN WAS NOT SAID AS THAT: %v\n%s", err, out)
	}
	if _, err := os.Lstat(filepath.Join(hooks, "reference-transaction")); !os.IsNotExist(err) {
		t.Fatalf("an installer that had no lock put a hook in place: %v", err)
	}
}
