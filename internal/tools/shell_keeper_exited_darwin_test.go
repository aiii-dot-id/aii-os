//go:build darwin

package tools

import "golang.org/x/sys/unix"

func keeperHasExited(n int) bool {
	p, err := unix.SysctlKinfoProc("kern.proc.pid", n)
	return err == nil && int(p.Proc.P_pid) == n && p.Proc.P_stat == szomb
}
