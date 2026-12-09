//go:build !windows

package test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// ps distinguishes a zombie from a running child. If ps fails, only ESRCH
// confirms the PID disappeared. A denied observation gives no verdict.
func referenceProcessRunning(pid int) (bool, error) {
	if pid <= 0 {
		return false, fmt.Errorf("invalid pid %d", pid)
	}
	out, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	if state := strings.TrimSpace(string(out)); err == nil && state != "" {
		return !strings.HasPrefix(state, "Z"), nil
	}
	if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		return false, nil
	}
	if err == nil {
		err = errors.New("ps returned an empty process status")
	}
	return false, fmt.Errorf("pid %d: %w", pid, err)
}

func checkReferenceProcess(name string, pid int, wantRunning bool) error {
	running, err := referenceProcessRunning(pid)
	if err != nil {
		return fmt.Errorf("could not observe %s: %w", name, err)
	}
	if running == wantRunning {
		return nil
	}
	if running {
		return fmt.Errorf("%s %d outlived the reference gate", name, pid)
	}
	return fmt.Errorf("%s %d is no longer running", name, pid)
}

func TestReferenceProcessObservation(t *testing.T) {
	pid := os.Getpid()
	if err := checkReferenceProcess("live control", pid, true); err != nil {
		t.Fatal(err)
	}
	if err := checkReferenceProcess("live child", pid, false); err == nil {
		t.Fatal("a live child passed the exit check")
	}
	child := exec.Command("true")
	if err := child.Run(); err != nil {
		t.Fatal(err)
	}
	if err := checkReferenceProcess("finished child", child.Process.Pid, false); err != nil {
		t.Fatal(err)
	}
	if err := checkReferenceProcess("finished control", child.Process.Pid, true); err == nil {
		t.Fatal("a finished child passed the liveness check")
	}
	t.Run("unreaped zombie", func(t *testing.T) {
		child := exec.Command("true")
		if err := child.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = child.Wait() })
		pid := child.Process.Pid
		deadline := time.Now().Add(5 * time.Second)
		for {
			state, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
			if err != nil {
				t.Fatal(err)
			}
			if strings.HasPrefix(strings.TrimSpace(string(state)), "Z") {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("unreaped child %d did not become a zombie: %q", pid, state)
			}
			time.Sleep(10 * time.Millisecond)
		}
		if err := syscall.Kill(pid, 0); err != nil {
			t.Fatalf("the unreaped PID must still exist: %v", err)
		}
		if err := checkReferenceProcess("zombie child", pid, false); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("unavailable ps", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		for _, wantRunning := range []bool{false, true} {
			if err := checkReferenceProcess("live child", pid, wantRunning); !errors.Is(err, exec.ErrNotFound) {
				t.Errorf("wantRunning=%t: got %v, want observation error", wantRunning, err)
			}
		}
	})
}

