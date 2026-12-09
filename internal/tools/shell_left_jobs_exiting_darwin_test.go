//go:build darwin && !ios

package tools

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// exitingHolderEnv names the stand-in's environment variable: the number of
// descriptors it opens below the call's output and above it.
const exitingHolderEnv = "AII_TEST_EXITING_HOLDER"

// A PROCESS STILL EXITING WHEN ITS OUTPUT ENDS WAS NOT LEFT RUNNING. The kernel closes an exiting
// process's descriptors before it marks the process a zombie. A call reads
// its output to the end and then asks about jobs, so it can find, between
// the two, the very process whose exit ended that output. In a Mac scope
// run under load `sleep 0.2 & echo started` was once told it had left a job.
// The stand-in here makes that gap wide on purpose. Started with `&`, it
// holds the call's output at one descriptor with 4000 others below it and
// 4000 above. After 300 ms it exits, so the output ends while thousands of
// its descriptors are still to close. Counted as a member, it was told as a
// job left running in most calls (84 of 100 in the probe on the M3). Ten
// calls must each say only what the command printed and keep nothing.
func TestAProcessStillExitingWhenItsOutputEndsWasNotLeft(t *testing.T) {
	if n, err := strconv.Atoi(os.Getenv(exitingHolderEnv)); err == nil && n > 0 {
		holdTheOutputThenExit(n) // the stand-in, started by the shell below
	}
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsRune(bin, '\'') {
		t.Fatalf("the test binary's path %q holds a quote the command cannot carry", bin)
	}
	st := leftShell(t)
	st.extraEnv = []string{exitingHolderEnv + "=4000"}
	command := fmt.Sprintf(`'%s' -test.run='^TestAProcessStillExitingWhenItsOutputEndsWasNotLeft$' & echo started`, bin)
	for i := range 10 {
		res := run(t, st, command)
		if res.Output != "started\n" {
			t.Fatalf("call %d: the result is %q, want only what the command printed", i, res.Output)
		}
		if jobs := kept(st); len(jobs) != 0 {
			t.Fatalf("call %d: the stand-in had ended its output by exiting, and %d job(s) are kept", i, len(jobs))
		}
	}
}

// holdTheOutputThenExit is the stand-in. It opens n descriptors, holds
// the call's output at the next, opens n more, and exits 300 ms later. Each
// descriptor is its own open file, so each close is work the kernel does
// after it has closed the output. A step that fails says so on the output,
// so a stand-in that never held it is not taken for one that did.
func holdTheOutputThenExit(n int) {
	fail := func(fd, step int) {
		_, _ = unix.Write(fd, []byte(fmt.Sprintf("the stand-in failed at step %d\n", step)))
		os.Exit(step)
	}
	var lim unix.Rlimit
	if unix.Getrlimit(unix.RLIMIT_NOFILE, &lim) == nil && lim.Cur < uint64(2*n+64) {
		lim.Cur = min(uint64(2*n+64), lim.Max)
		_ = unix.Setrlimit(unix.RLIMIT_NOFILE, &lim)
	}
	null, err := unix.Open(os.DevNull, unix.O_RDWR, 0)
	if err != nil {
		fail(1, 1)
	}
	for range n {
		if _, err := unix.Open(os.DevNull, unix.O_RDONLY, 0); err != nil {
			fail(1, 2)
		}
	}
	held, err := unix.Dup(1)
	if err != nil {
		fail(1, 3)
	}
	_ = unix.Dup2(null, 1)
	_ = unix.Dup2(null, 2)
	for range n {
		if _, err := unix.Open(os.DevNull, unix.O_RDONLY, 0); err != nil {
			fail(held, 4)
		}
	}
	time.Sleep(300 * time.Millisecond)
	os.Exit(0)
}
