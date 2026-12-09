//go:build linux

package test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

const sweepHarness = `set -u
mode=$1 out=$2 testdir=$3 variant=$4
run=$out/run; mkdir -p "$run"
: > "$out/harness-started"
# the sweep's own functions, as the runner defines them, and the runner's scopedecide, which sweep_strays
# asks sweep-ready of: here the copy this suite's TestMain built, named in AII_SCOPEDECIDE
{ for f in still_running race_scope_sweep_py sweep_strays; do awk "/^$f\\(\\) \\{/,/^}/" "$testdir/run_race_scope.sh"; done
  printf 'scopedecide() { %q "$@"; }\n' "$AII_SCOPEDECIDE"; } > "$out/funcs.sh"
# a sentinel the run did not start, marked as today's sweep marks the run's own, with a child
AII_RACE_SCOPE_CHAIN=$run setsid bash -c 'sleep 300 < /dev/null > /dev/null 2>&1 & echo $! > "$0/sentinel-child"; echo $$ > "$0/sentinel"; exec sleep 300' "$out" < /dev/null > /dev/null 2>&1 &
i=0; while [ $i -lt 100 ] && ! { [ -s "$out/sentinel" ] && [ -s "$out/sentinel-child" ]; }; do sleep 0.02; i=$((i+1)); done
[ "$variant" = mismatch ] && { sleep 300 < /dev/null > /dev/null 2>&1 & }
# ISOLATION, checked here, before the runner is invoked: this namespace's /proc must hold
# exactly this harness, the sentinel and its child. Otherwise the runner is never started, and the harness
# exits 2, so a reader under test can never meet a process this test did not start.
pids=(); for p in /proc/[0-9]*; do pids+=("${p#/proc/}"); done
echo "${pids[*]}" > "$out/ns-pids"
want=" 1 $(cat "$out/sentinel") $(cat "$out/sentinel-child") "
[ ${#pids[@]} = 3 ] || { echo "the namespace holds ${#pids[@]} processes: ${pids[*]}" > "$out/refused"; exit 2; }
for p in "${pids[@]}"; do
	case $want in *" $p "*) ;; *) echo "the namespace holds $p, which this harness did not start" > "$out/refused"; exit 2 ;; esac
done
cat > "$out/runner.sh" << 'RUNNER'
: > "$3/runner-invoked"
set -u
run_dir=$1 script_dir=$2 out=$3 mode=$4
source "$out/funcs.sh"
stray() { AII_RACE_SCOPE_CHAIN=$run_dir bash -c 'setsid sleep 300 < /dev/null > /dev/null 2>&1 & echo $! > "$0/stray"' "$out"; }
case $mode in
	contained|stray-group) stray ;;
	contained-short) stray; export AII_RACE_SCOPE_SWEEP_SECONDS=3 ;;
	nested)
		python3 -I -c "$PRCTL" -c 'AII_RACE_SCOPE_CHAIN='"$run_dir"' setsid sleep 300 < /dev/null > /dev/null 2>&1 & echo $! > "$0/stray"; echo $$ > "$0/inner"; exec sleep 300' "$out" &
		i=0; while [ $i -lt 100 ] && ! { [ -s "$out/inner" ] && [ -s "$out/stray" ]; }; do sleep 0.02; i=$((i+1)); done
		kill -KILL "$(cat "$out/inner")" ;;
	reuse) export AII_RACE_SCOPE_SWEEP_EXTRA_CHILDREN="$$:$(cat "$out/sentinel"),$$:$(cat "$out/sentinel-child")" ;;
	orphan-exited) bash -c 'setsid sh -c "exit 0" < /dev/null > /dev/null 2>&1 & echo $! > "$0/stray"' "$out" ;;
	fail-read) stray; export AII_RACE_SCOPE_SWEEP_FAIL_READ=$$ ;;
	deadline) stray; export AII_RACE_SCOPE_SWEEP_NO_SIGNAL=1 AII_RACE_SCOPE_SWEEP_SECONDS=1 ;;
	parent-replaced)
		# a process of the run with a child of its own; between its discovery and the reading of its list,
		# its start time reads differently, as a replacement under the same number would
		bash -c 'sleep 300 < /dev/null > /dev/null 2>&1 & echo $! > "$0/replaced-child"; echo $$ > "$0/replaced"; exec sleep 300' "$out" &
		i=0; while [ $i -lt 100 ] && ! { [ -s "$out/replaced" ] && [ -s "$out/replaced-child" ]; }; do sleep 0.02; i=$((i+1)); done
		export AII_RACE_SCOPE_SWEEP_SHIFT=$(cat "$out/replaced") AII_RACE_SCOPE_SWEEP_SECONDS=1 ;;
	root-stat-fail) stray; export AII_RACE_SCOPE_SWEEP_STAT_FAIL=$$:1 AII_RACE_SCOPE_SWEEP_SECONDS=1 ;;
	thread-no-list) stray; export AII_RACE_SCOPE_SWEEP_CHILDREN_ENOENT=$$ AII_RACE_SCOPE_SWEEP_SECONDS=1 ;;
	many-slow)
		extra=; for i in $(seq 99900 99929); do extra="$extra,$$:$i"; done
		export AII_RACE_SCOPE_SWEEP_EXTRA_CHILDREN=${extra#,} AII_RACE_SCOPE_SWEEP_SLOW_STAT=100 AII_RACE_SCOPE_SWEEP_SECONDS=1 AII_RACE_SCOPE_SWEEP_COUNT=1 ;;
esac
sleep 0.3
echo $$ > "$out/runner"
# the interval on the kernel's boot clock (/proc/uptime: monotonic, in hundredths), read by bash itself, never
# the wall clock, which can step
read -r u0 _ < /proc/uptime; sweep_strays 2> "$out/sweep-err"; rc=$?; read -r u1 _ < /proc/uptime
echo "$rc" > "$out/sweep-rc"; echo $(( (10#${u1/./} - 10#${u0/./}) * 10 )) > "$out/sweep-ms"; : > "$out/sweep-done"
RUNNER
export PRCTL='import ctypes, os, sys
libc = ctypes.CDLL(None, use_errno=True)
if libc.prctl(36, 1, 0, 0, 0) != 0:
    sys.exit("prctl refused")
os.execv("/bin/bash", ["bash"] + sys.argv[1:])'
# THE RUNNER RUNS TRACED AND BOUNDED, AND NOTHING IS TORN DOWN BEFORE IT IS OBSERVED. The
# tracer runs in the background under an outer timeout of its own process group; the harness waits for the
# sweep's own completion marker, then records what is alive at once, and only then ends what is left. Which
# of three things ended the wait is recorded apart, in "watch": the sweep finished; the tracer ended before
# it did; or the watchdog expired (20 s), when the tracer's whole group is ended so the sweep cannot finish
# after it. The tracer's own exit is recorded apart too, in tracer-rc: 0 only when strace ran to its end.
(
	if [ "$variant" = subreaper ]; then set -- python3 -I -c "$PRCTL"; else set -- bash; fi
	timeout -k 5 30 strace -f -qq -e trace=open,openat,openat2 -o "$out/trace" "$@" "$out/runner.sh" "$run" "$testdir" "$out" "$mode" &
	echo $! > "$out/watch-pid"
	wait $!
	echo $? > "$out/tracer-rc"
) &
watcher=$!
i=0; while [ $i -lt 400 ] && [ ! -e "$out/sweep-done" ] && [ ! -e "$out/tracer-rc" ]; do sleep 0.05; i=$((i+1)); done
python3 -I "$out/observe.py" "$out" /proc stray sentinel sentinel-child replaced replaced-child > "$out/result"
echo $? > "$out/observe-rc"
if [ -e "$out/sweep-done" ]; then
	echo finished > "$out/watch"
	# the run's own processes left alive, observed above, are ended so the tracer reaches its end
	for n in stray replaced replaced-child; do [ -s "$out/$n" ] && kill -KILL "$(cat "$out/$n")" 2> /dev/null; done
elif [ -e "$out/tracer-rc" ]; then
	echo "the tracer ended (rc $(cat "$out/tracer-rc")) before the sweep finished" > "$out/watch"
else
	echo "expired: the sweep had not finished after 20 s" > "$out/watch"
	kill -KILL -- -"$(cat "$out/watch-pid")" 2> /dev/null
fi
wait $watcher
`