// Signal the GATE, not just its runner. A run owns its temporary files until
// every child is gone, and the gate must retain failure evidence after waiting
// for that cleanup. The ordinary success/failure cases pin the reference
// command itself: no discovery, sharding or reduced race instrumentation.
func TestReferenceGateOwnsItsRunThroughCompletion(t *testing.T) {
	for _, mode := range []string{"success", "failure", "INT", "TERM"} {
		t.Run(mode, func(t *testing.T) {
			root, state, evidence := t.TempDir(), t.TempDir(), t.TempDir()
			// A release gate checks that its temporary root's tool is built from
			// the tree's own source, so the fixture carries it.
			if raw, err := os.ReadFile(filepath.Join("gatetmp", "main.go")); err != nil {
				t.Fatal(err)
			} else {
				write(t, root, "test/gatetmp/main.go", string(raw))
			}
			for _, name := range []string{"gate.sh", "gate-lock.sh", "toolchain.sh", "gate_space.py", "gate_space.json", "run_race_scope.sh", "evidence-seal.sh"} {
				raw, err := os.ReadFile(name)
				if err != nil {
					t.Fatal(err)
				}
				write(t, root, "test/"+name, string(raw))
				if err := os.Chmod(filepath.Join(root, "test", name), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			git(t, root, "init", "-q")
			git(t, root, "add", "test")
			git(t, root, "commit", "-qm", "fixture")
			// The fake driver refuses ANY command other than the full reference
			// suite and, after a reference that passed, its acceptance pass in
			// full race (discovery, import path, go test -json run). Its child is
			// stubborn; on Linux it also leaves the parent's group, like the
			// browser fixtures whose interrupted profiles were leaked. On success
			// it removes the profile it made, as a test leaves its scratch folder
			// ; otherwise the profile stays.
			const driver = `#!/bin/bash
if [ "$*" = version ]; then echo 'go version reference-fixture'; exit 0; fi
if [ "$*" = 'test -race -tags acceptance -list ^(Test|Example|Fuzz) ./test/acceptance' ]; then
 printf 'TestAcceptance\nok  fixture/test/acceptance 0s\n'
 exit 0
fi
if [ "$*" = 'list -race -tags acceptance -f {{.ImportPath}} ./test/acceptance' ]; then
 echo fixture/test/acceptance
 exit 0
fi
if [ "$*" = 'test -json -race -count=1 -timeout 30m -tags acceptance -run ^(TestAcceptance)$ ./test/acceptance' ]; then
 printf '{"Action":"start","Package":"fixture/test/acceptance"}\n{"Action":"run","Package":"fixture/test/acceptance","Test":"TestAcceptance"}\n{"Action":"output","Package":"fixture/test/acceptance","Test":"TestAcceptance","Output":"--- PASS: TestAcceptance (0.00s)\\n"}\n{"Action":"pass","Package":"fixture/test/acceptance","Test":"TestAcceptance"}\n{"Action":"output","Package":"fixture/test/acceptance","Output":"ok  \\tfixture/test/acceptance\\t0.01s\\n"}\n{"Action":"pass","Package":"fixture/test/acceptance","Elapsed":0.01}\n'
 exit 0
fi
[ "$*" = 'test -v -race -count=1 -timeout 90m ./...' ] || exit 81
set -eu
printf '%s\n' "$PPID" > "$FIXTURE_STATE/runner"
printf '%s\n' "$TMPDIR" > "$FIXTURE_STATE/tmpdir"
touch "$TMPDIR/owned-profile"
printf 'reference-output\n'
if [ "$FIXTURE_MODE" = success ]; then rm -f "$TMPDIR/owned-profile"; printf -- '--- PASS: TestNoPrivateTermInTheTree (0.00s)\n'; exit 0; fi
if [ "$FIXTURE_MODE" = failure ]; then exit 7; fi
trap '' HUP INT TERM
if [ "$FIXTURE_DETACH" = yes ]; then
 setsid sh -c 'trap "" HUP INT TERM; echo "$$" > "$FIXTURE_STATE/child"; while :; do sleep 1; done' &
else
 sh -c 'trap "" HUP INT TERM; echo "$$" > "$FIXTURE_STATE/child"; while :; do sleep 1; done' &
fi
printf '%s\n' "$$" > "$FIXTURE_STATE/driver"
while [ ! -s "$FIXTURE_STATE/child" ]; do sleep 0.01; done
touch "$FIXTURE_STATE/ready"
while :; do sleep 1; done
`
			fakeGo := filepath.Join(state, "go")
			if err := os.WriteFile(fakeGo, []byte(driver), 0o700); err != nil {
				t.Fatal(err)
			}
			control := exec.Command("sleep", "600")
			if err := control.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = control.Process.Kill(); _ = control.Wait() })
			var output lockedBuffer
			detach := "no"
			if runtime.GOOS == "linux" {
				detach = "yes"
			}
			termsFile := filepath.Join(state, "private-terms.txt")
			if err := os.WriteFile(termsFile, []byte("word:standin-private-term\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			env := append(os.Environ(), "AII_GO="+fakeGo, "GATE_ONLY=suite", "EVIDENCE_DIR="+evidence, "TMPDIR="+state,
				"AII_GATE_MODE=release", "AII_PRIVATE_TERMS="+termsFile,
				"FIXTURE_STATE="+state, "FIXTURE_MODE="+mode, "FIXTURE_DETACH="+detach, "AII_RACE_SCOPE_GRACE=1")
			// The one constructed command: its parent is the test's own (gateCommand). The holder is given its
			// arguments, folder and environment as built; nothing sets its Env afterwards.
			gate := gateCommand(t, context.Background(), root, gateTmpParent(t), env)
			// Negative controls must not leak their intentionally unowned jobs. On Linux the gate runs under a
			// holder of this subtest's own, whose sweep ends whatever it left, by holding and never by a mark
			// or a number read from a file; a holder that is unavailable skips the subtest
			// before the gate starts. Elsewhere no exit can be learned without reaping it, so no group number
			// is signalled at all: the gate itself is ended through its os.Process, which signals nothing once
			// it is waited for, and what the gate left is the subtest's own checks' to find.
			exited := make(chan error, 1)
			reaped := false
			var signalGate func(os.Signal) error
			if runtime.GOOS == "linux" {
				h, skip := startHeld(t, heldOptions{dir: gate.Dir, env: gate.Env, out: &output}, gate.Args...)
				if skip != "" {
					t.Skip(skip)
				}
				go func() {
					if c := <-h.exit; c == 0 {
						exited <- nil
					} else {
						exited <- fmt.Errorf("exit status %d", c)
					}
				}()
				signalGate = func(sig os.Signal) error {
					if sig == syscall.SIGINT {
						return h.signal("INT")
					}
					return h.signal("TERM")
				}
				t.Cleanup(func() {
					reapFixture(t, h)
					if err := h.close(); err != nil {
						t.Errorf("the holder did not end cleanly: %v", err)
					}
				})
			} else {
				gate.Stdout, gate.Stderr = &output, &output
				if err := gate.Start(); err != nil {
					t.Fatal(err)
				}
				go func() { exited <- gate.Wait() }()
				signalGate = gate.Process.Signal
				t.Cleanup(func() {
					if !reaped {
						_ = gate.Process.Kill()
						<-exited
					}
				})
			}
			if mode == "INT" || mode == "TERM" {
				deadline := time.Now().Add(scopeStopBudget)
				for {
					if _, err := os.Stat(filepath.Join(state, "ready")); err == nil {
						break
					}
					select {
					case err := <-exited:
						reaped = true
						t.Fatalf("gate exited before readiness: %v\n%s", err, output.String())
					default:
					}
					if time.Now().After(deadline) {
						t.Fatal("reference driver did not become ready")
					}
					time.Sleep(10 * time.Millisecond)
				}
				sig := syscall.SIGTERM
				if mode == "INT" {
					sig = syscall.SIGINT
				}
				if err := signalGate(sig); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case err := <-exited:
				reaped = true
				if (err == nil) != (mode == "success") {
					t.Fatalf("wrong gate outcome: %v\n%s", err, output.String())
				}
			case <-time.After(scopeStopBudget):
				t.Fatal("reference gate did not finish its owned cleanup")
			}
			for _, name := range []string{"driver", "child", "runner"} {
				raw, err := os.ReadFile(filepath.Join(state, name))
				if errors.Is(err, os.ErrNotExist) {
					continue // Some fixture modes finish before starting these children.
				}
				if err != nil {
					t.Error(err)
					continue
				}
				pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
				if err != nil {
					t.Errorf("invalid %s pid: %v", name, err)
				} else if err := checkReferenceProcess(name, pid, false); err != nil {
					t.Error(err)
				}
			}
			if err := checkReferenceProcess("unrelated control", control.Process.Pid, true); err != nil {
				t.Error(err)
			}
			raw, err := os.ReadFile(filepath.Join(state, "tmpdir"))
			if err != nil {
				t.Fatal(err)
			}
			// The runner removes its run directory only after a
			// run that succeeded; any other ending keeps it.
			if _, err := os.Stat(strings.TrimSpace(string(raw))); mode == "success" && !os.IsNotExist(err) {
				t.Errorf("run-owned temporary directory survived a successful run: %v", err)
			} else if mode != "success" && err != nil {
				t.Errorf("a %s run did not keep its run-owned temporary directory: %v", mode, err)
			}
			gateLog, _ := os.ReadFile(filepath.Join(evidence, "gate.log"))
			want := "verdict=FAIL"
			code := map[string]string{"success": "0", "failure": "7", "INT": "130", "TERM": "143"}[mode]
			if mode == "success" {
				want = "verdict=PASS"
			} else if strings.Contains(string(gateLog), "verdict=PASS") {
				t.Error("failed reference claimed PASS")
			}
			if !strings.Contains(string(gateLog), want) || !strings.Contains(string(gateLog), "exit="+code+" log=suite.log") {
				t.Errorf("missing verdict or stage status:\n%s", gateLog)
			}
			suiteLog, _ := os.ReadFile(filepath.Join(evidence, "suite.log"))
			if !strings.Contains(string(suiteLog), "reference-output") {
				t.Errorf("lost reference output:\n%s", suiteLog)
			}
			check := exec.Command("sh", "-c", "if command -v sha256sum >/dev/null 2>&1; then sha256sum -c SHA256SUMS; else shasum -a 256 -c SHA256SUMS; fi")
			check.Dir = evidence
			if out, err := check.CombinedOutput(); err != nil {
				t.Fatalf("unsealed reference outcome: %v\n%s", err, out)
			}
		})
	}
}

// Exercise the actual trap functions with deterministic observation seams.
// Real process tests above establish the OS boundary; these distinguish a kill
// request from completed cleanup without relying on the child's scheduling.
func TestReferenceCleanupWaitsAndRetainsUnfinishedFiles(t *testing.T) {
	gate, err := os.ReadFile("gate.sh")
	if err != nil {
		t.Fatal(err)
	}
	runner, err := os.ReadFile("run_race_scope.sh")
	if err != nil {
		t.Fatal(err)
	}
	function := func(raw []byte, name string) string {
		t.Helper()
		_, body, ok := strings.Cut(string(raw), name+"() {")
		if !ok {
			t.Fatalf("missing function %s", name)
		}
		body, _, ok = strings.Cut(body, "\n}")
		if !ok {
			t.Fatalf("unterminated function %s", name)
		}
		return name + "() {" + body + "\n}\n"
	}
	stop := function(gate, "stop_reference")
	cmd := exec.Command("sh", "-c", stop+`
reference_pid=424242
kill() { test "$*" = '-TERM 424242' || exit 81; sent=yes; }
wait() { test "${sent:-}" = yes && test "$*" = 424242 || exit 82; waited=yes; }
stop_reference 130
test "$reference_status" = 130 && test "${waited:-}" = yes
`)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("gate did not forward and wait: %v\n%s", err, out)
	}
	dir := t.TempDir()
	marker := filepath.Join(dir, ".aii-race-scope")
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// The runner takes its clean-up's decision from test/scopedecide, the
	// copy TestMain built (AII_SCOPEDECIDE).
	cmd = exec.Command("bash", "-c", function(runner, "cleanup")+`
scopedecide() { "$AII_SCOPEDECIDE" "$@"; }
run_dir=$1
run_dir_id=1:1
marker=$run_dir/.aii-race-scope
active_pids=
reference_log=
grace_seconds=0
sweep_strays() { return 1; }
cleanup
`, "incomplete-cleanup", dir)
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "cleanup incomplete; retained") {
		t.Fatalf("incomplete cleanup reported success or lost its recovery path: %v\n%s", err, out)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("files removed before process exit was established: %v", err)
	}
}

