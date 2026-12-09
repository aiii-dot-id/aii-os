//go:build !windows

package tools

import (
	"bufio"
	"io"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

type ownGroup struct {
	c   *exec.Cmd
	in  io.WriteCloser
	out *bufio.Reader
}

func startOwnGroup(t *testing.T) *ownGroup {
	t.Helper()
	g := &ownGroup{c: exec.Command("sh", "-c", "read _ && echo alive")}
	g.c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	in, err := g.c.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := g.c.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := g.c.Start(); err != nil {
		t.Fatal(err)
	}
	g.in, g.out = in, bufio.NewReader(out)
	t.Cleanup(func() {
		_ = g.in.Close()
		_ = g.c.Process.Kill()
		_ = g.c.Wait()
	})
	return g
}

func answers(t *testing.T, g *ownGroup) bool {
	t.Helper()
	if _, err := io.WriteString(g.in, "are you there\n"); err != nil {
		return false
	}
	got := make(chan string, 1)
	go func() {
		line, _ := g.out.ReadString('\n')
		got <- line
	}()
	select {
	case line := <-got:
		return line == "alive\n"
	case <-time.After(10 * time.Second):
		t.Fatal("the test's own process neither answered nor ended within ten seconds")
		return false
	}
}

func TestAnEndingLeavesAGroupThatIsNotTheShellsRunning(t *testing.T) {
	t.Run("an ending of a list with a job left", func(t *testing.T) {
		other := startOwnGroup(t)
		st := leftShell(t)
		run(t, st, `sleep 30 >/dev/null 2>&1 &`)
		if js := kept(st); len(js) != 1 {
			t.Fatalf("fixture: want one kept job, got %d", len(js))
		}
		if _, err := st.left.end(0); err != nil {
			t.Fatalf("the ending: %v", err)
		}
		if js := kept(st); len(js) != 0 {
			t.Fatalf("the ending left %d jobs kept", len(js))
		}
		if !answers(t, other) {
			t.Fatalf("the test's own process group %d, which no shell call made, did not answer after the ending", other.c.Process.Pid)
		}
	})
	t.Run("the observer says so of an ended process", func(t *testing.T) {
		own := startOwnGroup(t)
		_ = own.c.Process.Kill()
		if answers(t, own) {
			t.Fatal("a process the test killed answered")
		}
	})
}
