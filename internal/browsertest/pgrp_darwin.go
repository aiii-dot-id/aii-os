//go:build darwin && !ios

package browsertest

import "golang.org/x/sys/unix"

func processGroupMembers(pgid int) ([]int, error) {
	kinfo, err := unix.SysctlKinfoProcSlice("kern.proc.pgrp", pgid)
	if err != nil {
		return nil, err
	}
	var running []int
	for _, k := range kinfo {
		if k.Proc.P_stat != szomb {
			running = append(running, int(k.Proc.P_pid))
		}
	}
	return running, nil
}

const szomb = 5