func TestRaceScopeKillsWhatIgnoresItsInterrupt(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the sweep finds what a run started through /proc")
	}
	for _, command := range []string{"sh", "bash", "setsid", "ps"} {
		if _, err := exec.LookPath(command); err != nil {
			t.Skipf("no %s", command)
		}
	}
	for _, tc := range []struct {
		scope    string
		sig      os.Signal
		children int
		retired  bool
		plant    bool
	}{
		{"rest", syscall.SIGTERM, 2, false, false},
		{"rest", os.Interrupt, 2, false, false},
		{"all", syscall.SIGTERM, shardedScopeChildren(t), false, false}, // a pair of shards per partitioned package, plus rest; each with a detached descendant
		{"rest", os.Interrupt, 2, true, false},                          // already gone is also a valid observation
		{"rest", syscall.SIGTERM, 2, false, true},                       // a number the run never started, planted in the children file
	} {
		var standIn *exec.Cmd
		if tc.plant {
			standIn = startStandIn(t)
		}
		t.Run(tc.scope+"/"+tc.sig.String()+"/retired="+strconv.FormatBool(tc.retired)+"/planted="+strconv.FormatBool(tc.plant), func(t *testing.T) {
			testRaceScopeUnresponsive(t, tc.scope, tc.sig, tc.children, tc.retired, standIn)
		})
		if standIn != nil {
			checkStandInLeftAlone(t, standIn)
		}
	}
}