const sweepObserver = `import os, re, sys
out, table = sys.argv[1], sys.argv[2]
for name in sys.argv[3:]:
    try:
        with open(os.path.join(out, name)) as f:
            pid = int(f.read().strip())
    except FileNotFoundError:
        continue
    except (OSError, ValueError):
        print(name, 'unknown')
        continue
    try:
        with open(os.path.join(table, str(pid), 'stat'), 'rb') as f:
            raw = f.read().decode('ascii', 'replace')
    except (FileNotFoundError, ProcessLookupError):
        print(name, 'gone')
        continue
    except OSError:
        print(name, 'unknown')
        continue
    m = re.fullmatch(r'%d \((.*)\) ([A-Za-z]) .*' % pid, raw.strip(), re.S)
    state = m.group(2) if m else ''
    print(name, 'gone' if state in ('Z', 'X') else 'alive' if state in tuple('RSDTtWIPK') else 'unknown')
`

func observed(raw string) (map[string]string, error) {
	got := map[string]string{}
	for _, line := range strings.Split(raw, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		f := strings.Fields(line)
		if len(f) != 2 || (f[1] != "alive" && f[1] != "gone") {
			return nil, fmt.Errorf("a process's survival could not be observed: %q", line)
		}
		got[f[0]] = f[1]
	}
	return got, nil
}

