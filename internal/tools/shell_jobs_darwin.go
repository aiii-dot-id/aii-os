//go:build darwin || ios

package tools

import (
	"golang.org/x/sys/unix"
)

const szomb = 5

const pWexit = 0x00002000

func processGroups() map[int]map[int]uint64 {
	procs, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil
	}
	return groupsOf(procs)
}

func groupsOf(procs []unix.KinfoProc) map[int]map[int]uint64 {
	groups := make(map[int]map[int]uint64)
	for i := range procs {
		p := &procs[i]
		if p.Proc.P_stat == szomb || p.Proc.P_flag&pWexit != 0 {
			continue
		}
		pgid := int(p.Eproc.Pgid)
		if groups[pgid] == nil {
			groups[pgid] = make(map[int]uint64)
		}
		groups[pgid][int(p.Proc.P_pid)] = uint64(p.Proc.P_starttime.Sec)*1_000_000 + uint64(p.Proc.P_starttime.Usec)
	}
	return groups
}

func readGroupsStrict(ns []int) map[int]groupRead {
	out := make(map[int]groupRead, len(ns))
	for _, n := range ns {
		out[n] = readGroupStrict(n)
	}
	return out
}

func readGroupStrict(n int) groupRead {
	procs, err := unix.SysctlKinfoProcSlice("kern.proc.pgrp", n)
	if err != nil {
		return groupRead{}
	}
	r := groupRead{known: true, live: map[int]uint64{}}
	for i := range procs {
		p := &procs[i]
		if int(p.Eproc.Pgid) != n {
			return groupRead{}
		}
		pid := int(p.Proc.P_pid)
		live := p.Proc.P_stat != szomb && p.Proc.P_flag&pWexit == 0
		if pid == n {
			r.keeperSeen, r.keeperLive = true, live
			continue
		}
		if live {
			r.live[pid] = uint64(p.Proc.P_starttime.Sec)*1_000_000 + uint64(p.Proc.P_starttime.Usec)
		}
	}
	return r
}