// procRoot is where the process tables are read: /proc, and in TestAHolderThatCannotBeReadIsNotAnEmptyOne a
// tree of the test's own.
var procRoot = "/proc"

// observeProcess reports whether the process numbered pid is alive. Its absence (ENOENT) is a known end; any other
// failure to read it is an unknown, returned as an error and never taken for an end. A zombie has exited.
func observeProcess(pid int) (bool, error) {
	raw, err := os.ReadFile(procRoot + "/" + strconv.Itoa(pid) + "/stat")
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("process %d: %v", pid, err)
	}
	state, err := procState(raw)
	if err != nil {
		return false, fmt.Errorf("process %d: %v", pid, err)
	}
	return !exitedState(state), nil
}

// heldNow names the live processes a holder holds now: its own children, read from its own task lists. A run's
// leftovers are re-parented to the holder, the subreaper of everything the run started, so no other process can
// be among them. Every read is checked: no task list, a task list that cannot be read, or a child that cannot be
// observed is an error, so an unknown holder is never taken for an empty one.
func heldNow(holder int) ([]int, error) {
	dir := procRoot + "/" + strconv.Itoa(holder) + "/task"
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("holder %d: its tasks cannot be listed: %v", holder, err)
	}
	if len(ents) == 0 {
		return nil, fmt.Errorf("holder %d: no task could be found", holder)
	}
	var out []int
	for _, e := range ents {
		raw, err := os.ReadFile(dir + "/" + e.Name() + "/children")
		if err != nil {
			return nil, fmt.Errorf("holder %d: %v", holder, err)
		}
		for _, field := range strings.Fields(string(raw)) {
			pid, err := strconv.Atoi(field)
			if err != nil {
				return nil, fmt.Errorf("holder %d: a child %q is not a number", holder, field)
			}
			live, err := observeProcess(pid)
			if err != nil {
				return nil, err
			}
			if live {
				out = append(out, pid)
			}
		}
	}
	return out, nil
}

