//go:build !windows

package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"syscall"
	"testing"
	"time"
)

// leftShell is a shell whose left jobs do not outlive the test.
func leftShell(t *testing.T) *ShellTool {
	t.Helper()
	st := &ShellTool{timeout: 20 * time.Second, sandbox: t.TempDir()}
	t.Cleanup(func() { st.left.end(0) })
	return st
}

func run(t *testing.T, st *ShellTool, command string) Result {
	t.Helper()
	res, err := st.Execute(context.Background(), map[string]any{"command": command})
	if err != nil || res.Error != "" {
		t.Fatalf("%s: err=%v error=%q", command, err, res.Error)
	}
	return res
}

func kept(st *ShellTool) []leftJob {
	st.left.mu.Lock()
	defer st.left.mu.Unlock()
	var out []leftJob
	for _, j := range st.left.jobs {
		out = append(out, *j)
	}
	return out
}

// groupLiveRead: whether the kernel's table was read (known), and if so
// whether the group has a member that has not exited, other than its
// keeper, whose pid is the group's number. A table that could not be read
// is nil, which is not an empty one.
func groupLiveRead(pgid int) (live, known bool) {
	groups := processGroups()
	if groups == nil {
		return false, false
	}
	for pid := range groups[pgid] {
		if pid != pgid {
			return true, true
		}
	}
	return false, true
}

// groupLive: the group is read, and has a member that has not exited.
func groupLive(pgid int) bool {
	live, _ := groupLiveRead(pgid)
	return live
}

func waitGone(t *testing.T, pgid int, within time.Duration) {
	t.Helper()
	if err := waitGoneBy(groupLiveRead, pgid, within, 20*time.Millisecond); err != nil {
		t.Fatal(err)
	}
}

// waitGoneBy: the group is gone only on a reading that was had and shows no
// member live. A reading that was not had is never gone; it is read again
// within the bound.
func waitGoneBy(read func(int) (live, known bool), pgid int, within, poll time.Duration) error {
	for deadline := time.Now().Add(within); ; time.Sleep(poll) {
		live, known := read(pgid)
		if known && !live {
			return nil
		}
		if time.Now().After(deadline) {
			if !known {
				return fmt.Errorf("process group %d: no reading of the process table was had in %s", pgid, within)
			}
			return fmt.Errorf("process group %d is still running after %s", pgid, within)
		}
	}
}

// A JOB THE COMMAND LEFT RUNNING IS SAID AND KEPT.
// Before, the shell returned and nothing knew of the job: one
// that held the output was told as an exit status with a caveat, one that
// had sent its output elsewhere was not told at all, and neither was
// anybody's to end.
func TestAJobTheCommandLeftRunningIsSaidAndKept(t *testing.T) {
	said := "[" + shellLeftJob + "]"
	for _, c := range []struct{ name, command, want string }{
		{"holding the output", `sleep 30 &`,
			"[exit status 0; a process the command left running still held its output after the exit — output from here on is not captured; no output]\n" + said},
		{"its output sent elsewhere", `sleep 30 >/dev/null 2>&1 &`, "[" + shellLeftJob + "; no output]"},
		{"after output of the command's own", `echo started; nohup sleep 30 >/dev/null 2>&1 & disown`, "started\n" + said},
		{"from a subshell, with a failing exit", `(sleep 30 >/dev/null 2>&1 &); exit 3`, "[exit status 3; no output]\n" + said},
	} {
		t.Run(c.name, func(t *testing.T) {
			st := leftShell(t)
			res := run(t, st, c.command)
			if res.Output != c.want {
				t.Fatalf("the result of %q:\n got %q\nwant %q", c.command, res.Output, c.want)
			}
			jobs := kept(st)
			if len(jobs) != 1 {
				t.Fatalf("one job was left and %d are kept", len(jobs))
			}
			if !groupLive(jobs[0].k.n) {
				t.Fatalf("the job that was said to be running is not: group %d", jobs[0].k.n)
			}
		})
	}
}