func auditWhole(trace, out string, runner int) error {
	lines := strings.Split(trace, "\n")
	for _, p := range []string{out + "/funcs.sh", fmt.Sprintf("/proc/%d/stat", runner), out + "/sweep-done"} {
		if !openSucceeded(lines, p) {
			return fmt.Errorf("the open audit has no successful open of %s, so it is empty, cut short, or the open failed", p)
		}
	}
	return nil
}

func openSucceeded(lines []string, p string) bool {
	result := regexp.MustCompile(`\) += ([0-9]+)( |$)`)
	call := regexp.MustCompile(`^([0-9]+) +open(at2?)?\([^"]*"` + regexp.QuoteMeta(p) + `"`)
	for i := 0; i < len(lines); i++ {
		m := call.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		if result.MatchString(lines[i]) {
			return true
		}
		if !strings.HasSuffix(lines[i], "<unfinished ...>") {
			continue
		}
		for _, l := range lines[i+1:] {
			if strings.HasPrefix(l, m[1]+" ") && strings.Contains(l, "resumed>") {
				if result.MatchString(l) {
					return true
				}
				break
			}
		}
	}
	return false
}

func elapsed(raw string) (int, error) {
	ms, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("the sweep's elapsed time %q is not a measurement: %v", raw, err)
	}
	if ms < 0 {
		return 0, fmt.Errorf("the sweep's elapsed time %d ms is negative", ms)
	}
	return ms, nil
}

func rows(got map[string]string, names ...string) error {
	for _, n := range names {
		if got[n] == "" {
			return fmt.Errorf("no survival row for %s: its pid file was not written or the observer did not observe it", n)
		}
	}
	return nil
}

var sweepRows = map[string][]string{
	"contained": {"stray"}, "contained-short": {"stray"}, "stray-group": {"stray"}, "nested": {"stray"}, "orphan-exited": {"stray"},
	"fail-read": {"stray"}, "deadline": {"stray"}, "root-stat-fail": {"stray"}, "thread-no-list": {"stray"},
	"parent-replaced": {"replaced", "replaced-child"},
}

type sweepCase struct {
	refused bool
	refusal string
	invoked bool
	result  map[string]string
	rc      string
	ms      int
	trace   string
	stderr  string
	watch   string
	tracer  string
	pids    map[string]int
	out     string
}

func runSweepCase(t *testing.T, mode, variant string) sweepCase {
	t.Helper()
	return runSweepCaseIn(t, ".", mode, variant)
}

