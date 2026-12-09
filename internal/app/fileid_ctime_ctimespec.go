//go:build darwin || ios || freebsd || netbsd

package app

import "syscall"

func statCtimeNano(st *syscall.Stat_t) (int64, bool) {
	return st.Ctimespec.Nano(), true
}