// WITH NOTHING LEFT THE RESULT IS WHAT IT WAS, TO THE BYTE, and nothing
// is kept: a job that ended before its shell did, or while the call was
// still reading its output, was never left.
func TestACommandThatLeftNothingSaysWhatItAlwaysSaid(t *testing.T) {
	st := leftShell(t)
	for _, c := range []struct{ command, want string }{
		{`echo hi`, "hi\n"},
		{`true`, ""},
		{`exit 3`, "[exit status 3; no output]"},
		{`echo a; exit 2`, "a\n[exit status 2]"},
		{`sleep 0.1 & wait; echo done`, "done\n"},
		{`sleep 0.2 & echo started`, "started\n"},
	} {
		if res := run(t, st, c.command); res.Output != c.want {
			t.Fatalf("the result of %q:\n got %q\nwant %q", c.command, res.Output, c.want)
		}
		if jobs := kept(st); len(jobs) != 0 {
			t.Fatalf("%q left nothing and %d jobs are kept", c.command, len(jobs))
		}
	}
}

// THE HOST ENDS WHAT IS KEPT: asked first, and killed when it does not
// go. This is what SAFE and a stop call (internal/app holds those two
// ends), through the registry every caller of the shell shares.
func TestEndingTheLeftJobsAsksThemToStopAndKillsWhatDoesNot(t *testing.T) {
	reg := NewRegistry(t.TempDir(), nil, Timeouts{})
	if reg.shell == nil {
		t.Skip("this host has no shell")
	}
	t.Cleanup(func() { reg.EndLeftJobs(0) })
	for _, command := range []string{
		`sleep 30 >/dev/null 2>&1 &`,
		`(trap '' TERM; sleep 30) >/dev/null 2>&1 &`, // ignores being asked
	} {
		res, err := reg.Execute(context.Background(), "shell", map[string]any{"command": command})
		if err != nil || res.Failed() {
			t.Fatalf("%s: %v %+v", command, err, res)
		}
	}
	jobs := kept(reg.shell)
	if len(jobs) != 2 {
		t.Fatalf("two jobs were left and %d are kept", len(jobs))
	}
	const wait = 400 * time.Millisecond
	began := time.Now()
	rep, err := reg.EndLeftJobs(wait)
	took := time.Since(began)
	// The job that went when asked leaves its group holding only its exited
	// keeper. The Mac's kernel refuses a KILL to such a group, and the ending
	// counts it apart, found empty after a refusal; the control
	// is TestAKillToAGroupWhoseOnlyMemberHasExitedIsRefusedOnlyOnTheMac. The
	// job that ignores being asked is still sleeping at its KILL on every
	// system, so at least one group must be counted sent, and at most one
	// refused, on the Mac only. The report does not say which group is
	// which. A group sent KILL may still show a member at the reading. The
	// checks that each job is gone follow whatever the counts say.
	refusedMay := 0
	if runtime.GOOS == "darwin" {
		refusedMay = 1
	}
	sentKill := rep.ReadEmpty + rep.ShowMember + rep.NotKnown
	if err != nil || sentKill+rep.RefusedEmpty != 2 || sentKill < 1 || rep.RefusedEmpty > refusedMay || rep.Unended != 0 {
		t.Errorf("at least one group sent KILL, the other sent KILL or, on the Mac only, found empty after a refused KILL, and none held: %+v, %v", rep, err)
	}
	if took < wait || took > wait+2*time.Second {
		t.Errorf("the ending took %s: the job that ignores being asked has %s, and is then killed", took, wait)
	}
	waitGone(t, jobs[0].k.n, time.Second) // it went when asked
	waitGone(t, jobs[1].k.n, 2*time.Second)
	if left := kept(reg.shell); len(left) != 0 {
		t.Fatalf("%d jobs are still kept after the ending", len(left))
	}
}