func runSweepCaseIn(t *testing.T, dir, mode, variant string) sweepCase {
	t.Helper()
	for _, tool := range []string{"unshare", "strace", "python3", "setsid", "bash"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("containment not run: no %s", tool)
		}
	}

	sd := os.Getenv("AII_SCOPEDECIDE")
	if sd == "" {
		t.Fatal("AII_SCOPEDECIDE is not set: TestMain builds test/scopedecide for the sweep's sweep-ready")
	}

	if !filepath.IsAbs(sd) {
		t.Fatalf("AII_SCOPEDECIDE names %s, which is not an absolute path", sd)
	}

	if fi, err := os.Stat(sd); err != nil || !fi.Mode().IsRegular() {
		t.Fatalf("AII_SCOPEDECIDE names %s, which is not a regular file: %v", sd, err)
	}
	if _, err := exec.LookPath(sd); err != nil {
		t.Fatalf("AII_SCOPEDECIDE names %s, which this account cannot run: %v", sd, err)
	}
	testdir, err := filepath.Abs(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	harness := filepath.Join(out, "harness.sh")
	if err := os.WriteFile(harness, []byte(sweepHarness), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(out, "observe.py"), []byte(sweepObserver), 0o600); err != nil {
		t.Fatal(err)
	}
	ns := []string{"--pid", "--fork", "--mount-proc"}
	if os.Geteuid() != 0 {
		ns = append([]string{"--user", "--map-root-user"}, ns...)
	}
	cmd := exec.Command("unshare", append(ns, "bash", harness, mode, out, testdir, variant)...)
	o, err := cmd.CombinedOutput()
	_, started := os.Stat(filepath.Join(out, "harness-started"))
	_, invoked := os.Stat(filepath.Join(out, "runner-invoked"))
	if started != nil {

		if os.Geteuid() != 0 {
			t.Skipf("containment not run as an ordinary account: %v %s", err, o)
		}
		t.Skipf("containment not run: no PID namespace could be made: %v %s", err, o)
	}
	if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 2 {

		why, rerr := os.ReadFile(filepath.Join(out, "refused"))
		if rerr != nil || !regexp.MustCompile(`^the namespace holds `).Match(why) {
			t.Fatalf("the harness exited 2 without its own refusal (%v %q):\n%s", rerr, why, o)
		}
		if !os.IsNotExist(invoked) {
			t.Fatalf("the harness refused the namespace (%s) and the runner's marker is not definitely absent: %v", strings.TrimSpace(string(why)), invoked)
		}
		return sweepCase{refused: true, refusal: strings.TrimSpace(string(why))}
	}
	if err != nil {
		t.Fatalf("the namespace harness failed after it started: %v\n%s", err, o)
	}
	read := func(name string) string {
		raw, err := os.ReadFile(filepath.Join(out, name))
		if err != nil {
			t.Fatalf("the harness left no %s: %v", name, err)
		}
		return strings.TrimSpace(string(raw))
	}
	c := sweepCase{invoked: invoked == nil, pids: map[string]int{}, out: out}
	for _, name := range []string{"stray", "sentinel", "sentinel-child", "runner", "replaced", "replaced-child"} {
		if raw, err := os.ReadFile(filepath.Join(out, name)); err == nil {
			c.pids[name], _ = strconv.Atoi(strings.TrimSpace(string(raw)))
		}
	}

	got := strings.Fields(read("ns-pids"))
	want := []string{"1", strconv.Itoa(c.pids["sentinel"]), strconv.Itoa(c.pids["sentinel-child"])}
	sort.Strings(got)
	sort.Strings(want)
	if strings.Join(got, " ") != strings.Join(want, " ") || !c.invoked {
		t.Fatalf("the namespace is not this test's alone, or the runner was not invoked: its /proc held %v, want %v", got, want)
	}
	if rc := read("observe-rc"); rc != "0" {
		t.Fatalf("the survival observer failed (rc %s); nothing it recorded counts", rc)
	}
	if c.result, err = observed(read("result")); err != nil {
		t.Fatal(err)
	}
	if err := rows(c.result, append([]string{"sentinel", "sentinel-child"}, sweepRows[mode]...)...); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(filepath.Join(out, "sweep-err")); err == nil {
		c.stderr = strings.TrimSpace(string(raw))
	}
	c.watch, c.tracer = read("watch"), read("tracer-rc")

	if c.watch != "finished" {
		t.Fatalf("the sweep did not finish: %s (tracer rc %s); the sweep said:\n%s", c.watch, c.tracer, c.stderr)
	}
	c.rc = read("sweep-rc")
	if c.ms, err = elapsed(read("sweep-ms")); err != nil {
		t.Fatal(err)
	}
	c.trace = read("trace")
	return c
}

var openedEnviron = regexp.MustCompile(`/proc/[0-9]+/(environ|cmdline)"`)

func noEnvironOpened(t *testing.T, c sweepCase) {
	t.Helper()
	if c.tracer != "0" {
		t.Errorf("the open audit is not whole: the tracer ended %s", c.tracer)
	}
	if err := auditWhole(c.trace, c.out, c.pids["runner"]); err != nil {
		t.Error(err)
	}
	if m := openedEnviron.FindAllString(c.trace, 5); len(m) > 0 {
		t.Errorf("the sweep opened a process's environment or arguments: %v", m)
	}
}

func TestTheRaceScopeSweepOpensNoProcessItDidNotStart(t *testing.T) {
	c := runSweepCase(t, "contained", "subreaper")
	for _, n := range []string{"sentinel", "sentinel-child"} {
		if c.result[n] != "alive" {
			t.Errorf("%s (pid %d), which the run did not start, is %s after the sweep", n, c.pids[n], c.result[n])
		}
	}
	noEnvironOpened(t, c)
	for _, n := range []string{"sentinel", "sentinel-child"} {
		if strings.Contains(c.trace, "/proc/"+strconv.Itoa(c.pids[n])+"/") {
			t.Errorf("the sweep opened an entry of %s (pid %d), which the run did not start and no list of the run named", n, c.pids[n])
		}
	}
	if c.result["stray"] != "gone" || c.rc != "0" {
		t.Errorf("the run's own stray is %s and the sweep ended %s; want gone and 0", c.result["stray"], c.rc)
	}
}

func TestTheRaceScopeSweepEndsAStrayInItsOwnProcessGroup(t *testing.T) {
	c := runSweepCase(t, "stray-group", "subreaper")
	if c.result["stray"] != "gone" || c.rc != "0" {
		t.Fatalf("with the subreaper, the stray (pid %d) is %s and the sweep ended %s; want gone and 0", c.pids["stray"], c.result["stray"], c.rc)
	}
	noEnvironOpened(t, c)
	m := runSweepCase(t, "stray-group", "plain")
	if m.result["stray"] != "alive" {
		t.Fatalf("without the subreaper the stray (pid %d) is %s: the sweep found a process the runner no longer owns", m.pids["stray"], m.result["stray"])
	}
}

