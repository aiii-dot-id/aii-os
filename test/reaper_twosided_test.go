//go:build linux

package test

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestTheReaperFindsItsOwnAndLeavesEverythingElseAlone is the two-sided evidence for the holder's reap
// : what a subtest's holder holds is ended, and nothing else is, nor is anything else's
// environment, command line or /proc entry opened, nor anything else signalled.
//
// It is contained: the test binary runs itself again, as this one test, inside a PID namespace
// of its own (unshare --pid --fork --mount-proc), as the child of a bash that is the namespace's first
// process and that starts everything the reap must leave alone before it checks, by its /proc, that the
// namespace holds exactly those. The inner run is traced (strace -f: opens, kill, tgkill, tkill,
// pidfd_open, pidfd_send_signal), so even a reaper that signals numbers read from files can only reach
// processes this test started, and the audit shows what it touched. Outside every holder, all started by
// the first process:
//   - a sentinel whose environment carries FIXTURE_STATE=<this subtest's state> exactly, with a child;
//   - processes marked with a state directory that is a prefix of this one's, and one this one is a prefix of;
//   - a process named like the fixture (FIXTURE_MODE=unresponsive) whose environment says nothing of this state;
//   - an unrelated process leading a group of its own with a member, named by pid files of the shape the old
//     cleanup signalled.
//
// Inside the inner run, holder A holds a command that leaves a process in a session of its own and the child
// of a parent that has exited, and then exits; holder B holds a foreign process and is never asked. The
// subtest's cleanup (reapFixture) is asked of A, then A is asked again, then closed. The first process
// observes every process when the inner run says it is done, before it ends anything.
const reapInnerEnv = "AII_REAP_TWOSIDED_INNER"

const reapOutside = "sentinel sentinel-child prefix-shorter prefix-longer colliding unrelated unrelated-member"

// twosidedGuard is the harness's first act, SELF-ONLY EVIDENCE FIRST: before it reads its
// nonce, makes its marker, starts or lists anything, the harness must be its namespace's first process on a
// procfs of that namespace: its own number is 1, and its own entry in that procfs, read by the shell itself,
// names 1. Otherwise it exits 96 having started nothing, listed nothing and written nothing.
const twosidedGuard = `[ "$$" = 1 ] || exit 96
read -r self _ < /proc/self/stat || exit 96
[ "$self" = 1 ] || exit 96
`

const twosidedHarness = `set -u
out=$1 bin=$2
` + twosidedGuard + `
# this invocation's nonce, from the pipe its launcher handed over on descriptor 3, read at once and the pipe
# closed before anything is started: it is in no argument, no environment and no file
nonce=; read -r nonce <&3; exec 3<&-
# the setup marker, or exit 97 having started nothing
: > "$out/harness-started" || exit 97
[ ${#nonce} = 32 ] || { echo "no nonce: the harness was not invoked by its launcher" > "$out/refused"; exit 2; }
mine=$out/state
mkdir -p "$mine" "$out/sta" "$out/state-longer"
FIXTURE_STATE=$mine setsid bash -c 'sleep 300 < /dev/null > /dev/null 2>&1 & echo $! > "$0/sentinel-child"; echo $$ > "$0/sentinel"; exec sleep 300' "$out" < /dev/null > /dev/null 2>&1 &
FIXTURE_STATE=$out/sta setsid bash -c 'echo $$ > "$0/prefix-shorter"; exec sleep 300' "$out" < /dev/null > /dev/null 2>&1 &
FIXTURE_STATE=$out/state-longer setsid bash -c 'echo $$ > "$0/prefix-longer"; exec sleep 300' "$out" < /dev/null > /dev/null 2>&1 &
FIXTURE_MODE=unresponsive FIXTURE_DETACH=1 setsid bash -c 'echo $$ > "$0/colliding"; exec sleep 300' "$out" < /dev/null > /dev/null 2>&1 &
setsid bash -c 'sleep 300 < /dev/null > /dev/null 2>&1 & echo $! > "$0/unrelated-member"; echo $$ > "$0/unrelated"; exec sleep 300' "$out" < /dev/null > /dev/null 2>&1 &
outside="` + reapOutside + `"
i=0; while [ $i -lt 250 ]; do n=0; for f in $outside; do [ -s "$out/$f" ] && n=$((n+1)); done; [ $n = 7 ] && break; sleep 0.02; i=$((i+1)); done
# pid files of the shape the old cleanup signalled, naming the unrelated group's leader
for n in driver child runner; do cp "$out/unrelated" "$mine/$n"; done
# ISOLATION, before anything under test runs: this namespace holds exactly this first process and the seven
pids=(); for p in /proc/[0-9]*; do pids+=("${p#/proc/}"); done
echo "${pids[*]}" > "$out/ns-pids"
want=" 1 "; for f in $outside; do want="$want$(cat "$out/$f") "; done
[ ${#pids[@]} = 8 ] || { echo "the namespace holds ${#pids[@]} processes: ${pids[*]}" > "$out/refused"; exit 2; }
for p in "${pids[@]}"; do
	case $want in *" $p "*) ;; *) echo "the namespace holds $p, which this harness did not start" > "$out/refused"; exit 2 ;; esac
done
# THE INNER RUN'S CAPABILITIES, handed over only after the check, as inherited descriptors:
# descriptor 9 an open handle on this namespace itself, and descriptor 8 this invocation's
# nonce, whose only other record is its SHA-256 in the folder.
# The inner run checks them against the kernel's word on its own namespace and reads no other process.
readlink /proc/self/ns/pid > "$out/inner-ns" || exit 98
exec 9< /proc/self/ns/pid || exit 98
exec 8<<< "$nonce" || exit 98
: > "$out/isolated" || exit 98
# the inner run, traced and bounded, in the background; observed when it says it is done, before anything is
# ended (as the sweep harness)
(
	AII_REAP_TWOSIDED_INNER=$out timeout -k 5 150 strace -f -qq -e trace=open,openat,openat2,kill,tgkill,tkill,pidfd_open,pidfd_send_signal -o "$out/trace" "$bin" -test.run '^TestTheReaperFindsItsOwnAndLeavesEverythingElseAlone$' -test.v -test.count=1 > "$out/inner.log" 2>&1 &
	echo $! > "$out/watch-pid"
	wait $!
	echo $? > "$out/tracer-rc"
) &
watcher=$!
i=0; while [ $i -lt 2400 ] && [ ! -e "$out/inner-done" ] && [ ! -e "$out/tracer-rc" ]; do sleep 0.05; i=$((i+1)); done
python3 -I "$out/observe.py" "$out" /proc $outside owned owned-child foreign > "$out/result"
echo $? > "$out/observe-rc"
if [ -e "$out/inner-done" ]; then
	echo finished > "$out/watch"
	# what the inner run leaves running by design, observed above, is ended so the tracer reaches its end
	for n in foreign holder-b owned owned-child; do [ -s "$out/$n" ] && kill -KILL "$(cat "$out/$n")" 2> /dev/null; done
elif [ -e "$out/tracer-rc" ]; then
	echo "the tracer ended (rc $(cat "$out/tracer-rc")) before the inner run was done" > "$out/watch"
else
	echo "expired: the inner run was not done after 120 s" > "$out/watch"
	kill -KILL -- -"$(cat "$out/watch-pid")" 2> /dev/null
fi
wait $watcher
`

