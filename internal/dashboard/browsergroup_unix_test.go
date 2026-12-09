//go:build !windows

package dashboard

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/browsertest"
)

type browserGroup struct {
	exited chan struct{}
	group  *browsertest.UnixGroup
	term   bool
	ended  string
}

func startBrowserGroup(cmd *exec.Cmd) (*browserGroup, error) {
	g, err := browsertest.StartUnixGroup(cmd)
	if err != nil {
		return nil, err
	}
	return &browserGroup{exited: g.Exited(), group: g}, nil
}

func (b *browserGroup) exitStatus() string          { return b.group.ExitStatus() }
func (b *browserGroup) running() bool               { return b.group.Running() }
func (b *browserGroup) checkRunning() (bool, error) { return b.group.CheckRunning() }
func (b *browserGroup) stop() error {
	ended, err := b.group.StopWithTerm(b.term, browserTermBudget)
	b.ended = ended
	return err
}

func removeBrowserRunDirAll(path string) error {
	return os.RemoveAll(path)
}

func TestABrowserEndsWithTheBinaryThatStartedIt(t *testing.T) {
	if mode := os.Getenv("AII_BROWSER_GROUP_HELPER"); mode != "" {
		stand := map[string]*exec.Cmd{
			"killed":  exec.Command("/bin/sleep", "60"),
			"at once": exec.Command("/bin/sleep", "60"),
			"ends":    exec.Command("/bin/sleep", "0.3"),
		}[mode]
		b, err := startBrowserGroup(stand)
		if err != nil {
			fmt.Println("start:", err)
			return
		}
		fmt.Println(b.group.AnchorPID(), stand.Process.Pid)
		if mode == "at once" {
			os.Exit(0)
		}
		for deadline := time.Now().Add(60 * time.Second); mode == "ends" && b.running() && time.Now().Before(deadline); {
			time.Sleep(20 * time.Millisecond)
		}
		if mode == "ends" && !b.running() {
			fmt.Println("gone")
		}
		time.Sleep(60 * time.Second)
		runtime.KeepAlive(b)
		return
	}
	alive := func(id int) bool {
		err := syscall.Kill(id, 0)
		return err == nil || err == syscall.EPERM
	}
	goneWithin := func(id int, within time.Duration) bool {
		for deadline := time.Now().Add(within); alive(id); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				return false
			}
		}
		return true
	}
	helper := func(t *testing.T, mode string) (*exec.Cmd, int, int, <-chan string) {
		h := exec.Command(os.Args[0], "-test.run=^TestABrowserEndsWithTheBinaryThatStartedIt$")
		h.Env = append(os.Environ(), "AII_BROWSER_GROUP_HELPER="+mode)
		out, err := h.StdoutPipe()
		if err == nil {
			err = h.Start()
		}
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = h.Process.Kill(); _ = h.Wait() })
		said := make(chan string, 2)
		go func() {
			lines := bufio.NewReader(out)
			for {
				line, err := lines.ReadString('\n')
				if err != nil {
					return
				}
				said <- strings.TrimSpace(line)
			}
		}()
		var line string
		select {
		case line = <-said:
		case <-time.After(30 * time.Second):
		}
		var pgid, browser int
		if n, _ := fmt.Sscan(line, &pgid, &browser); n != 2 {
			t.Fatalf("the helper did not say its browser's group and process: %q", line)
		}
		return h, pgid, browser, said
	}
	endsWithItsBinary := func(t *testing.T, pgid, browser int) {
		t.Helper()
		if !goneWithin(browser, 10*time.Second) {
			_ = syscall.Kill(browser, syscall.SIGKILL)
			t.Errorf("the browser %d outlived the binary that started it", browser)
		}
		if !goneWithin(-pgid, 10*time.Second) {

			_ = syscall.Kill(-pgid, syscall.SIGKILL)
			t.Fatalf("the browser's group %d outlived the binary that started it", pgid)
		}
	}
	t.Run("killed outright", func(t *testing.T) {
		h, pgid, browser, _ := helper(t, "killed")
		if !alive(-pgid) || !alive(browser) {
			t.Fatalf("the stand-in browser %d in group %d was not running", browser, pgid)
		}
		_ = h.Process.Kill()
		_ = h.Wait()
		endsWithItsBinary(t, pgid, browser)
	})
	t.Run("dying at once", func(t *testing.T) {
		h, pgid, browser, _ := helper(t, "at once")
		_ = h.Wait()
		endsWithItsBinary(t, pgid, browser)
	})
	t.Run("ending by itself", func(t *testing.T) {
		h, pgid, browser, said := helper(t, "ends")
		select {
		case line := <-said:
			if line != "gone" {
				t.Fatalf("the helper said %q", line)
			}
		case <-time.After(10 * time.Second):
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
			t.Fatalf("the rig did not see the stand-in in group %d go", pgid)
		}
		if !alive(-pgid) {
			t.Fatalf("the group's id %d was let go while the rig still held the group", pgid)
		}
		_ = h.Process.Kill()
		_ = h.Wait()
		endsWithItsBinary(t, pgid, browser)
	})
	t.Run("a browser's helpers", func(t *testing.T) {
		pid := filepath.Join(t.TempDir(), "helper.pid")
		b, err := startBrowserGroup(exec.Command("/bin/sh", "-c", `sleep 60 & echo $! > "$0"; exit 0`, pid))
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-b.exited:
		case <-time.After(10 * time.Second):
			t.Fatal("the stand-in's first process did not end")
		}
		if !b.running() {
			t.Error("a browser whose first process ended while another runs was taken for gone")
		}
		if err := b.stop(); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(pid)
		if err != nil {
			t.Fatal(err)
		}
		var helperPid int
		if _, err := fmt.Sscan(string(raw), &helperPid); err != nil {
			t.Fatal(err)
		}

		if !goneWithin(helperPid, 10*time.Second) {
			t.Fatalf("stop left the browser's helper %d running", helperPid)
		}
	})
	t.Run("ended, not reaped", func(t *testing.T) {
		b, err := startBrowserGroup(exec.Command("/bin/sleep", "0"))
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := b.stop(); err != nil {
				t.Error(err)
			}
		}()
		unreaped := exec.Command("/bin/sleep", "0")
		unreaped.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pgid: b.group.AnchorPID()}
		if err := unreaped.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = unreaped.Wait() }()
		for deadline := time.Now().Add(10 * time.Second); b.running(); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("a process that ended and waits to be reaped was taken for one running")
			}
		}
	})
}