func TestTheRaceScopeSweepEndsANestedRunnersStray(t *testing.T) {
	c := runSweepCase(t, "nested", "subreaper")
	if c.result["stray"] != "gone" || c.rc != "0" {
		t.Fatalf("the killed inner runner's stray (pid %d) is %s and the sweep ended %s; want gone and 0", c.pids["stray"], c.result["stray"], c.rc)
	}
	noEnvironOpened(t, c)
}

func TestTheRaceScopeSweepLeavesAReusedNumberAlone(t *testing.T) {
	c := runSweepCase(t, "reuse", "subreaper")
	for _, n := range []string{"sentinel", "sentinel-child"} {
		if c.result[n] != "alive" {
			t.Errorf("%s (pid %d), named by a reused number, is %s after the sweep", n, c.pids[n], c.result[n])
		}
	}
	noEnvironOpened(t, c)
	if c.rc != "0" {
		t.Errorf("the sweep ended %s, want 0", c.rc)
	}
}

func TestTheRaceScopeSweepTakesAnExitedOrphanAsGone(t *testing.T) {
	c := runSweepCase(t, "orphan-exited", "subreaper")
	if c.rc != "0" || c.result["stray"] != "gone" {
		t.Fatalf("with its orphan already exited the sweep ended %s and the orphan is %s; want 0 and gone", c.rc, c.result["stray"])
	}
}

func planted(t *testing.T, c sweepCase, what string) {
	t.Helper()
	if !strings.Contains(c.stderr, "race_scope_sweep: planted: "+what) {
		t.Fatalf("the planted condition (%s) did not happen; the sweep said:\n%s", what, c.stderr)
	}
}

func TestTheRaceScopeSweepFailsAnIncompleteWalk(t *testing.T) {
	c := runSweepCase(t, "fail-read", "subreaper")
	planted(t, c, "the children of")
	if c.rc != "1" {
		t.Fatalf("with the runner's own list unreadable the sweep ended %s, want 1", c.rc)
	}
}

func TestTheRaceScopeSweepStopsAtItsDeadline(t *testing.T) {
	c := runSweepCase(t, "deadline", "subreaper")
	planted(t, c, "no signal is sent to")
	if c.rc != "1" {
		t.Fatalf("with a stray that does not end the sweep ended %s, want 1", c.rc)
	}
	if c.ms > 2000 {
		t.Fatalf("the sweep took %d ms against a deadline of 1 s", c.ms)
	}
}

func TestTheRaceScopeRunnerStopsWithoutItsSubreaper(t *testing.T) {
	src, err := os.ReadFile("run_race_scope.sh")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	for _, tool := range []string{"bash", "uname", "sh"} {
		p, err := exec.LookPath(tool)
		if err != nil {
			t.Skipf("no %s", tool)
		}
		if err := os.Symlink(p, filepath.Join(bin, tool)); err != nil {
			t.Fatal(err)
		}
	}
	ns := []string{"--pid", "--fork", "--mount-proc"}
	if os.Geteuid() != 0 {
		ns = append([]string{"--user", "--map-root-user"}, ns...)
	}
	unshare, err := exec.LookPath("unshare")
	if err != nil {
		t.Skip("containment not run: no unshare")
	}

	setup := filepath.Join(t.TempDir(), "set-up")
	cmd := exec.Command(unshare, append(ns, filepath.Join(bin, "bash"), "-c", setupThen(`"$0" run_race_scope.sh rest`), filepath.Join(bin, "bash"), setup)...)
	cmd.Env = append(os.Environ(), "PATH="+bin, nestedScopeTMPDIR(t))
	o, err := cmd.CombinedOutput()
	if skip, fail := contained(setup, err, string(o), "python3 is needed on Linux"); fail != nil {
		t.Fatalf("without python3: %v", fail)
	} else if skip != "" {
		t.Skip(skip)
	}
	const prctl = `if libc.prctl(36, 1, 0, 0, 0) != 0:  # PR_SET_CHILD_SUBREAPER`
	if !strings.Contains(string(src), prctl) {
		t.Fatal("the prctl line the mutation removes is not in run_race_scope.sh")
	}
	dir := t.TempDir()
	mutated := strings.Replace(string(src), prctl, `if False:`, 1)
	if err := os.WriteFile(filepath.Join(dir, "run_race_scope.sh"), []byte(mutated), 0o700); err != nil {
		t.Fatal(err)
	}

	setup = filepath.Join(t.TempDir(), "set-up")
	run := exec.Command(unshare, append(ns, "bash", "-c", setupThen(`bash "$0" rest`), filepath.Join(dir, "run_race_scope.sh"), setup)...)
	run.Env = append(os.Environ(), nestedScopeTMPDIR(t))
	o, err = run.CombinedOutput()
	if skip, fail := contained(setup, err, string(o), "no subreaper"); fail != nil {
		t.Fatalf("with the prctl taken out: %v", fail)
	} else if skip != "" {
		t.Skip(skip)
	}
}