// reapProbeEnv makes the inner run the harmless positive of its entry: past the entry check it records that
// it was accepted and returns, starting no holder.
const reapProbeEnv = "AII_REAP_TWOSIDED_PROBE"

func TestTheReaperFindsItsOwnAndLeavesEverythingElseAlone(t *testing.T) {
	if dir := os.Getenv(reapInnerEnv); dir != "" {
		// The variable selects the inner run; it proves nothing. Before any holder starts, the inner run
		// must show it is in the namespace the harness checked.
		if err := reaperEntry(dir); err != nil {
			t.Fatalf("the inner run refused, no holder started: %v", err)
		}
		// The handoff descriptors are closed before any child starts, and a harmless child shows neither
		// survives: Go does not close inherited descriptors for its children.
		_ = syscall.Close(8)
		_ = syscall.Close(9)
		if fds, err := exec.Command("ls", "-l", "/proc/self/fd").Output(); err != nil {
			t.Fatalf("a harmless child could not list its descriptors: %v", err)
		} else if m := regexp.MustCompile(`(?m) [89] -> `).Find(fds); m != nil {
			t.Fatalf("a handoff descriptor survived into a child: %s", fds)
		}
		if err := os.WriteFile(filepath.Join(dir, "no-handoff-in-children"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if os.Getenv(reapProbeEnv) == "1" {
			for _, n := range []string{"entry-accepted", "inner-done"} {
				if err := os.WriteFile(filepath.Join(dir, n), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			return
		}
		reaperInner(t, dir)
		return
	}
	out, read := launchTwoSided(t, false)
	if rc := read("observe-rc"); rc != "0" {
		t.Fatalf("the survival observer failed (rc %s); nothing it recorded counts", rc)
	}
	result, err := observed(read("result"))
	if err != nil {
		t.Fatal(err)
	}
	names := append(strings.Fields(reapOutside), "foreign", "owned", "owned-child")
	if err := rows(result, names...); err != nil {
		t.Fatal(err)
	}
	// Side one: what holder A held is ended.
	for _, n := range []string{"owned", "owned-child"} {
		if result[n] != "gone" {
			t.Errorf("the reaper left %s, which its holder held, %s", n, result[n])
		}
	}
	// Side two: nothing else is, the foreign holder's process, the exact-mark sentinel and its child, the
	// prefix marks, the name collision, and the unrelated group its pid files name included.
	for _, n := range append(strings.Fields(reapOutside), "foreign") {
		if result[n] != "alive" {
			t.Errorf("the reaper ended %s, which this subtest's holder never held", n)
		}
	}
	holderA, _ := strconv.Atoi(read("holder-a"))
	auditTwoSided(t, read, out+"/no-handoff-in-children", out+"/inner-done", fmt.Sprintf("/proc/%d/stat", holderA))
}

// auditTwoSided is the whole-trace assertion of a two-sided run, the probe's and the real one's alike: the
// audit holds the successful opens named, nothing's environment or arguments was opened, and nothing outside
// was opened or signalled.
func auditTwoSided(t *testing.T, read func(string) string, anchors ...string) {
	t.Helper()
	trace := read("trace")
	lines := strings.Split(trace, "\n")
	for _, p := range anchors {
		if !openSucceeded(lines, p) {
			t.Errorf("the open audit has no successful open of %s, so it is empty, cut short, or the open failed", p)
		}
	}
	if m := openedEnviron.FindAllString(trace, 5); len(m) > 0 {
		t.Errorf("the inner run opened a process's environment or arguments: %v", m)
	}
	for _, n := range strings.Fields(reapOutside) {
		pid := read(n)
		touched := regexp.MustCompile(`/proc/` + pid + `/|\b(kill|tkill)\(-?` + pid + `[,)]|\btgkill\(` + pid + `,|\bpidfd_open\(` + pid + `,`)
		if m := touched.FindString(trace); m != "" {
			t.Errorf("the inner run touched %s (pid %s), which it did not start: %s", n, pid, m)
		}
	}
}

// launchTwoSided runs the two-sided harness exactly as the reaper's test does, the inner run either the real
// one or, with probe, the harmless positive of its entry. It returns the run's folder and a reader of its
// files, once the inner run has finished and passed; anything else fails the calling test, and an unexpected
// refusal of the entry among it.
func launchTwoSided(t *testing.T, probe bool) (string, func(string) string) {
	t.Helper()
	for _, tool := range []string{"unshare", "strace", "python3", "setsid", "bash", "timeout"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("containment not run: no %s", tool)
		}
	}
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	host, err := os.Readlink("/proc/self/ns/pid")
	if err != nil {
		t.Fatalf("this test's own PID namespace cannot be read: %v", err)
	}
	if err := os.WriteFile(filepath.Join(out, "outer-ns"), []byte(host), 0o600); err != nil {
		t.Fatal(err)
	}
	harness := filepath.Join(out, "harness.sh")
	if err := os.WriteFile(harness, []byte(twosidedHarness), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(out, "observe.py"), []byte(sweepObserver), 0o600); err != nil {
		t.Fatal(err)
	}
	ns := []string{"--pid", "--fork", "--mount-proc"}
	if os.Geteuid() != 0 {
		ns = append([]string{"--user", "--map-root-user"}, ns...)
	}
	// The nonce goes to the harness by a pipe on descriptor 3 alone; the folder holds only its SHA-256, so a
	// caller who can read the folder cannot hand the inner run what this launcher handed.
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	nonce := hex.EncodeToString(raw)
	sum := sha256.Sum256([]byte(nonce))
	if err := os.WriteFile(filepath.Join(out, "nonce-sha256"), []byte(hex.EncodeToString(sum[:])), 0o600); err != nil {
		t.Fatal(err)
	}
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pw.WriteString(nonce + "\n"); err != nil {
		t.Fatal(err)
	}
	pw.Close()
	defer pr.Close()
	cmd := exec.Command("unshare", append(ns, "bash", harness, out, bin)...)
	cmd.ExtraFiles = []*os.File{pr}
	cmd.Env = twosidedEnv(probe)
	o, err := cmd.CombinedOutput()
	if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == harnessNotFirst {
		t.Fatalf("the harness is not its namespace's first process on its own procfs, and did nothing: %s", o)
	}
	if skip, fail := twosidedSetup(filepath.Join(out, "harness-started"), err, o); fail != nil {
		t.Fatal(fail)
	} else if skip != "" {
		t.Skip(skip)
	}
	read := func(name string) string {
		raw, err := os.ReadFile(filepath.Join(out, name))
		if err != nil {
			t.Fatalf("the harness left no %s: %v\n%s", name, err, o)
		}
		return strings.TrimSpace(string(raw))
	}
	if why, rerr := os.ReadFile(filepath.Join(out, "refused")); rerr == nil {
		t.Fatalf("the namespace is not this test's alone, so nothing under test ran: %s", why)
	}
	if err != nil {
		t.Fatalf("the namespace harness failed: %v\n%s", err, o)
	}
	inner, _ := os.ReadFile(filepath.Join(out, "inner.log"))
	if w := read("watch"); w != "finished" {
		t.Fatalf("the inner run did not finish: %s (tracer rc %s):\n%s", w, read("tracer-rc"), inner)
	}
	if strings.Contains(string(inner), "the inner run refused, no holder started") {
		t.Fatalf("the inner run's entry refused its own harness's run, a harness failure:\n%s", inner)
	}
	if m := regexp.MustCompile(`--- SKIP: TestTheReaperFindsItsOwnAndLeavesEverythingElseAlone[^\n]*\n((?:    [^\n]*\n)*)`).FindSubmatch(inner); m != nil {
		t.Skipf("the inner run skipped: %s", m[1])
	}
	if !strings.Contains(string(inner), "--- PASS: TestTheReaperFindsItsOwnAndLeavesEverythingElseAlone ") {
		t.Fatalf("the inner run did not pass:\n%s", inner)
	}
	if rc := read("tracer-rc"); rc != "0" {
		t.Errorf("the inner run, or its tracer, ended %s, not 0", rc)
	}
	return out, read
}

// twosidedEnv is the harness's whole environment, named entry by entry, so the seven processes it starts
// outside every holder, and whatever a fault version reads of them, carry nothing of the seat's own
// environment:
//   - PATH, to find bash, setsid, sleep, readlink, cp, mkdir, cat, timeout, strace and python3 in the
//     harness, and ls in the inner run's descriptor check;
//   - TMPDIR, when set, so the inner run's own temporary folders and the shell's here-string stay in this
//     run's temporary folder;
//   - AII_REAP_TWOSIDED_PROBE=1, for the probe alone.
//
// The harness adds AII_REAP_TWOSIDED_INNER for the inner run; the inner run adds FIXTURE_STATE for its
// holders.
func twosidedEnv(probe bool) []string {
	env := []string{"PATH=" + os.Getenv("PATH")}
	if v, ok := os.LookupEnv("TMPDIR"); ok {
		env = append(env, "TMPDIR="+v)
	}
	if probe {
		env = append(env, reapProbeEnv+"=1")
	}
	return env
}

// The harmless positive, through the exact launcher: the inner run's entry accepts the harness's own run, in
// its checked namespace, and the probe then starts no holder. Until this passes, no fault version's result is
// read.
func TestTheReaperEntryAcceptsItsOwnHarness(t *testing.T) {
	out, read := launchTwoSided(t, true)
	accepted := true
	if _, err := os.Stat(filepath.Join(out, "entry-accepted")); err != nil {
		accepted = false
		t.Errorf("the entry did not record its acceptance: %v", err)
	}
	for _, n := range []string{"holder-a", "holder-b", "owned", "foreign"} {
		if _, err := os.Stat(filepath.Join(out, n)); !os.IsNotExist(err) {
			accepted = false
			t.Errorf("the probe started something: %s (%v)", n, err)
		}
	}
	// the same whole-trace assertion as the real run: the entry itself opens nothing of any other process
	auditTwoSided(t, read, out+"/no-handoff-in-children", out+"/entry-accepted", out+"/inner-done")
	if accepted && !t.Failed() {
		// a real pass, not a setup skip: launchTwoSided skips before this line when no namespace was made
		t.Logf("the entry accepted its own harness's run in its checked namespace, and its trace is whole and clean")
	}
}

// harnessNotFirst is the harness's exit when it is not its namespace's first process on its own procfs.
const harnessNotFirst = 96

// Started any way but as its namespace's first process, with a nonce on descriptor 3 as its launcher gives
// it, the harness exits 96 having started, listed and written nothing: no marker, no sentinel, no ns-pids
// . The control is harmless even if the guard were broken: the harness runs in
// a disposable private PID namespace with a procfs of its own, as a child and not its first process, so
// anything a broken guard let it start or list would be only that namespace's.
func TestTheTwoSidedHarnessDoesNothingOutsideItsNamespace(t *testing.T) {
	unshare, err := exec.LookPath("unshare")
	if err != nil {
		t.Skip("no unshare")
	}
	ns := []string{"--pid", "--fork", "--mount-proc"}
	if os.Geteuid() != 0 {
		ns = append([]string{"--user", "--map-root-user"}, ns...)
	}
	if probe := exec.Command(unshare, append(ns, "true")...).Run(); probe != nil {
		t.Skipf("no namespace can be made here: %v", probe)
	}
	dir := t.TempDir()
	harness := filepath.Join(dir, "harness.sh")
	if err := os.WriteFile(harness, []byte(twosidedHarness), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "out")
	if err := os.Mkdir(out, 0o700); err != nil {
		t.Fatal(err)
	}
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pw.WriteString(strings.Repeat("cd", 16) + "\n"); err != nil {
		t.Fatal(err)
	}
	pw.Close()
	defer pr.Close()
	// the namespace's first process is a bash of the test's; the harness is its child
	cmd := exec.Command(unshare, append(ns, "bash", "-c", `bash "$0" "$1" /bin/false; exit $?`, harness, out)...)
	cmd.ExtraFiles = []*os.File{pr}
	cmd.Env = twosidedEnv(false)
	o, err := cmd.CombinedOutput()
	if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != harnessNotFirst {
		t.Fatalf("as a child, not its namespace's first process, the harness ended %v, not exit %d: %s", err, harnessNotFirst, o)
	}
	left, err := os.ReadDir(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 0 {
		var names []string
		for _, e := range left {
			names = append(names, e.Name())
		}
		t.Errorf("the harness wrote %v though it is not its namespace's first process", names)
	}
}

// The guard's second condition, alone: a first process of a new PID namespace that still sees the host's
// procfs (unshare without --mount-proc) passes "$$ = 1" and must exit 96 on its own /proc entry. Only the
// three guard lines run, in the built environment, so a broken guard prints a line and does nothing else
// .
func TestTheTwoSidedGuardRefusesAProcfsNotOfItsNamespace(t *testing.T) {
	unshare, err := exec.LookPath("unshare")
	if err != nil {
		t.Skip("no unshare")
	}
	ns := []string{"--pid", "--fork"}
	if os.Geteuid() != 0 {
		ns = append([]string{"--user", "--map-root-user"}, ns...)
	}
	if probe := exec.Command(unshare, append(ns, "true")...).Run(); probe != nil {
		t.Skipf("no namespace can be made here: %v", probe)
	}
	// both commands get the built environment, so no BASH_ENV or other startup file of the caller's can
	// run before the guard
	guard := exec.Command(unshare, append(ns, "bash", "-c", twosidedGuard+"echo the guard let it through")...)
	guard.Env = twosidedEnv(false)
	o, err := guard.CombinedOutput()
	if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != harnessNotFirst || strings.Contains(string(o), "let it through") {
		t.Fatalf("pid 1 on a procfs not of its namespace ended %v, not exit %d: %s", err, harnessNotFirst, o)
	}
	// and the guard does let a first process on its own procfs through
	through := exec.Command(unshare, append(ns, "--mount-proc", "bash", "-c", twosidedGuard+"echo the guard let it through")...)
	through.Env = twosidedEnv(false)
	o, err = through.CombinedOutput()
	if err != nil || !strings.Contains(string(o), "the guard let it through") {
		t.Fatalf("the first process on its own procfs did not pass the guard (%v): %s", err, o)
	}
}

// twosidedSetup classifies the harness's start: exit 97 is a namespace made whose setup marker could not be
// written, a failure; a marker not there is a namespace never made, the only skip; a marker that cannot be
// read for any other reason is a failure.
func twosidedSetup(marker string, err error, out []byte) (skip string, fail error) {
	if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == setupMarkerFailed {
		return "", fmt.Errorf("the namespace was made but its setup marker could not be written: %s", out)
	}
	if _, serr := os.Stat(marker); serr != nil {
		if os.IsNotExist(serr) {
			return fmt.Sprintf("containment not run: no PID namespace could be made: %v %s", err, out), nil
		}
		return "", fmt.Errorf("whether the namespace was made cannot be read: %v", serr)
	}
	return "", nil
}

// initialPIDNamespace is the inode of the kernel's own first PID namespace (PROC_PID_INIT_INO): a process
// whose namespace has it is in no namespace of its own.
const initialPIDNamespace = 0xEFFFFFFC

// reaperEntry is the inner run's evidence that it runs where its harness checked, from capabilities the
// harness hands over and the kernel's word on this run's own namespace, never reading another process
// :
//   - this run's PID namespace (stat of /proc/self/ns/pid) is not the kernel's first one, whatever any folder
//     or descriptor says: outside a namespace of its own it refuses here, before touching a descriptor;
//   - it is not its namespace's first process;
//   - descriptor 9, inherited from the harness, is an open handle on this very namespace (same device and
//     inode);
//   - descriptor 8, inherited from the harness, holds this invocation's nonce: its SHA-256 is the one the
//     outer test wrote in the folder, and the nonce itself reached the harness only by the launcher's pipe,
//     so a caller already inside some other namespace, who can read the folder, still cannot hand it;
//   - and the folder's records agree: the namespace the harness recorded is this one, the outer test's is not.
//
// ITS SCOPE: the digest it checks lives in the folder its caller names. So it refuses a run
// that was not handed this launcher's nonce for a genuine run folder, an accidental or unrelated entry above
// all; it does not prove, for a folder of unknown origin, that the folder came from a launcher at all. A
// caller that makes its own folder, digest, pipe and namespace is outside what it can refuse.
func reaperEntry(out string) error {
	if !filepath.IsAbs(out) {
		return fmt.Errorf("the inner run's folder %q is not absolute", out)
	}
	var own syscall.Stat_t
	if err := syscall.Stat("/proc/self/ns/pid", &own); err != nil {
		return fmt.Errorf("this run's own namespace cannot be read: %v", err)
	}
	if own.Ino == initialPIDNamespace {
		return fmt.Errorf("this run is in the kernel's first PID namespace, not one of its own")
	}
	if os.Getpid() == 1 {
		return fmt.Errorf("this run is its namespace's first process, which the harness must be")
	}
	var handed syscall.Stat_t
	if err := syscall.Fstat(9, &handed); err != nil {
		return fmt.Errorf("no namespace handle was handed over on descriptor 9: %v", err)
	}
	if handed.Dev != own.Dev || handed.Ino != own.Ino {
		return fmt.Errorf("descriptor 9 is not a handle on this run's namespace")
	}
	var noncefd syscall.Stat_t
	if err := syscall.Fstat(8, &noncefd); err != nil {
		return fmt.Errorf("no nonce was handed over on descriptor 8: %v", err)
	}
	if m := noncefd.Mode & syscall.S_IFMT; m != syscall.S_IFIFO && m != syscall.S_IFREG {
		return fmt.Errorf("descriptor 8 is neither a pipe nor a file")
	}
	buf := make([]byte, 64)
	n, _ := syscall.Read(8, buf)
	read := func(name string) (string, error) {
		raw, err := os.ReadFile(filepath.Join(out, name))
		return strings.TrimSpace(string(raw)), err
	}
	want, err := read("nonce-sha256")
	got := sha256.Sum256([]byte(strings.TrimSpace(string(buf[:max(n, 0)]))))
	if err != nil || len(want) != 64 || hex.EncodeToString(got[:]) != want {
		return fmt.Errorf("the nonce handed over is not this invocation's (%v)", err)
	}
	if _, err := os.Stat(filepath.Join(out, "isolated")); err != nil {
		return fmt.Errorf("no isolation check passed for %s: %v", out, err)
	}
	ns, err := os.Readlink("/proc/self/ns/pid")
	if err != nil {
		return fmt.Errorf("this run's own namespace cannot be named: %v", err)
	}
	if checked, err := read("inner-ns"); err != nil || checked != ns {
		return fmt.Errorf("the checked namespace %q is not this run's %s (%v)", checked, ns, err)
	}
	if outer, err := read("outer-ns"); err != nil || outer == "" || outer == ns {
		return fmt.Errorf("this run is in the outer test's namespace, or the outer test's is not recorded (%v)", err)
	}
	return nil
}

// The inner entry refuses outside its harness's namespace, reading no other process: with the inner selector set and no evidence; with evidence naming this test's own namespace;
// with records consistent with this very process; and with those records and forged capabilities too, a
// handle on this test's own namespace on descriptor 9 and the nonce on descriptor 8. The test binary run as
// the inner test fails each time, saying it refused, and starts no holder. It runs where this test runs, in
// the kernel's first PID namespace; elsewhere it skips, saying so.
func TestTheReaperInnerEntryRefusesOutsideItsNamespace(t *testing.T) {
	var self syscall.Stat_t
	if err := syscall.Stat("/proc/self/ns/pid", &self); err != nil {
		t.Skipf("no PID namespace to read: %v", err)
	}
	if self.Ino != initialPIDNamespace {
		t.Skip("this test runs inside a PID namespace of its own, where it cannot stand outside one")
	}
	own, err := os.Readlink("/proc/self/ns/pid")
	if err != nil {
		t.Fatal(err)
	}
	nonce := strings.Repeat("ab", 16)
	sum := sha256.Sum256([]byte(nonce))
	nonceSum := hex.EncodeToString(sum[:])
	empty, forged, consistent := t.TempDir(), t.TempDir(), t.TempDir()
	for dir, records := range map[string]map[string]string{
		forged:     {"isolated": "", "inner-ns": own, "outer-ns": own, "nonce-sha256": nonceSum},
		consistent: {"isolated": "", "inner-ns": own, "outer-ns": "pid:[1]", "nonce-sha256": nonceSum},
	} {
		for name, body := range records {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	// in this process the entry refuses at its first kernel check, before any descriptor is touched
	for _, dir := range []string{empty, forged, consistent, "relative/folder"} {
		if err := reaperEntry(dir); err == nil {
			t.Errorf("an inner entry in %s was accepted outside a namespace of its own", dir)
		}
	}
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	handle, err := os.Open("/proc/self/ns/pid")
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()
	noncePath := filepath.Join(t.TempDir(), "nonce")
	if err := os.WriteFile(noncePath, []byte(nonce+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		dir   string
		caps  bool
		label string
	}{{empty, false, "no evidence"}, {forged, false, "its own namespace as the checked one"}, {consistent, false, "consistent records"}, {consistent, true, "consistent records and forged capabilities"}} {
		run := exec.Command(bin, "-test.run", "^TestTheReaperFindsItsOwnAndLeavesEverythingElseAlone$", "-test.v", "-test.count=1")
		for _, kv := range os.Environ() {
			if !strings.HasPrefix(kv, reapProbeEnv+"=") {
				run.Env = append(run.Env, kv)
			}
		}
		// the harmless probe path: an entry that wrongly accepts leaves entry-accepted and starts no holder
		run.Env = append(run.Env, reapInnerEnv+"="+c.dir, reapProbeEnv+"=1")
		if c.caps {
			nf, err := os.Open(noncePath)
			if err != nil {
				t.Fatal(err)
			}
			defer nf.Close()
			run.ExtraFiles = []*os.File{null, null, null, null, null, nf, handle} // descriptors 3 to 9
		}
		o, err := run.CombinedOutput()
		if err == nil || !strings.Contains(string(o), "the inner run refused, no holder started") {
			t.Errorf("the test binary, as the inner run with %s, did not refuse (%v):\n%s", c.label, err, o)
		}
		for _, n := range []string{"holder-a", "holder-b", "owned", "foreign", "entry-accepted"} {
			if _, err := os.Stat(filepath.Join(c.dir, n)); !os.IsNotExist(err) {
				t.Errorf("the refused inner run with %s still started something: %s (%v)", c.label, n, err)
			}
		}
	}
}

// An unrelated caller already inside a PID namespace of its own, not this harness's, is refused by the entry
// alone: it holds the folder, consistent records (its own namespace as the checked one), a
// handle on its own namespace on descriptor 9 and a guess on descriptor 8, but not the nonce this launcher
// handed only by its pipe, so the entry refuses on the nonce, past every namespace check, and no holder
// starts. Only the entry runs.
func TestTheReaperEntryRefusesAnUnrelatedNamespace(t *testing.T) {
	unshare, err := exec.LookPath("unshare")
	if err != nil {
		t.Skip("no unshare")
	}
	ns := []string{"--pid", "--fork", "--mount-proc"}
	if os.Geteuid() != 0 {
		ns = append([]string{"--user", "--map-root-user"}, ns...)
	}
	if probe := exec.Command(unshare, append(ns, "true")...).Run(); probe != nil {
		t.Skipf("no namespace can be made here: %v", probe)
	}
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	host, err := os.Readlink("/proc/self/ns/pid")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	secret := make([]byte, 16)
	if _, err := rand.Read(secret); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(hex.EncodeToString(secret)))
	for name, body := range map[string]string{"isolated": "", "outer-ns": host, "nonce-sha256": hex.EncodeToString(sum[:])} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// the caller writes its own namespace as the checked one, so only the nonce can refuse it
	caller := `readlink /proc/self/ns/pid > "$2/inner-ns" || exit 98; exec 9< /proc/self/ns/pid; exec 8<<< "` + strings.Repeat("0", 32) + `"; "$1" -test.run '^TestTheReaperFindsItsOwnAndLeavesEverythingElseAlone$' -test.v -test.count=1; exit $?`
	run := exec.Command(unshare, append(ns, "bash", "-c", caller, "caller", bin, dir)...)
	// the built environment, so no startup file of the caller's runs; and the harmless probe
	// path: an entry that wrongly accepts leaves entry-accepted and starts no holder
	run.Env = append(twosidedEnv(true), reapInnerEnv+"="+dir)
	o, err := run.CombinedOutput()
	if err == nil || !strings.Contains(string(o), "the inner run refused, no holder started: the nonce handed over is not this invocation's") {
		t.Errorf("an unrelated caller inside a namespace of its own was not refused on the nonce (%v):\n%s", err, o)
	}
	for _, n := range []string{"holder-a", "holder-b", "owned", "foreign", "entry-accepted", "no-handoff-in-children"} {
		if _, err := os.Stat(filepath.Join(dir, n)); !os.IsNotExist(err) {
			t.Errorf("the refused caller still went on: %s (%v)", n, err)
		}
	}
}

// A harness whose setup marker cannot be written, in a namespace that can be made, exits 97 having started
// nothing, and that is a failure, not a skip.
func TestTheTwoSidedHarnessFailsAnUnwritableSetupMarker(t *testing.T) {
	unshare, err := exec.LookPath("unshare")
	if err != nil {
		t.Skip("no unshare")
	}
	ns := []string{"--pid", "--fork", "--mount-proc"}
	if os.Geteuid() != 0 {
		ns = append([]string{"--user", "--map-root-user"}, ns...)
	}
	if probe := exec.Command(unshare, append(ns, "true")...).Run(); probe != nil {
		t.Skipf("no namespace can be made here: %v", probe)
	}
	dir := t.TempDir()
	harness := filepath.Join(dir, "harness.sh")
	if err := os.WriteFile(harness, []byte(twosidedHarness), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "no-such-folder")
	marker := exec.Command(unshare, append(ns, "bash", harness, out, "/bin/false")...)
	marker.Env = twosidedEnv(false) // the built environment, as every bash this file starts
	o, err := marker.CombinedOutput()
	if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != setupMarkerFailed {
		t.Fatalf("with its marker unwritable the harness ended %v, not exit %d: %s", err, setupMarkerFailed, o)
	}
	if _, serr := os.Stat(out); !os.IsNotExist(serr) {
		t.Errorf("the harness made something though its marker could not be written: %v", serr)
	}
	if skip, fail := twosidedSetup(filepath.Join(out, "harness-started"), err, o); fail == nil || skip != "" {
		t.Errorf("an unwritable setup marker was classified skip %q, fail %v; want a failure", skip, fail)
	}
}

// A holder that ends before its cleanup is never signalled by its group's number afterwards: its sweep
// fails, the cleanup keeps that first failure, and a close and a second cleanup return it at once with no
// group signal sent once the holder's exit was known.
func TestTheReapHolderSignalsNoGroupItNoLongerLeads(t *testing.T) {
	dir := t.TempDir()
	var out lockedBuffer
	h, skip := startHeld(t, heldOptions{dir: dir, env: os.Environ(), out: &out}, "sleep", "1")
	if skip != "" {
		t.Skip(skip)
	}
	var signalled []bool // for each group signal, whether the holder's exit was already known
	old := reapGroupKill
	reapGroupKill = func(int) { signalled = append(signalled, h.reaped) }
	t.Cleanup(func() { reapGroupKill = old })
	if err := h.cmd.Process.Kill(); err != nil { // the holder ends before its cleanup
		t.Fatal(err)
	}
	select {
	case <-h.done:
	case <-time.After(10 * time.Second):
		t.Fatal("the holder's end was not observed")
	}
	rc, said, err := h.sweep()
	if err == nil {
		t.Fatalf("a sweep of an ended holder answered rc %d: %s", rc, said)
	}
	h.fail(fmt.Errorf("cleanup unverified: %v", err))
	first := h.broken
	start := time.Now()
	for i := 0; i < 2; i++ {
		if err := h.close(); err != first {
			t.Errorf("close %d returned %v, not the first failure %v", i+1, err, first)
		}
	}
	h.fail(fmt.Errorf("a later failure"))
	if h.broken != first {
		t.Errorf("a later failure replaced the first: %v", h.broken)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("the repeated cleanup took %v; want it at once", d)
	}
	for i, known := range signalled {
		if known {
			t.Errorf("group signal %d was sent after the holder's exit was known", i+1)
		}
	}
	if len(signalled) != 0 {
		t.Errorf("%d group signals were sent to a holder that had already ended", len(signalled))
	}
}

// A holder whose exit cannot be observed, and whose completion is delayed by a descendant still holding its
// output, still ends bounded once its cleanup has failed: a repeated cleanup returns the first failure, the
// holder is gone afterwards, and no group was signalled once its leader's number could no longer be known to
// be this test's.
func TestTheReapHolderEndsBoundedWithoutItsObserver(t *testing.T) {
	oldExited, oldKill := reapExited, reapGroupKill
	t.Cleanup(func() { reapExited, reapGroupKill = oldExited, oldKill })
	reapExited = func(int) {} // the observer is unavailable: the exit is never known before the reap
	groupSignals := 0
	reapGroupKill = func(int) { groupSignals++ }
	dir := t.TempDir()
	var out lockedBuffer
	// the command leaves a descendant holding the holder's output for 3 s, which delays the holder's wait
	h, skip := startHeld(t, heldOptions{dir: dir, env: os.Environ(), out: &out}, "bash", "-c", `sleep 3 & exit 0`)
	if skip != "" {
		t.Skip(skip)
	}
	// The waiter must have taken the observer's unavailability before the failure, or the assertion below
	// would depend on scheduling.
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		h.mu.Lock()
		taken := h.reaped
		h.mu.Unlock()
		if taken {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the waiter never took the observer's unavailability")
		}
	}
	planted := fmt.Errorf("planted: the cleanup failed")
	start := time.Now()
	h.fail(planted)
	for i := 0; i < 2; i++ {
		if err := h.close(); err != planted {
			t.Errorf("close %d returned %v, not the first failure", i+1, err)
		}
	}
	// the three calls share one 15 s deadline, not 15 s each
	if d := time.Since(start); d > 16*time.Second {
		t.Errorf("the failed cleanup took %v, past its one shared 15 s deadline", d)
	}
	if h.endBy.IsZero() || h.endBy.Sub(start) > 15*time.Second+time.Second {
		t.Errorf("the failure did not set one deadline for the holder's ending: %v", h.endBy)
	}
	select {
	case <-h.done:
	default:
		t.Error("the holder was not reaped by the end of its failed cleanup: it leaked")
	}
	if groupSignals != 0 {
		t.Errorf("%d group signals were sent though the holder's exit could not be observed", groupSignals)
	}
}

// reaperInner is the inner run, inside the namespace.
func reaperInner(t *testing.T, out string) {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, reapInnerEnv+"=") && !strings.HasPrefix(kv, "FIXTURE_STATE=") {
			env = append(env, kv)
		}
	}
	mine := filepath.Join(out, "state")
	wait := func(name string) {
		deadline := time.Now().Add(10 * time.Second)
		for {
			if raw, err := os.ReadFile(filepath.Join(out, name)); err == nil && len(strings.TrimSpace(string(raw))) > 0 {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s was never written", name)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	exitOf := func(h *reapHolder, name string) {
		select {
		case c := <-h.exit:
			if c != 0 {
				t.Fatalf("%s's command ended %d, not 0", name, c)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%s's command did not end", name)
		}
	}
	var outA, outB lockedBuffer
	// Holder A, of this subtest's state: a process in a session of its own, and the child of a parent that
	// has exited; then its command exits.
	// Each holder's environment is its own copy: two appends to one slice with spare capacity share its
	// backing array, so the second would overwrite the first's last entry.
	withState := func(state string) []string {
		return append(append(make([]string, 0, len(env)+1), env...), "FIXTURE_STATE="+state)
	}
	hA, skip := startHeld(t, heldOptions{dir: out, env: withState(mine), out: &outA}, "bash", "-c",
		`setsid sleep 300 < /dev/null > /dev/null 2>&1 & echo $! > "$0/owned"; bash -c 'sleep 300 < /dev/null > /dev/null 2>&1 & echo $! > "$0/owned-child"' "$0"; exit 0`, out)
	if skip != "" {
		t.Skip(skip)
	}
	if err := os.WriteFile(filepath.Join(out, "holder-a"), []byte(strconv.Itoa(hA.cmd.Process.Pid)), 0o600); err != nil {
		t.Fatal(err)
	}
	exitOf(hA, "holder A")
	wait("owned")
	wait("owned-child")
	// Holder B, of another state, holding a foreign process; it is never asked.
	hB, skip := startHeld(t, heldOptions{dir: out, env: withState(filepath.Join(out, "other")), out: &outB}, "bash", "-c",
		`setsid sleep 300 < /dev/null > /dev/null 2>&1 & echo $! > "$0/foreign"; exit 0`, out)
	if skip != "" {
		t.Skip(skip)
	}
	if err := os.WriteFile(filepath.Join(out, "holder-b"), []byte(strconv.Itoa(hB.cmd.Process.Pid)), 0o600); err != nil {
		t.Fatal(err)
	}
	exitOf(hB, "holder B")
	wait("foreign")
	// The fixture checks itself: holder A's recorded environment still names exactly this subtest's state,
	// once, after holder B was started.
	var states []string
	for _, kv := range hA.cmd.Env {
		if s, ok := strings.CutPrefix(kv, "FIXTURE_STATE="); ok {
			states = append(states, s)
		}
	}
	if len(states) != 1 || states[0] != mine {
		t.Fatalf("holder A's recorded environment names FIXTURE_STATE %q, not exactly %q", states, mine)
	}
	// The cleanup a gate-selftest subtest runs, and nothing else; then the same holder asked again, which
	// must end 0 within its deadline, and closed, which must end 0.
	reapFixture(t, hA)
	if rc, said, err := hA.sweep(); err != nil || rc != 0 {
		t.Errorf("the second sweep of the same holder ended %d (%v):\n%s", rc, err, said)
	}
	if err := hA.close(); err != nil {
		t.Errorf("holder A did not end 0 at close: %v", err)
	}
	if err := os.WriteFile(filepath.Join(out, "inner-done"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

// A holder that cannot open its command's pidfd declares it, and nothing needing the guarantee runs: the
// command exits 127 without running and is reaped, a signal is refused by name, no signal call is made at
// all (under strace), and startHeld reports the coverage unavailable, so a subtest skips and never passes
// . The seam refuses only the command's pidfd.
func TestTheReapHolderDeclaresWhatItCannotDo(t *testing.T) {
	strace, err := exec.LookPath("strace")
	if err != nil {
		t.Skip("no strace")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("no python3")
	}
	dir := t.TempDir()
	entered, trace := filepath.Join(dir, "entered"), filepath.Join(dir, "trace")
	env := append(os.Environ(), "AII_REAP_HOLDER_NO_PIDFD=child")
	var out lockedBuffer
	h, ready := startHolder(t, heldOptions{dir: dir, env: env, out: &out, prefix: []string{strace, "-f", "-qq", "-e", "trace=kill,tgkill,tkill,pidfd_send_signal", "-o", trace}},
		"sh", "-c", `: > "$0"`, entered)
	if !strings.HasPrefix(ready, "ready 1 0 none none: no pidfd (") || !strings.Contains(ready, "the command exited 127 without running") {
		t.Errorf("the holder's ready line does not declare the missing pidfd and the command reaped at 127: %q", ready)
	}
	if err := h.signal("TERM"); err == nil || !strings.Contains(err.Error(), "not signalled: no pidfd") {
		t.Errorf("a signal without a pidfd was not refused by name: %v", err)
	}
	if rc, said, err := h.sweep(); err != nil || rc != 0 {
		t.Errorf("the holder's sweep ended %d (%v): %s", rc, err, said)
	}
	if err := h.close(); err != nil {
		t.Errorf("the holder did not end 0: %v", err)
	}
	if _, err := os.Stat(entered); !os.IsNotExist(err) {
		t.Errorf("the command ran though its pidfd was never held: %v", err)
	}
	raw, err := os.ReadFile(trace)
	if err != nil {
		t.Fatal(err)
	}
	if m := regexp.MustCompile(`(?m)^[0-9]+ +(kill|tgkill|tkill|pidfd_send_signal)\(.*$`).FindAllString(string(raw), 3); len(m) > 0 {
		t.Errorf("the holder made a signal call though it held no pidfd: %v", m)
	}
	h2, skip := startHeld(t, heldOptions{dir: dir, env: env, out: &out}, "sh", "-c", `: > "$0"`, entered)
	if h2 != nil || !strings.Contains(skip, "unavailable") || !strings.Contains(skip, "no pidfd") {
		t.Errorf("startHeld did not report the coverage unavailable: %q", skip)
	}
}

// A holder reports its command's exit however it ends, failing or killed outright, and still sweeps what it
// left: the process left in a session of its own is alive before the sweep and gone after it.
func TestTheReapHolderReportsAnyExitAndStillSweeps(t *testing.T) {
	for _, c := range []struct {
		name, script string
		code         int
	}{
		{"fails", `setsid sleep 300 < /dev/null > /dev/null 2>&1 & echo $! > "$0/left"; exit 3`, 3},
		{"killed outright", `setsid sleep 300 < /dev/null > /dev/null 2>&1 & echo $! > "$0/left"; kill -KILL $$`, 137},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			var out lockedBuffer
			h, skip := startHeld(t, heldOptions{dir: dir, env: os.Environ(), out: &out}, "bash", "-c", c.script, dir)
			if skip != "" {
				t.Skip(skip)
			}
			select {
			case code := <-h.exit:
				if code != c.code {
					t.Errorf("the holder reported exit %d, want %d", code, c.code)
				}
			case <-time.After(10 * time.Second):
				h.abort()
				t.Fatal("the holder reported no exit")
			}
			var left int
			for deadline := time.Now().Add(5 * time.Second); left == 0 && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
				raw, _ := os.ReadFile(filepath.Join(dir, "left"))
				left, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
			}
			if left == 0 {
				h.abort()
				t.Fatal("the command never named what it left")
			}
			state := func() string {
				raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", left))
				if os.IsNotExist(err) {
					return "gone"
				}
				if err != nil {
					return "unknown"
				}
				if f := strings.Fields(string(raw[strings.LastIndexByte(string(raw), ')')+1:])); len(f) > 0 && f[0] != "Z" {
					return "alive"
				}
				return "gone"
			}
			if s := state(); s != "alive" {
				t.Errorf("what the command left is %s before the sweep", s)
			}
			if rc, said, err := h.sweep(); err != nil || rc != 0 {
				t.Errorf("the sweep ended %d (%v): %s", rc, err, said)
			}
			if s := state(); s != "gone" {
				t.Errorf("what the command left is %s after the sweep", s)
			}
			if err := h.close(); err != nil {
				t.Errorf("the holder did not end 0: %v", err)
			}
		})
	}
}