func TestABrowserOutsideTheGroupIsAskedToEndFirst(t *testing.T) {
	budget := browserTermBudget
	browserTermBudget = 300 * time.Millisecond
	t.Cleanup(func() { browserTermBudget = budget })
	for _, c := range []struct {
		name   string
		term   bool
		script string
		ended  string
		asked  bool
	}{
		{"ends when asked", true, `trap 'echo asked > "$0"; exit 0' TERM; : > "$1"; sleep 60 & wait`, endedByTerm, true},
		{"does not end when asked", true, `trap 'echo asked > "$0"' TERM; : > "$1"; while :; do sleep 60 & wait; done`, endedByKill, true},
		{"not asked", false, `trap 'echo asked > "$0"; exit 0' TERM; : > "$1"; sleep 60 & wait`, endedByGroupKill, false},
		{"ended before", true, `exit 0`, endedByItself, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			mark, ready := filepath.Join(dir, "asked"), filepath.Join(dir, "ready")
			b, err := startBrowserGroup(exec.Command("/bin/sh", "-c", c.script, mark, ready))
			if err != nil {
				t.Fatal(err)
			}
			b.term = c.term
			if c.ended == endedByItself {
				select {
				case <-b.exited:
				case <-time.After(10 * time.Second):
					t.Fatal("the stand-in did not end by itself")
				}
			} else {

				for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
					if _, err := os.Stat(ready); err == nil {
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("the stand-in never said it was ready")
					}
				}
			}
			if err := b.stop(); err != nil {
				t.Fatal(err)
			}
			if b.ended != c.ended {
				t.Errorf("stop found the stand-in ended %q, want %q", b.ended, c.ended)
			}
			if _, err := os.Stat(mark); (err == nil) != c.asked {
				t.Errorf("asked with SIGTERM: %v, want %v (%v)", err == nil, c.asked, err)
			}
		})
	}
}
