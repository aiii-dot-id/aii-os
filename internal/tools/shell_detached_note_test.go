//go:build !windows

package tools

import (
	"context"
	"errors"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
)

const (
	linuxDetachedDescription = " On Linux a process a command starts in a session of its own (setsid, a daemon) can outlive the command's time limit and a stopped turn. If you start one, end it yourself."
	linuxDetachedAsked       = "Linux: the host asked this command's process group to end. A process the command started in a session of its own (setsid, a daemon) is outside that group and may still be running."
	linuxDetachedNote        = "Linux: a process the command started in a session of its own (setsid, a daemon) may still be running."
)

func TestAnInterruptedResultSaysWhatTheHostDidNotReach(t *testing.T) {
	timeout := func() (context.Context, func()) { return context.Background(), func() {} }
	stopped := func() (context.Context, func()) {
		ctx, stop := context.WithCancel(context.Background())
		go func() { time.Sleep(300 * time.Millisecond); stop() }()
		return ctx, stop
	}
	deadline := func() (context.Context, func()) {
		return context.WithTimeout(context.Background(), 300*time.Millisecond)
	}
	for _, c := range []struct {
		name string
		ctx  func() (context.Context, func())
		ceil time.Duration
		main string
	}{
		{"the ceiling", timeout, 300 * time.Millisecond, "[timed out after 300ms — no exit status; no output]"},
		{"a stop", stopped, time.Minute, "[the turn was stopped before this command finished — no exit status; no output]"},
		{"the turn's deadline", deadline, time.Minute, "[the turn ran out of time before this command finished — no exit status; no output]"},
	} {
		t.Run(c.name, func(t *testing.T) {
			st := &ShellTool{timeout: c.ceil, sandbox: t.TempDir()}
			ctx, cancel := c.ctx()
			defer cancel()
			res, err := st.Execute(ctx, map[string]any{"command": "sleep 30"})
			if err != nil {
				t.Fatal(err)
			}
			want := c.main
			switch runtime.GOOS {
			case "darwin":
				want += "\n" + shellDetachedAsked
			case "linux":
				want += "\n" + linuxDetachedAsked
			}
			if res.Output != want || res.Trailer != want {
				t.Errorf("output %q, trailer %q, want both %q", res.Output, res.Trailer, want)
			}
		})
	}
	desc := (&ShellTool{}).Description()
	limit := "can outlive the command's time limit, a stop and SAFE. If you start one, end it yourself."
	switch runtime.GOOS {
	case "darwin":
		if !strings.Contains(desc, limit) || !strings.HasPrefix(shellDetachedAsked, "macOS: the host asked this command's process group to end.") || !strings.HasPrefix(shellDetachedNote, "macOS: a process the command started") {
			t.Errorf("on a Mac the description and the notes must carry the named limit: %q / %q / %q", desc, shellDetachedAsked, shellDetachedNote)
		}
	case "linux":
		if strings.Count(desc, linuxDetachedDescription) != 1 || shellDetachedAsked != linuxDetachedAsked || shellDetachedNote != linuxDetachedNote {
			t.Errorf("on Linux the description and the notes must carry the named limit as ruled: %q / %q / %q", desc, shellDetachedAsked, shellDetachedNote)
		}
	default:
		if strings.Contains(desc, limit) || shellDetachedAsked != "" || shellDetachedNote != "" {
			t.Errorf("elsewhere nothing is added: description %q, notes %q %q", desc, shellDetachedAsked, shellDetachedNote)
		}
	}
}

func TestOnAMacAFailedSignalIsNotSaidToHaveAsked(t *testing.T) {
	prev := shellTreeKill
	t.Cleanup(func() { shellTreeKill = prev })
	calls := 0
	shellTreeKill = func(*shellTree, *exec.Cmd) error { calls++; return errors.New("stood in: the signal failed") }
	st := &ShellTool{timeout: 200 * time.Millisecond, sandbox: t.TempDir()}
	res, err := st.Execute(context.Background(), map[string]any{"command": "sleep 1"})
	if err != nil {
		t.Fatal(err)
	}
	want := "[timed out after 200ms — no exit status; no output]"
	switch runtime.GOOS {
	case "darwin":
		want += "\n" + shellDetachedNote
	case "linux":
		want += "\n" + linuxDetachedNote
	}
	if calls != 1 {
		t.Errorf("the cancellation's signal was asked %d times, want exactly once: the line must follow a signal that was tried and failed", calls)
	}
	if res.Output != want || res.Trailer != want {
		t.Errorf("output %q, trailer %q, want both %q", res.Output, res.Trailer, want)
	}
}
