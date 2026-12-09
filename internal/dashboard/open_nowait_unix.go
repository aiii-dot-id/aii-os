//go:build unix

package dashboard

import "syscall"

const openNoWait = syscall.O_NONBLOCK