const setupMarkerFailed = 97

func setupThen(run string) string {
	return `: > "$1" || exit ` + strconv.Itoa(setupMarkerFailed) + `; ` + run + `; exit $?`
}

func contained(setup string, err error, out, want string) (skip string, fail error) {
	if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == setupMarkerFailed {
		return "", fmt.Errorf("the namespace was made but its setup marker could not be written: %s", out)
	}
	if _, serr := os.Stat(setup); serr != nil {
		if !os.IsNotExist(serr) {
			return "", fmt.Errorf("whether the namespace was made cannot be read: %v", serr)
		}
		return fmt.Sprintf("containment not run: the namespace could not be made: %v %s", err, out), nil
	}
	if err == nil || !strings.Contains(out, want) {
		return "", fmt.Errorf("in its namespace the runner said %q (%v); want it to stop: %s", out, err, want)
	}
	return "", nil
}

func TestTheSweepHarnessRefusesANamespaceThatIsNotItsOwn(t *testing.T) {
	c := runSweepCase(t, "contained", "mismatch")
	if !c.refused || c.invoked || !strings.HasPrefix(c.refusal, "the namespace holds 4 processes") {
		t.Fatalf("with one process the harness did not expect: refused=%v (%q), runner invoked=%v; want refused with 4 processes named, not invoked", c.refused, c.refusal, c.invoked)
	}
}

func TestTheRaceScopeSweepLeavesAReplacedParentAndItsChildAlone(t *testing.T) {
	c := runSweepCase(t, "parent-replaced", "subreaper")
	planted(t, c, "the start time of")
	for _, n := range []string{"replaced", "replaced-child"} {
		if c.result[n] != "alive" {
			t.Errorf("%s (pid %d), whose identity changed after it was found, is %s after the sweep", n, c.pids[n], c.result[n])
		}
	}
	noEnvironOpened(t, c)
	if c.rc != "1" {
		t.Errorf("with a process it could not confirm the sweep ended %s, want 1", c.rc)
	}
}

func TestTheRaceScopeSweepTakesNoFailedReadAsGone(t *testing.T) {
	for _, mode := range []string{"root-stat-fail", "thread-no-list"} {
		t.Run(mode, func(t *testing.T) {
			c := runSweepCase(t, mode, "subreaper")
			planted(t, c, map[string]string{"root-stat-fail": "the stat of", "thread-no-list": "the children file of"}[mode])
			if c.rc != "1" {
				t.Fatalf("%s: the sweep ended %s, want 1:\n%s", mode, c.rc, c.stderr)
			}
		})
	}
}

func TestTheRaceScopeSweepStartsNoReadAfterItsDeadline(t *testing.T) {
	c := runSweepCase(t, "many-slow", "subreaper")
	if c.rc != "1" {
		t.Fatalf("the sweep ended %s, want 1", c.rc)
	}
	if c.ms > 1300 {
		t.Fatalf("the sweep took %d ms against a deadline of 1 s and stats of 100 ms", c.ms)
	}
	m := regexp.MustCompile(`reads started after the deadline: ([0-9]+)`).FindStringSubmatch(c.stderr)
	if m == nil {
		t.Fatalf("the sweep did not count its reads after the deadline:\n%s", c.stderr)
	}
	if n, _ := strconv.Atoi(m[1]); n != 0 {
		t.Fatalf("the sweep opened %d entries after its deadline; want none", n)
	}
}