// AN UNKNOWN HOLDER IS NOT AN EMPTY ONE: heldNow and observeProcess read a tree of
// the test's own in place of /proc. A file where a folder or a file is expected cannot be read, which the
// account that runs the gate cannot be kept from by a file's mode. Cases:
//   - a holder with no task list, tasks that cannot be listed, a task list that cannot be read, a child whose
//     stat cannot be read, a stat with no command field, a stat whose state is no state letter: each an error,
//     and none an empty list;
//   - an empty task list: no error, and no child;
//   - a child that has exited (a zombie), and one that is absent: no error, and not held;
//   - a live child: held.
func TestAHolderThatCannotBeReadIsNotAnEmptyOne(t *testing.T) {
	root := t.TempDir()
	prev := procRoot
	procRoot = root
	t.Cleanup(func() { procRoot = prev })
	mk := func(p string, dir bool, body string) {
		t.Helper()
		full := filepath.Join(root, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if dir {
			if err := os.Mkdir(full, 0o755); err != nil {
				t.Fatal(err)
			}
			return
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mk("100/stat", false, "100 (holder) S 1")  // a holder with no task list
	mk("200/task/200/children", true, "")      // a task list that is a folder
	mk("300/task/300/children", false, "301 ") // a child whose stat is a folder
	mk("301/stat", true, "")
	mk("400/task/400/children", false, "")             // an empty task list
	mk("500/task/500/children", false, "501 502 503 ") // a zombie, an absent child, a live one
	mk("501/stat", false, "501 (sh) Z 500")
	mk("503/stat", false, "503 (sleep) S 500")
	mk("600/task/600/children", false, "601 ") // a child whose stat is malformed
	mk("601/stat", false, "601 no command field S 600")
	mk("700/task/700/children", false, "701 ") // a child whose state is no state letter
	mk("701/stat", false, "701 (sh) Q 700")
	mk("800/task", false, "") // tasks that cannot be listed
	for _, c := range []struct {
		holder int
		want   []int
		err    bool
	}{
		{100, nil, true},
		{200, nil, true},
		{300, nil, true},
		{400, nil, false},
		{500, []int{503}, false},
		{600, nil, true},
		{700, nil, true},
		{800, nil, true},
	} {
		got, err := heldNow(c.holder)
		if (err != nil) != c.err || fmt.Sprint(got) != fmt.Sprint(c.want) {
			t.Errorf("holder %d: %v (%v), want %v with error %v", c.holder, got, err, c.want, c.err)
		}
	}
	if live, err := observeProcess(301); err == nil || live {
		t.Errorf("a stat that cannot be read: alive=%v err=%v, want an error", live, err)
	}
}

// startStandIn starts a process of this test's own, outside any run: a stand-in for a number that names a
// process the run did not start, as a number read from a file does once its process has gone and the number is
// reused. It is ended by checkStandInLeftAlone through its own os.Process.
func startStandIn(t *testing.T) *exec.Cmd {
	t.Helper()
	c := exec.Command("sleep", "600")
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	return c
}

// procState reads the state of a /proc stat line, the one-letter field after the command: an error if the line has
// no command field or its next field is not one of the kernel's state letters, so malformed data is never taken for
// a state. Z, X and x are an exit.
func procState(raw []byte) (string, error) {
	i := bytes.LastIndexByte(raw, ')')
	if i < 0 {
		return "", fmt.Errorf("no command field in %q", raw)
	}
	f := strings.Fields(string(raw[i+1:]))
	if len(f) == 0 || len(f[0]) != 1 || !strings.Contains("RSDZTtWXxKPI", f[0]) {
		return "", fmt.Errorf("no state letter in %q", raw)
	}
	return f[0], nil
}

func exitedState(s string) bool { return s == "Z" || s == "X" || s == "x" }

// checkStandInLeftAlone reads what became of the stand-in. It is this test's own child and is not reaped until
// this check, so its number cannot have passed to another process meanwhile. Still running after the cleanup:
// it was left alone. Ended by a signal: the cleanup signalled it, the red. Ended any other way (its sleep ran
// out), or not observable: the control proves nothing, and fails as inconclusive. It then ends the stand-in
// through its own os.Process, which signals nothing once it is waited for.
func checkStandInLeftAlone(t *testing.T, c *exec.Cmd) {
	t.Helper()
	pid := c.Process.Pid
	// A cleanup's signal sent just before this look may not yet show in the
	// stand-in's state: the look waits up to a bound for an ending before it
	// calls the stand-in left alone, so a signal is never read as no signal.
	var state string
	var err error
	for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var raw []byte
		if raw, err = os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat"); err == nil {
			state, err = procState(raw)
		}
		if err != nil || exitedState(state) || !time.Now().Before(deadline) {
			break
		}
	}
	switch {
	case err != nil:
		t.Errorf("the planted stand-in (pid %d) could not be observed while it was still this test's own unreaped child: %v: the control is inconclusive", pid, err)
	case !exitedState(state):
		t.Logf("the planted stand-in (pid %d) was still running after the cleanup: it was left alone", pid)
	default:
		werr := c.Wait()
		var ee *exec.ExitError
		if errors.As(werr, &ee) {
			if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
				t.Errorf("the cleanup signalled a planted stand-in, a process the run never started (pid %d, ended by %v)", pid, ws.Signal())
				return
			}
		}
		t.Errorf("the planted stand-in (pid %d) ended by itself (%v): the control is inconclusive", pid, werr)
		return
	}
	_ = c.Process.Kill()
	_ = c.Wait()
}

