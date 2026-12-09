//go:build darwin || ios

package tools

import (
	"maps"
	"testing"

	"golang.org/x/sys/unix"
)

// A PROCESS THAT HAS BEGUN TO EXIT IS IN NO GROUP. The kernel closes an exiting
// process's descriptors before it marks it SZOMB. A call that has read
// its output to the end can therefore find, between the two, the very
// process whose exit ended that output. Counted as a member, it was said
// to be a job the command left running: `sleep 0.2 & echo started`, once,
// in a Mac scope run under load. The kernel says such a process has begun
// to exit with P_WEXIT (0x2000 in <sys/proc.h>), and it runs nothing
// more.
func TestAProcessThatHasBegunToExitIsInNoGroup(t *testing.T) {
	const (
		pWexitOfTheKernel = 0x00002000 // P_WEXIT, <sys/proc.h>
		srun              = 2          // SRUN, <sys/proc.h>
	)
	row := func(pid, pgid int32, stat int8, flag int32) unix.KinfoProc {
		var p unix.KinfoProc
		p.Proc.P_pid, p.Proc.P_stat, p.Proc.P_flag = pid, stat, flag
		p.Proc.P_starttime = unix.Timeval{Sec: 7, Usec: pid}
		p.Eproc.Pgid = pgid
		return p
	}
	groups := groupsOf([]unix.KinfoProc{
		row(10, 10, srun, 0),                 // running
		row(11, 10, srun, pWexitOfTheKernel), // begun to exit, not yet SZOMB
		row(12, 10, szomb, 0),                // exited, waits to be reaped
		row(21, 20, srun, pWexitOfTheKernel), // a group whose one process is exiting
		row(31, 30, srun, 0x4),               // another flag, running
	})
	want := map[int]map[int]uint64{
		10: {10: 7_000_010},
		30: {31: 7_000_031},
	}
	if !maps.EqualFunc(groups, want, maps.Equal) {
		t.Fatalf("groups %v, want %v: a process that has begun to exit or has exited is in no group", groups, want)
	}
}
