//go:build !windows

package browsertest

import (
	"fmt"
	"io"
	"os/exec"
	"slices"
	"sync"
	"syscall"
	"time"
)

type UnixGroup struct {
	cmd     *exec.Cmd
	exited  chan struct{}
	waitErr error
	anchor  *exec.Cmd
	hold    io.WriteCloser

	stopOnce sync.Once
	stopErr  error
	ended    string
}

const (
	EndedByItself    = "itself"
	EndedByTerm      = "SIGTERM"
	EndedByKill      = "SIGKILL after SIGTERM"
	EndedByGroupKill = "the group's kill"
)

func StartUnixGroup(cmd *exec.Cmd) (*UnixGroup, error) {
	RaiseOpenFiles()
	g := &UnixGroup{cmd: cmd, exited: make(chan struct{})}
	g.anchor = exec.Command("/bin/sh", "-c", `read -r line; kill -KILL 0`)
	g.anchor.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	hold, err := g.anchor.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("its anchor: %w", err)
	}
	g.hold = hold
	if err := g.anchor.Start(); err != nil {
		_ = hold.Close()
		return nil, fmt.Errorf("its anchor: %w", err)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pgid: g.anchor.Process.Pid}
	if err := cmd.Start(); err != nil {
		_ = g.anchor.Process.Kill()
		_ = g.anchor.Wait()
		return nil, err
	}
	go func() {
		g.waitErr = cmd.Wait()
		close(g.exited)
	}()
	return g, nil
}

func (g *UnixGroup) AnchorPID() int { return g.anchor.Process.Pid }

func (g *UnixGroup) Exited() chan struct{} { return g.exited }

func (g *UnixGroup) WaitErr() error {
	<-g.exited
	return g.waitErr
}

func (g *UnixGroup) ExitStatus() string {
	if g.cmd.ProcessState == nil {
		return "unknown exit status"
	}
	return g.cmd.ProcessState.String()
}

func (g *UnixGroup) Members() ([]int, error) {
	all, err := processGroupMembers(g.anchor.Process.Pid)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all, func(pid int) bool { return pid == g.anchor.Process.Pid }), nil
}

func (g *UnixGroup) CheckRunning() (bool, error) {
	others, err := g.Members()
	if err != nil {
		return false, err
	}
	return len(others) > 0, nil
}

func (g *UnixGroup) Running() bool {
	alive, err := g.CheckRunning()
	return err != nil || alive
}

func (g *UnixGroup) Stop() error {
	_, err := g.StopWithTerm(false, 0)
	return err
}

func (g *UnixGroup) StopWithTerm(term bool, budget time.Duration) (string, error) {
	g.stopOnce.Do(func() {
		pgid := g.anchor.Process.Pid
		select {
		case <-g.exited:
			g.ended = EndedByItself
		default:
			g.ended = EndedByGroupKill
			if term {
				g.ended = EndedByKill
				_ = g.cmd.Process.Signal(syscall.SIGTERM)
				select {
				case <-g.exited:
					g.ended = EndedByTerm
				case <-time.After(budget):
				}
			}
		}
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
		<-g.exited
		defer func() {
			_ = g.hold.Close()
			_ = g.anchor.Wait()
		}()

		deadline := time.Now().Add(30 * time.Second)
		for {
			others, err := g.Members()
			if err != nil {
				g.stopErr = fmt.Errorf("inspect process group %d: %w", pgid, err)
				return
			}
			if len(others) == 0 {
				return
			}
			if time.Now().After(deadline) {
				g.stopErr = fmt.Errorf("process group %d remained after SIGKILL: %v", pgid, others)
				return
			}
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
			time.Sleep(20 * time.Millisecond)
		}
	})
	return g.ended, g.stopErr
}
