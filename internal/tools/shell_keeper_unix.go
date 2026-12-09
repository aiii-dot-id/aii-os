//go:build !windows

package tools

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
)

type keeper struct {
	cmd  *exec.Cmd
	hold *os.File
	n    int

	authorized bool
	reaped     bool
}

var errKeeperReleased = errors.New("the group's keeper has been released")

func keeperArgv() []string {
	return []string{"/bin/sh", "-c", "read _; kill -9 0"}
}

func startKeeperOS() (*keeper, error) {
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	argv := keeperArgv()
	c := exec.Command(argv[0], argv[1:]...)
	c.Stdin = r
	c.Env = []string{}
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := c.Start(); err != nil {
		_ = r.Close()
		_ = w.Close()
		return nil, err
	}
	_ = r.Close()
	return &keeper{cmd: c, hold: w, n: c.Process.Pid}, nil
}

func sendGroupOS(n int, sig syscall.Signal) error {
	if n <= 1 || n == syscall.Getpgrp() {
		return fmt.Errorf("process group %d: %w", n, errNotAJob)
	}
	return syscall.Kill(-n, sig)
}

func reapKeeperOS(k *keeper) {
	_ = k.cmd.Wait()
	_ = k.hold.Close()
}