// AN EVENT BETWEEN THE ENDING AND A CALL'S END. A command already
// running when SAFE is entered, or when the host begins to stop, runs to
// its end. The job it leaves then would arrive in a list nobody reads
// again, so it is killed as it is left, and the result does not say a job
// is running.
func TestAJobLeftAfterTheEndingIsKilledAsItIsLeft(t *testing.T) {
	st := leftShell(t)
	if rep, err := st.left.end(time.Second); rep != (LeftJobsReport{}) || err != nil {
		t.Fatalf("nothing was kept: %+v, %v", rep, err)
	}
	res := run(t, st, `sleep 30 >/dev/null 2>&1 & echo $!`)
	var pid int
	if _, err := fmt.Sscanf(res.Output, "%d\n", &pid); err != nil || res.Output != fmt.Sprintf("%d\n", pid) {
		t.Fatalf("the result is the job's pid and nothing else, got %q (%v)", res.Output, err)
	}
	// A number not above 1 names a group or every process of the account to
	// a signal call: it fails here, before any.
	if pid <= 1 {
		t.Fatalf("the shell gave the job the number %d, which names no single process", pid)
	}
	// The job, found by the number the shell gave it (shellProcess). Nothing
	// is signalled by that number: nothing shows the process it names is
	// still the test's, so a job that outlives the deadline fails the test
	// and is left to end by itself.
	for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, alive := shellProcess(t, st, pid); !alive {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the job left after the ending (%d) is still running", pid)
		}
	}
	if jobs := kept(st); len(jobs) != 0 {
		t.Fatalf("%d jobs are kept after the ending", len(jobs))
	}
}

// A JOB THAT ENDS BY ITSELF IS FORGOTTEN at the next call's end, so the
// list is the jobs that are running and never the jobs there have been.
func TestAHundredJobsThatEndedLeaveNoneKept(t *testing.T) {
	st := leftShell(t)
	// A place for each, and a sweep often enough to see them end.
	st.left.bound, st.left.sweep = 200, 100*time.Millisecond
	for i := 0; i < 100; i++ {
		// Long enough to outlive the call's end on a loaded host: at 0.5 s
		// a gate under load saw the job end before the call looked.
		if res := run(t, st, `sleep 3 >/dev/null 2>&1 &`); res.Output != "["+shellLeftJob+"; no output]" {
			t.Fatalf("job %d was left running and the result says %q", i, res.Output)
		}
	}
	if len(kept(st)) == 0 {
		t.Fatal("jobs are running and none is kept")
	}
	// The sweep retires each job read empty twice; poll with a call until
	// all hundred have, rather than guess how long a loaded host takes.
	deadline := time.Now().Add(20 * time.Second)
	for {
		time.Sleep(200 * time.Millisecond)
		run(t, st, `true`)
		jobs := kept(st)
		if len(jobs) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("a hundred jobs have ended and %d are still kept", len(jobs))
		}
	}
}

// THE HOST'S OWN GROUP IS NEVER SIGNALLED, nor the two ids kill reads as
// "my group" and "everything I may signal".
func TestTheHostsOwnGroupIsNeverSignalled(t *testing.T) {
	for _, pgid := range []int{syscall.Getpgrp(), 1, 0, -7} {
		if err := sendGroupOS(pgid, syscall.Signal(0)); !errors.Is(err, errNotAJob) {
			t.Errorf("process group %d: %v, want the refusal", pgid, err)
		}
	}
}

// The reading itself, on this host: this process is in its own group.
func TestTheReadingOfProcessGroupsFindsThisProcess(t *testing.T) {
	if _, ok := processGroups()[syscall.Getpgrp()][os.Getpid()]; !ok {
		t.Fatal("this process is not in the reading of its own group")
	}
}

// UNDER ITS KEEPER A COMMAND'S PID IS NOT ITS GROUP: `kill --
// -$$` names no group, and `kill 0` reaches the command's own job and its
// keeper, which waits unreaped until its owner reaps it at the call's end.
func TestACommandsPidIsNotItsGroupAndKillZeroReachesItsOwnJob(t *testing.T) {
	st := leftShell(t)
	if res := run(t, st, `kill -0 -- -$$ 2>/dev/null; echo $?`); res.Output != "1\n" {
		t.Fatalf("the shell's own pid named a group: %q", res.Output)
	}
	res, err := st.Execute(context.Background(), map[string]any{"command": `sleep 30 >/dev/null 2>&1 & kill 0`})
	if err != nil {
		t.Fatal(err)
	}
	if jobs := kept(st); len(jobs) != 0 {
		t.Fatalf("kill 0 ended the command's group and %d jobs are kept (%q)", len(jobs), res.Output)
	}
}