// plantNumber appends the stand-in's number to a numbers file and reads it back: the write, the close and the
// read are each checked, so a plant that did not land cannot pass for one that was left alone.
func plantNumber(t *testing.T, file string, c *exec.Cmd) {
	t.Helper()
	f, err := os.OpenFile(file, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintf(f, "%d\n", c.Process.Pid); err != nil {
		f.Close()
		t.Fatalf("the plant was not written: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("the plant was not closed: %v", err)
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range strings.Fields(string(raw)) {
		if field == strconv.Itoa(c.Process.Pid) {
			return
		}
	}
	t.Fatalf("the plant %d was not read back from %s", c.Process.Pid, file)
}

func testRaceScopeUnresponsive(t *testing.T, scope string, sig os.Signal, wantChildren int, retired bool, standIn *exec.Cmd) {
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	children := filepath.Join(dir, "children")
	detached := filepath.Join(dir, "detached")
	fakeGo := filepath.Join(dir, "go")
	const fakeGoScript = "#!/bin/sh\n" + browserscopeStandIn + `if [ "$1" = list ]; then
 if [ "$2" = ./... ]; then
  printf 'fake/internal/%s\n' app dashboard identity store pluginhost updates other
 else
  echo "fake/${2#./}"
 fi
 exit 0
fi
case " $* " in
  *" -list "*) printf 'TestAlpha\nTestBravo\nok  fake/package 0s\n'; exit 0 ;;
esac
trap '' HUP INT TERM
setsid sh -c 'trap "" HUP INT TERM; echo "$$" > "$AII_RUNNER_DETACHED"; echo "$$" >> "$AII_RUNNER_CHILDREN"; if [ "$AII_CHILD_ALREADY_RETIRED" = true ]; then exit 0; fi; while :; do sleep 1; done' &
echo "$$" >> "$AII_RUNNER_CHILDREN"
while :; do sleep 1; done
`
	if err := os.WriteFile(fakeGo, []byte(fakeGoScript), 0o700); err != nil {
		t.Fatal(err)
	}

	// A planted number: written first, before the run writes its own, and read back with them.
	if standIn != nil {
		plantNumber(t, children, standIn)
	}
	// A process the run never started: it carries no mark of THIS run and
	// must be left alone whatever the sweep does.
	control := exec.Command("sleep", "60")
	control.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := control.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = control.Process.Kill(); _, _ = control.Process.Wait() }()

	var output lockedBuffer
	env := append(os.Environ(), "AII_GO="+fakeGo, "AII_TEST_SHARDS=2", "AII_RUNNER_CHILDREN="+children, nestedScopeTMPDIR(t),
		"AII_RACE_SCOPE_GRACE=1", "AII_RUNNER_DETACHED="+detached, "AII_CHILD_ALREADY_RETIRED="+strconv.FormatBool(retired))
	// The run is this subtest's by holding: it starts under a holder of its own,
	// whose sweep ends whatever it left. The children file is only read, to observe; no number read from it is
	// ever signalled, for once its process has gone a number may name another. A holder that is unavailable
	// skips the subtest before the run starts.
	h, skip := startHeld(t, heldOptions{dir: root, env: env, out: &output}, "sh", "test/run_race_scope.sh", scope)
	if skip != "" {
		t.Skip(skip)
	}
	var pids []int
	exited := make(chan error, 1)
	go func() {
		if c := <-h.exit; c == 0 {
			exited <- nil
		} else {
			exited <- fmt.Errorf("exit status %d", c)
		}
	}()
	t.Cleanup(func() {
		reapFixture(t, h)
		if err := h.close(); err != nil {
			t.Errorf("the holder did not end cleanly: %v", err)
		}
	})

	// pids is every number read, the plant's included; owned is the run's own, without it.
	var owned []int
	planted := false
	deadline := time.Now().Add(scopeStopBudget)
	for time.Now().Before(deadline) {
		raw, _ := os.ReadFile(children)
		pids, owned, planted = pids[:0], owned[:0], false
		for _, field := range strings.Fields(string(raw)) {
			pid, err := strconv.Atoi(field)
			if err != nil {
				t.Fatalf("child PID %q: %v", field, err)
			}
			pids = append(pids, pid)
			if standIn != nil && pid == standIn.Process.Pid {
				planted = true
			} else {
				owned = append(owned, pid)
			}
		}
		if len(owned) == wantChildren {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(owned) != wantChildren {
		t.Fatalf("the scope started %d of %d jobs and descendants", len(owned), wantChildren)
	}
	if standIn != nil && !planted {
		t.Fatalf("the planted number %d was not read from the children file", standIn.Process.Pid)
	}
	if retired {
		raw, err := os.ReadFile(detached)
		if err != nil {
			t.Fatal(err)
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
		if err != nil {
			t.Fatal(err)
		}
		for {
			live, err := observeProcess(pid)
			if err != nil {
				t.Fatalf("the fixture child could not be observed: %v", err)
			}
			if !live {
				break
			}
			if !time.Now().Before(deadline) {
				t.Fatal("fixture child did not retire before interruption")
			}
			time.Sleep(time.Millisecond)
		}
	}
	name := "TERM"
	if sig == os.Interrupt {
		name = "INT"
	}
	if err := h.signal(name); err != nil {
		t.Fatal(err)
	}
	// One second of grace was declared; the kill, the reap and the sweep
	// are what the rest of this bound is for.
	select {
	case err := <-exited:
		if err == nil {
			t.Error("an interrupted run said it passed")
		}
	case <-time.After(scopeStopBudget):
		t.Fatal("the run was still there six seconds after its interrupt: a job that ignored it held the runner")
	}
	survivors, unknown := 0, 0
	for _, pid := range owned {
		live, err := observeProcess(pid)
		if err != nil {
			unknown++
			t.Errorf("a marked process could not be observed: %v", err)
		} else if live {
			survivors++
		}
	}
	if survivors != 0 {
		t.Errorf("%d of %d marked processes outlived the run", survivors, len(owned))
	}
	if unknown != 0 {
		t.Errorf("%d of %d marked processes could not be observed: their ending is unconfirmed", unknown, len(owned))
	}
	if live, err := observeProcess(control.Process.Pid); err != nil || !live {
		t.Errorf("the sweep killed a process the run never started (or it could not be observed: %v)", err)
	}
	// pids, the plant's number among them, is read and kept, and nothing signals it: the holder's sweep ends
	// what the run left. Its parent checks that the planted stand-in was left alone.
	_ = pids
}

func TestRaceScopeSweepsWithAZeroPaddedGrace(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the sweep finds what a run started through /proc")
	}
	for _, command := range []string{"sh", "bash", "setsid"} {
		if _, err := exec.LookPath(command); err != nil {
			t.Skipf("no %s", command)
		}
	}
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	children := filepath.Join(dir, "children")
	fakeGo := filepath.Join(dir, "go")
	// A job that PASSES and leaves a detached descendant behind.
	const fakeGoScript = "#!/bin/sh\n" + browserscopeStandIn + `if [ "$1" = list ]; then
 if [ "$2" = ./... ]; then
  printf 'fake/internal/%s\n' app dashboard identity store pluginhost updates other
 else
  echo "fake/${2#./}"
 fi
 exit 0
fi
setsid sh -c 'trap "" HUP INT TERM; echo "$$" >> "$AII_RUNNER_CHILDREN"; while :; do sleep 1; done' &
# This fixture asserts that a STARTED descendant is swept. Do not let the
# passing parent exit before the descendant publishes its PID: the sweep
# may correctly kill it before its first instruction otherwise.
attempt=0
while [ ! -s "$AII_RUNNER_CHILDREN" ]; do
 attempt=$((attempt + 1))
 if [ "$attempt" -ge 500 ]; then echo "descendant startup timed out" >&2; exit 1; fi
 sleep 0.01
done
echo "ok  fake/other 0s"
`
	if err := os.WriteFile(fakeGo, []byte(fakeGoScript), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, grace := range []string{"08", "09", "00", "2", "not-a-number", "planted"} {
		var standIn *exec.Cmd
		if grace == "planted" {
			standIn = startStandIn(t)
		}
		t.Run(grace, func(t *testing.T) {
			_ = os.Remove(children)
			var output lockedBuffer
			g := grace
			if standIn != nil {
				g = "2"
			}
			env := append(os.Environ(), "AII_GO="+fakeGo, "AII_RUNNER_CHILDREN="+children, "AII_RACE_SCOPE_GRACE="+g, nestedScopeTMPDIR(t))
			// The run is this subtest's by holding; see testRaceScopeUnresponsive.
			h, skip := startHeld(t, heldOptions{dir: root, env: env, out: &output}, "sh", "test/run_race_scope.sh", "rest")
			if skip != "" {
				t.Skip(skip)
			}
			// The holder's sweep and close, once: at the subtest's end, and before the output is read whole.
			var once sync.Once
			finish := func() {
				once.Do(func() {
					reapFixture(t, h)
					if err := h.close(); err != nil {
						t.Errorf("the holder did not end cleanly: %v", err)
					}
				})
			}
			t.Cleanup(finish)
			select {
			case c := <-h.exit:
				if c != 0 {
					t.Fatalf("a passing run failed: exit status %d\n%s", c, output.String())
				}
			case <-time.After(10 * scopeStopBudget):
				t.Fatalf("a passing run did not finish within %v", 10*scopeStopBudget)
			}
			if standIn != nil {
				// The run's own descendant must have published its number first, so a file holding the plant
				// alone cannot pass for a started descendant. Then, a number the run never started, where the
				// survivors are read from.
				raw, err := os.ReadFile(children)
				if err != nil || len(strings.Fields(string(raw))) == 0 {
					t.Fatalf("the job's descendant published no number before the plant (%v)", err)
				}
				plantNumber(t, children, standIn)
			}
			if _, err := os.ReadFile(children); err != nil {
				t.Fatalf("the job's descendant never started: %v", err)
			}
			// What the run left is the holder's: a descendant whose parents have ended is the holder's own child.
			// The survivors are read from the holder's own task lists, never from a number in a file, so a number
			// that names another process can be neither counted nor signalled; the holder's sweep ends them. An
			// observation that could not be made is unknown, and fails as unknown, never as an empty holder.
			deadline := time.Now().Add(scopeStopBudget)
			var left []int
			var err error
			for {
				if left, err = heldNow(h.cmd.Process.Pid); err != nil || len(left) == 0 || !time.Now().Before(deadline) {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			switch {
			case err != nil:
				t.Errorf("grace %q: the holder's descendants could not be observed: %v", grace, err)
			case len(left) > 0:
				t.Errorf("grace %q: %d descendants outlived a run that said it passed", grace, len(left))
			}
			// The run's exit came on the holder's status pipe, before its output was drained: the octal
			// diagnostic is looked for only once the holder has been waited for and its output is whole.
			if err := octalAfterHolder(finish, h, &output); err != nil {
				t.Errorf("grace %q: %v", grace, err)
			}
		})
		if standIn != nil {
			checkStandInLeftAlone(t, standIn)
		}
	}
}
