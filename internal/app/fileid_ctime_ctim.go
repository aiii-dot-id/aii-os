//go:build linux || android || openbsd || dragonfly || solaris || illumos || aix

package app

import "syscall"

func statCtimeNano(st *syscall.Stat_t) (int64, bool) {
	return st.Ctim.Nano(), true
}
