//go:build acceptance && !windows

package main

import "syscall"

const seedReadFlags = syscall.O_NOFOLLOW | syscall.O_NONBLOCK