func TestTheSweepCaseChecksRefuseWhatTheyCannotSee(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("no python3")
	}
	out, table := t.TempDir(), t.TempDir()
	stats := map[string]string{"101": "garbage", "103": "", "104": "104 (sleep) Z 1 1 1", "105": "105 (a) b) S 1 1 1"}
	for pid, body := range stats {
		if err := os.MkdirAll(filepath.Join(table, pid), 0o755); err != nil {
			t.Fatal(err)
		}
		if body == "" {
			continue
		}
		if err := os.WriteFile(filepath.Join(table, pid, "stat"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(table, "102", "stat"), 0o755); err != nil {
		t.Fatal(err)
	}
	names := map[string]string{"stray": "101", "sentinel": "102", "replaced": "103", "sentinel-child": "104", "replaced-child": "105", "runner": "x"}
	for n, pid := range names {
		if err := os.WriteFile(filepath.Join(out, n), []byte(pid+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	o, err := exec.Command("python3", "-I", "-c", sweepObserver, out, table, "stray", "sentinel", "replaced", "sentinel-child", "replaced-child", "runner", "absent").Output()
	if err != nil {
		t.Fatalf("the observer failed: %v", err)
	}
	want := "stray unknown\nsentinel unknown\nreplaced gone\nsentinel-child gone\nreplaced-child alive\nrunner unknown\n"
	if string(o) != want {
		t.Fatalf("the observer said:\n%s\nwant:\n%s", o, want)
	}
	if _, err := observed(string(o)); err == nil {
		t.Error("a record with unknowns was accepted")
	}
	if _, err := observed("stray"); err == nil {
		t.Error("a record line with no state was accepted")
	}
	if got, err := observed("stray gone\nsentinel alive\n"); err != nil || got["stray"] != "gone" || got["sentinel"] != "alive" {
		t.Errorf("a whole record was read as %v, %v", got, err)
	}
	made := filepath.Join(t.TempDir(), "set-up")
	if err := os.WriteFile(made, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	never := filepath.Join(t.TempDir(), "set-up")
	exit1 := exec.Command("false").Run()
	exit97 := exec.Command("sh", "-c", "exit 97").Run()
	for _, c := range []struct {
		name, setup, out, want string
		err                    error
		skip, fail             bool
	}{
		{"made, the right refusal", made, "python3 is needed on Linux", "python3 is needed on Linux", exit1, false, false},
		{"made, a wrong diagnostic", made, "test scope: rest", "python3 is needed on Linux", exit1, false, true},
		{"made, no diagnostic", made, "", "no subreaper", exit1, false, true},
		{"made, the refusal and exit 0", made, "no subreaper", "no subreaper", nil, false, true},
		{"never made", never, "unshare: unshare failed: Operation not permitted", "no subreaper", exit1, true, false},
		{"made, the marker unwritable", never, "", "no subreaper", exit97, false, true},
	} {
		skip, fail := contained(c.setup, c.err, c.out, c.want)
		if (skip != "") != c.skip || (fail != nil) != c.fail {
			t.Errorf("%s: contained gave skip %q, fail %v; want skip %v, fail %v", c.name, skip, fail, c.skip, c.fail)
		}
	}

	if unshare, err := exec.LookPath("unshare"); err == nil {
		ns := []string{"--pid", "--fork", "--mount-proc"}
		if os.Geteuid() != 0 {
			ns = append([]string{"--user", "--map-root-user"}, ns...)
		}
		dir := t.TempDir()
		invoked := filepath.Join(dir, "invoked")
		standin := filepath.Join(dir, "runner.sh")
		if err := os.WriteFile(standin, []byte(": > \""+invoked+"\"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		unwritable := filepath.Join(dir, "no-such-folder", "set-up")
		o, err := exec.Command(unshare, append(ns, "bash", "-c", setupThen(`bash "$0"`), standin, unwritable)...).CombinedOutput()
		if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != setupMarkerFailed {
			if probe := exec.Command(unshare, append(ns, "true")...).Run(); probe != nil {
				t.Logf("the unwritable-marker case is not run: no namespace can be made here: %v", probe)
			} else {
				t.Errorf("with its marker unwritable the namespace's first process ended %v, not exit %d: %s", err, setupMarkerFailed, o)
			}
		} else {
			_, serr := os.Stat(invoked)
			_, fail := contained(unwritable, err, string(o), "no subreaper")
			if !os.IsNotExist(serr) {
				t.Errorf("with its marker unwritable the first process still invoked the runner (%v)", serr)
			}
			if fail == nil {
				t.Error("an unwritable setup marker in a namespace that was made was not a failure")
			}
			if os.IsNotExist(serr) && fail != nil {

				t.Logf("the unwritable-marker case ran: exit %d in a namespace that was made, no runner invoked", setupMarkerFailed)
			}
		}
	}
	for _, raw := range []string{"", "1.5", "x", "-5"} {
		if _, err := elapsed(raw); err == nil {
			t.Errorf("an elapsed time of %q was accepted as a measurement", raw)
		}
	}
	if ms, err := elapsed("1500"); err != nil || ms != 1500 {
		t.Errorf("a valid elapsed time of 1500 ms was read as %d, %v", ms, err)
	} else if ms <= 1300 {
		t.Error("a valid over-budget measurement no longer exceeds the many-slow bound")
	}
	if err := rows(map[string]string{"sentinel": "alive"}, "sentinel", "stray"); err == nil {
		t.Error("a record with no row for a name the case reads was accepted")
	}
	if err := rows(map[string]string{"sentinel": "alive", "stray": "gone"}, "sentinel", "stray"); err != nil {
		t.Errorf("a record with every row was refused: %v", err)
	}
	lines := []string{
		`12 openat(AT_FDCWD, "/t/o/funcs.sh", O_RDONLY) = 3`,
		`13 openat(AT_FDCWD, "/proc/12/stat", O_RDONLY|O_CLOEXEC) = 3`,
		`12 openat(AT_FDCWD, "/t/o/sweep-done", O_WRONLY|O_CREAT|O_TRUNC, 0666) = 3`,
	}
	if err := auditWhole(strings.Join(lines, "\n"), "/t/o", 12); err != nil {
		t.Errorf("the whole audit was refused: %v", err)
	}
	split := lines[0] + "\n" + lines[1] + "\n" + `12 openat(AT_FDCWD, "/t/o/sweep-done", O_WRONLY|O_CREAT|O_TRUNC, 0666 <unfinished ...>` + "\n" + `14 read(3, "", 4096) = 0` + "\n" + `12 <... openat resumed>) = 3`
	if err := auditWhole(split, "/t/o", 12); err != nil {
		t.Errorf("a whole audit with a split open was refused: %v", err)
	}
	for name, trace := range map[string]string{"empty": "", "cut before the sweep": lines[0], "cut before the end": lines[0] + "\n" + lines[1],
		"another runner's stat": strings.Join(lines, "\n"), "a path that only names the marker": lines[0] + "\n" + lines[1] + "\n" + `12 write(1, "/t/o/sweep-done", 15) = 15`,
		"a failed source open":    `12 openat(AT_FDCWD, "/t/o/funcs.sh", O_RDONLY) = -1 ENOENT (No such file or directory)` + "\n" + lines[1] + "\n" + lines[2],
		"a failed marker open":    lines[0] + "\n" + lines[1] + "\n" + `12 openat(AT_FDCWD, "/t/o/sweep-done", O_WRONLY|O_CREAT|O_TRUNC, 0666) = -1 EACCES (Permission denied)`,
		"a split open that fails": lines[0] + "\n" + lines[1] + "\n" + `12 openat(AT_FDCWD, "/t/o/sweep-done", O_WRONLY|O_CREAT|O_TRUNC, 0666 <unfinished ...>` + "\n" + `14 read(3, "", 4096) = 0` + "\n" + `12 <... openat resumed>) = -1 EACCES (Permission denied)`} {
		runner := 12
		if name == "another runner's stat" {
			runner = 99
		}
		if auditWhole(trace, "/t/o", runner) == nil {
			t.Errorf("an audit %s was accepted", name)
		}
	}
}

const (
	sweepWaitLoop = "        while fds and left() > 0:\n"
	sweepWaitPoll = "            for fd, _ in poller.poll(max(1, int(left() * 1000))):\n"
)

func plantedSweep(t *testing.T, src string, skip bool) string {
	t.Helper()
	for _, anchor := range []string{sweepWaitLoop, sweepWaitPoll} {
		if n := strings.Count(src, anchor); n != 1 {
			t.Fatalf("the sweep's wait is not as this control plants it: %q is there %d times, want 1", strings.TrimSpace(anchor), n)
		}
	}
	held := "        if fds:\n" +
		"            say('planted: no death it signalled is seen')\n"
	if skip {
		held += "            say('planted: the wait is skipped')\n" +
			"            fds.clear()\n"
	}
	poll := "            seen = poller.poll(max(1, int(left() * 1000)))\n" +
		"            if seen:\n" +
		"                time.sleep(0.01)\n" +
		"                continue\n" +
		"            for fd, _ in seen:\n"
	src = strings.Replace(src, sweepWaitLoop, held+sweepWaitLoop, 1)
	src = strings.Replace(src, sweepWaitPoll, poll, 1)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "run_race_scope.sh"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestTheRaceScopeSweepWaitsForEachDeathItSignalledToBeSeen(t *testing.T) {
	raw, err := os.ReadFile("run_race_scope.sh")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	waiting := func(c sweepCase) bool {
		return strings.Contains(c.stderr, fmt.Sprintf("race_scope_sweep: the deadline passed waiting for [%d] to end", c.pids["stray"]))
	}
	c := runSweepCaseIn(t, plantedSweep(t, src, false), "contained-short", "subreaper")
	planted(t, c, "no death it signalled is seen")
	if c.rc == "0" {
		t.Fatalf("the sweep ended 0 though no death it signalled was seen: it did not hold its success back for the death:\n%s", c.stderr)
	}
	if c.rc != "1" || !waiting(c) {
		t.Fatalf("with no death it signalled seen, the sweep ended %s; want 1 at its deadline, still waiting for the stray (pid %d) by its own line:\n%s", c.rc, c.pids["stray"], c.stderr)
	}
	noEnvironOpened(t, c)
	m := runSweepCaseIn(t, plantedSweep(t, src, true), "contained", "subreaper")
	planted(t, m, "no death it signalled is seen")
	planted(t, m, "the wait is skipped")
	if m.rc != "0" || m.result["stray"] != "gone" || waiting(m) {
		t.Fatalf("the copy that skips its wait ended %s with the stray %s (waiting line %t); want 0, gone and no waiting line, its success with no death seen, and not another fault:\n%s", m.rc, m.result["stray"], waiting(m), m.stderr)
	}
}
