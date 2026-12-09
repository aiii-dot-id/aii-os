//go:build windows

package dashboard

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

const (
	winGroupHelperEnv     = "AII_WIN_BROWSER_GROUP_HELPER"
	winGroupPIDFileEnv    = "AII_WIN_BROWSER_GROUP_PIDFILE"
	winGroupExitAfterEnv  = "AII_WIN_BROWSER_GROUP_EXIT_AFTER_SPAWN"
	winGroupMarkerPathEnv = "AII_WIN_BROWSER_GROUP_MARKER"
	winGroupCancelFileEnv = "AII_WIN_BROWSER_GROUP_CANCEL"
	winStillActive        = 259
	winHelperMaxLifetime  = 30 * time.Second
)

func TestWindowsBrowserGroupLifetime(t *testing.T) {
	if mode := os.Getenv(winGroupHelperEnv); mode != "" {
		runWindowsBrowserGroupHelper(mode)
		return
	}

	t.Run("normal_cleanup_kills_child_and_descendant_leaves_bystander_untouched", testWinNormalCleanup)
	t.Run("first_process_exits_while_descendant_runs_then_stop_kills_descendant", testWinFirstExitThenStop)
	t.Run("abrupt_test_parent_exit_kills_child_and_descendant_leaves_bystander_untouched", testWinAbruptParentExit)
	t.Run("abrupt_parent_exit_during_launch_before_resume_kills_child_leaves_bystander_untouched", testWinAbruptParentDuringLaunch)
	t.Run("partial_launch_failure_leaves_no_live_process_and_no_execution_before_resume", testWinPartialLaunchFailure)
	t.Run("stop_terminate_failure_returns_bounded_closes_job_and_kills_tree", testWinStopTerminateFailure)
}

func winWaitUntilCanceled(cancelPath string, maxWait time.Duration) {
	deadline := time.Now().Add(maxWait)
	for time.Now().Before(deadline) {
		if cancelPath != "" {
			if _, err := os.Stat(cancelPath); err == nil {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func runWindowsBrowserGroupHelper(mode string) {
	cancelPath := os.Getenv(winGroupCancelFileEnv)
	switch mode {
	case "sleep":
		fmt.Println(os.Getpid())
		winWaitUntilCanceled(cancelPath, winHelperMaxLifetime)
	case "write-marker-and-sleep":
		p := os.Getenv(winGroupMarkerPathEnv)
		if p == "" {
			fmt.Fprintln(os.Stderr, "missing marker path")
			os.Exit(25)
		}
		if err := os.WriteFile(p, []byte("ran\n"), 0o600); err != nil {
			fmt.Fprintf(os.Stderr, "write marker %s: %v\n", p, err)
			os.Exit(25)
		}
		winWaitUntilCanceled(cancelPath, winHelperMaxLifetime)
	case "spawn-descendant":
		runWinSpawnDescendantHelper(cancelPath)
	case "parent-abrupt":
		pidFile := os.Getenv(winGroupPIDFileEnv)
		child := winSelfHelperCmd("spawn-descendant", cancelPath, winGroupPIDFileEnv+"="+pidFile)
		b, err := startBrowserGroup(child)
		if err != nil {
			fmt.Printf("ERR start: %v\n", err)
			os.Exit(31)
		}
		childPID, descPID, err := waitWinPIDPair(pidFile, 15*time.Second)
		if err != nil {
			_ = b.stop()
			fmt.Printf("ERR pidpair: %v\n", err)
			os.Exit(32)
		}
		fmt.Printf("READY %d %d\n", childPID, descPID)
		winWaitUntilCanceled(cancelPath, winHelperMaxLifetime)
		_ = b.stop()
		runtime.KeepAlive(b)
	case "parent-abrupt-during-launch":
		marker := os.Getenv(winGroupMarkerPathEnv)
		child := winSelfHelperCmd("write-marker-and-sleep", cancelPath, winGroupMarkerPathEnv+"="+marker)
		_, _ = startBrowserGroupWithHooks(child, browserGroupHooks{
			afterCreate: func(pid uint32) error {
				fmt.Printf("READY %d\n", pid)
				winWaitUntilCanceled(cancelPath, winHelperMaxLifetime)
				return errors.New("canceled before abrupt kill")
			},
		})
	}
}

func runWinSpawnDescendantHelper(cancelPath string) {
	desc := winSelfHelperCmd("sleep", cancelPath)
	out, err := desc.StdoutPipe()
	if err != nil {
		os.Exit(21)
	}
	if err := desc.Start(); err != nil {
		os.Exit(22)
	}
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		_ = desc.Process.Kill()
		_ = desc.Wait()
		os.Exit(23)
	}
	var descPID int
	if _, err := fmt.Sscan(strings.TrimSpace(line), &descPID); err != nil {
		_ = desc.Process.Kill()
		_ = desc.Wait()
		os.Exit(24)
	}
	if pidFile := os.Getenv(winGroupPIDFileEnv); pidFile != "" {
		tmp := pidFile + ".tmp"
		if err := os.WriteFile(tmp, []byte(fmt.Sprintf("%d %d\n", os.Getpid(), descPID)), 0o600); err != nil {
			_ = desc.Process.Kill()
			_ = desc.Wait()
			os.Exit(26)
		}
		if err := os.Rename(tmp, pidFile); err != nil {
			_ = desc.Process.Kill()
			_ = desc.Wait()
			os.Exit(27)
		}
	}
	if os.Getenv(winGroupExitAfterEnv) == "1" {
		return
	}
	winWaitUntilCanceled(cancelPath, winHelperMaxLifetime)
	_ = desc.Process.Kill()
	_ = desc.Wait()
}

func newWinHelperCancel(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	cancelPath := filepath.Join(dir, "cancel")
	t.Cleanup(func() {
		_ = os.WriteFile(cancelPath, []byte("stop\n"), 0o600)
		time.Sleep(150 * time.Millisecond)
	})
	return cancelPath
}

func winSelfHelperCmd(mode, cancelPath string, extra ...string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], "-test.run=^TestWindowsBrowserGroupLifetime$")
	env := make([]string, 0, len(os.Environ())+len(extra)+2)
	for _, kv := range os.Environ() {
		if strings.HasPrefix(strings.ToUpper(kv), "AII_WIN_BROWSER_GROUP_") {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, winGroupHelperEnv+"="+mode)
	if cancelPath != "" {
		env = append(env, winGroupCancelFileEnv+"="+cancelPath)
	}
	env = append(env, extra...)
	cmd.Env = env
	return cmd
}

func startWinBystander(t *testing.T) (uint32, windows.Handle) {
	t.Helper()
	cancelPath := newWinHelperCancel(t)
	cmd := winSelfHelperCmd("sleep", cancelPath)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("bystander pipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start bystander: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatalf("read bystander pid: %v", err)
	}
	var pid uint32
	if _, err := fmt.Sscan(strings.TrimSpace(line), &pid); err != nil {
		t.Fatalf("parse bystander pid %q: %v", line, err)
	}
	h := openWinProcessForWatch(t, pid)
	return pid, h
}

func openWinProcessForWatch(t *testing.T, pid uint32) windows.Handle {
	t.Helper()
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		t.Fatalf("open process %d: %v", pid, err)
	}
	t.Cleanup(func() {
		if winHandleAlive(h) {
			_ = windows.TerminateProcess(h, 1)
			_, _ = windows.WaitForSingleObject(h, 2000)
		}
		_ = windows.CloseHandle(h)
	})
	return h
}

func winHandleAlive(h windows.Handle) bool {
	event, err := windows.WaitForSingleObject(h, 0)
	if err != nil || event != uint32(windows.WAIT_TIMEOUT) {
		return false
	}
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == winStillActive
}

func winHandleGoneWithin(h windows.Handle, d time.Duration) bool {
	event, err := windows.WaitForSingleObject(h, uint32(d.Milliseconds()))
	return err == nil && event == uint32(windows.WAIT_OBJECT_0)
}

func waitWinPIDPair(path string, timeout time.Duration) (uint32, uint32, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(path)
		if err == nil {
			var a, b uint32
			if n, _ := fmt.Sscan(strings.TrimSpace(string(raw)), &a, &b); n == 2 && a > 0 && b > 0 {
				return a, b, nil
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	return 0, 0, fmt.Errorf("timed out waiting for pid pair in %s", path)
}

func waitWinMarker(path string, timeout time.Duration) ([]byte, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(path)
		if err == nil && len(raw) > 0 {
			return raw, nil
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("read marker %s: %w", path, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	return nil, fmt.Errorf("timed out waiting for marker %s", path)
}

func assertWinMarkerAbsent(t *testing.T, marker string) {
	t.Helper()
	_, statErr := os.Stat(marker)
	if statErr == nil {
		t.Errorf("child executed before ResumeThread (marker %s was created)", marker)
	} else if !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("harness I/O error checking marker %s: %v", marker, statErr)
	}
}

func testWinNormalCleanup(t *testing.T) {
	bystanderPID, bystanderH := startWinBystander(t)
	cancelPath := newWinHelperCancel(t)
	pidFile := filepath.Join(t.TempDir(), "pids.txt")
	cmd := winSelfHelperCmd("spawn-descendant", cancelPath, winGroupPIDFileEnv+"="+pidFile)
	b, err := startBrowserGroup(cmd)
	if err != nil {
		t.Fatalf("startBrowserGroup: %v", err)
	}
	childPID, descPID, err := waitWinPIDPair(pidFile, 15*time.Second)
	if err != nil {
		_ = b.stop()
		t.Fatal(err)
	}
	childH := openWinProcessForWatch(t, childPID)
	descH := openWinProcessForWatch(t, descPID)
	if !winHandleAlive(childH) || !winHandleAlive(descH) || !winHandleAlive(bystanderH) {
		_ = b.stop()
		t.Fatalf("precondition failed: child=%v desc=%v bystander=%v", winHandleAlive(childH), winHandleAlive(descH), winHandleAlive(bystanderH))
	}
	if err := b.stop(); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if !winHandleGoneWithin(childH, 5*time.Second) {
		t.Errorf("browser child %d survived cleanup", childPID)
	}
	if !winHandleGoneWithin(descH, 5*time.Second) {
		t.Errorf("browser descendant %d survived cleanup", descPID)
	}
	if !winHandleAlive(bystanderH) {
		t.Errorf("separately started bystander %d was killed by browser cleanup", bystanderPID)
	}
}

func testWinFirstExitThenStop(t *testing.T) {
	cancelPath := newWinHelperCancel(t)
	pidFile := filepath.Join(t.TempDir(), "pids.txt")
	cmd := winSelfHelperCmd("spawn-descendant", cancelPath, winGroupPIDFileEnv+"="+pidFile, winGroupExitAfterEnv+"=1")
	b, err := startBrowserGroup(cmd)
	if err != nil {
		t.Fatalf("startBrowserGroup: %v", err)
	}
	_, descPID, err := waitWinPIDPair(pidFile, 15*time.Second)
	if err != nil {
		_ = b.stop()
		t.Fatal(err)
	}
	descH := openWinProcessForWatch(t, descPID)
	select {
	case <-b.exited:
	case <-time.After(10 * time.Second):
		_ = b.stop()
		t.Fatal("first process did not exit")
	}
	if !winHandleAlive(descH) {
		_ = b.stop()
		t.Fatalf("descendant %d exited unexpectedly before stop", descPID)
	}
	if !b.running() {
		t.Errorf("browser whose first process exited while descendant %d still runs was reported not running", descPID)
	}
	if err := b.stop(); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if !winHandleGoneWithin(descH, 5*time.Second) {
		t.Errorf("descendant %d survived stop after first process exited", descPID)
	}
	if b.running() {
		t.Errorf("browser group still reports running after stop")
	}
}

func testWinAbruptParentExit(t *testing.T) {
	bystanderPID, bystanderH := startWinBystander(t)
	cancelPath := newWinHelperCancel(t)
	pidFile := filepath.Join(t.TempDir(), "pids.txt")
	parent := winSelfHelperCmd("parent-abrupt", cancelPath, winGroupPIDFileEnv+"="+pidFile)
	out, err := parent.StdoutPipe()
	if err != nil {
		t.Fatalf("parent pipe: %v", err)
	}
	if err := parent.Start(); err != nil {
		t.Fatalf("start parent helper: %v", err)
	}
	t.Cleanup(func() {
		_ = parent.Process.Kill()
		_ = parent.Wait()
	})

	lineCh := make(chan string, 1)
	go func() {
		s, _ := bufio.NewReader(out).ReadString('\n')
		lineCh <- strings.TrimSpace(s)
	}()
	var line string
	select {
	case line = <-lineCh:
	case <-time.After(20 * time.Second):
		t.Fatal("timed out waiting for parent helper READY")
	}
	var tag string
	var childPID, descPID uint32
	if n, _ := fmt.Sscan(line, &tag, &childPID, &descPID); n != 3 || tag != "READY" {
		t.Fatalf("unexpected parent helper output: %q", line)
	}
	childH := openWinProcessForWatch(t, childPID)
	descH := openWinProcessForWatch(t, descPID)
	if !winHandleAlive(childH) || !winHandleAlive(descH) || !winHandleAlive(bystanderH) {
		t.Fatalf("precondition failed: child=%v desc=%v bystander=%v", winHandleAlive(childH), winHandleAlive(descH), winHandleAlive(bystanderH))
	}

	if err := parent.Process.Kill(); err != nil {
		t.Fatalf("kill parent helper: %v", err)
	}
	_ = parent.Wait()

	if !winHandleGoneWithin(childH, 5*time.Second) {
		t.Errorf("child %d outlived abruptly terminated test parent", childPID)
	}
	if !winHandleGoneWithin(descH, 5*time.Second) {
		t.Errorf("descendant %d outlived abruptly terminated test parent", descPID)
	}
	if !winHandleAlive(bystanderH) {
		t.Errorf("separately started bystander %d died on abrupt parent exit", bystanderPID)
	}
}

func testWinAbruptParentDuringLaunch(t *testing.T) {
	bystanderPID, bystanderH := startWinBystander(t)
	cancelPath := newWinHelperCancel(t)
	marker := filepath.Join(t.TempDir(), "ran.marker")
	parent := winSelfHelperCmd("parent-abrupt-during-launch", cancelPath, winGroupMarkerPathEnv+"="+marker)
	out, err := parent.StdoutPipe()
	if err != nil {
		t.Fatalf("parent pipe: %v", err)
	}
	if err := parent.Start(); err != nil {
		t.Fatalf("start parent helper: %v", err)
	}
	t.Cleanup(func() {
		_ = parent.Process.Kill()
		_ = parent.Wait()
	})

	lineCh := make(chan string, 1)
	go func() {
		s, _ := bufio.NewReader(out).ReadString('\n')
		lineCh <- strings.TrimSpace(s)
	}()
	var line string
	select {
	case line = <-lineCh:
	case <-time.After(20 * time.Second):
		t.Fatal("timed out waiting for parent-during-launch READY")
	}
	var tag string
	var childPID uint32
	if n, _ := fmt.Sscan(line, &tag, &childPID); n != 2 || tag != "READY" || childPID == 0 {
		t.Fatalf("unexpected parent-during-launch output: %q", line)
	}
	childH := openWinProcessForWatch(t, childPID)
	time.Sleep(500 * time.Millisecond)
	if !winHandleAlive(childH) || !winHandleAlive(bystanderH) {
		t.Fatalf("precondition failed before abrupt launch kill: child=%v bystander=%v", winHandleAlive(childH), winHandleAlive(bystanderH))
	}

	if err := parent.Process.Kill(); err != nil {
		t.Fatalf("kill launching parent: %v", err)
	}
	_ = parent.Wait()

	if !winHandleGoneWithin(childH, 5*time.Second) {
		t.Errorf("suspended child %d survived abrupt parent death during launch", childPID)
	}
	assertWinMarkerAbsent(t, marker)
	if !winHandleAlive(bystanderH) {
		t.Errorf("separately started bystander %d died on abrupt parent exit during launch", bystanderPID)
	}
}

func testWinPartialLaunchFailure(t *testing.T) {
	bystanderPID, bystanderH := startWinBystander(t)
	sentinel := errors.New("injected partial launch failure")

	t.Run("normal_launch_writes_marker", func(t *testing.T) {
		cancelPath := newWinHelperCancel(t)
		marker := filepath.Join(t.TempDir(), "ran.marker")
		cmd := winSelfHelperCmd("write-marker-and-sleep", cancelPath, winGroupMarkerPathEnv+"="+marker)
		b, err := startBrowserGroup(cmd)
		if err != nil {
			t.Fatalf("startBrowserGroup: %v", err)
		}
		defer func() {
			if err := b.stop(); err != nil {
				t.Errorf("stop: %v", err)
			}
		}()
		raw, err := waitWinMarker(marker, 10*time.Second)
		if err != nil {
			t.Fatalf("positive marker control failed: %v", err)
		}
		if string(raw) != "ran\n" {
			t.Fatalf("unexpected marker contents %q", raw)
		}
	})

	cases := []struct {
		name  string
		hooks func(capture func(uint32)) browserGroupHooks
	}{
		{
			name: "after_create",
			hooks: func(capture func(uint32)) browserGroupHooks {
				return browserGroupHooks{
					afterCreate: func(pid uint32) error {
						capture(pid)
						time.Sleep(500 * time.Millisecond)
						return sentinel
					},
				}
			},
		},
		{
			name: "before_resume",
			hooks: func(capture func(uint32)) browserGroupHooks {
				return browserGroupHooks{
					beforeResume: func(pid uint32) error {
						capture(pid)
						time.Sleep(500 * time.Millisecond)
						return sentinel
					},
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cancelPath := newWinHelperCancel(t)
			marker := filepath.Join(t.TempDir(), "ran.marker")
			cmd := winSelfHelperCmd("write-marker-and-sleep", cancelPath, winGroupMarkerPathEnv+"="+marker)
			var childPID uint32
			var childH windows.Handle
			capture := func(pid uint32) {
				childPID = pid
				h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE|windows.PROCESS_TERMINATE, false, pid)
				if err == nil {
					childH = h
				}
			}
			b, err := startBrowserGroupWithHooks(cmd, tc.hooks(capture))
			if childH != 0 {
				t.Cleanup(func() {
					if winHandleAlive(childH) {
						_ = windows.TerminateProcess(childH, 1)
						_, _ = windows.WaitForSingleObject(childH, 2000)
					}
					_ = windows.CloseHandle(childH)
				})
			}
			if !errors.Is(err, sentinel) {
				if b != nil {
					_ = b.stop()
				}
				t.Fatalf("expected injected error %v, got b=%v err=%v", sentinel, b, err)
			}
			if childPID == 0 || childH == 0 {
				t.Fatalf("partial launch hook did not observe a created process (pid=%d handle=%v)", childPID, childH)
			}
			if !winHandleGoneWithin(childH, 5*time.Second) {
				t.Errorf("partially launched child %d stayed alive after launch failure", childPID)
			}
			assertWinMarkerAbsent(t, marker)
			if !winHandleAlive(bystanderH) {
				t.Errorf("separately started bystander %d died on partial launch failure", bystanderPID)
			}
		})
	}
}

func testWinStopTerminateFailure(t *testing.T) {
	bystanderPID, bystanderH := startWinBystander(t)
	cancelPath := newWinHelperCancel(t)
	pidFile := filepath.Join(t.TempDir(), "pids.txt")
	sentinelTerm := errors.New("injected TerminateJobObject failure")

	cmd := winSelfHelperCmd("spawn-descendant", cancelPath, winGroupPIDFileEnv+"="+pidFile)
	b, err := startBrowserGroupWithHooks(cmd, browserGroupHooks{
		terminateJob: func(windows.Handle) error { return sentinelTerm },
		stopTimeout:  3 * time.Second,
	})
	if err != nil {
		t.Fatalf("startBrowserGroupWithHooks: %v", err)
	}
	childPID, descPID, err := waitWinPIDPair(pidFile, 15*time.Second)
	if err != nil {
		_ = b.stop()
		t.Fatal(err)
	}
	childH := openWinProcessForWatch(t, childPID)
	descH := openWinProcessForWatch(t, descPID)
	if !winHandleAlive(childH) || !winHandleAlive(descH) || !winHandleAlive(bystanderH) {
		_ = b.stop()
		t.Fatalf("precondition failed before stop terminate failure: child=%v desc=%v bystander=%v", winHandleAlive(childH), winHandleAlive(descH), winHandleAlive(bystanderH))
	}

	t0 := time.Now()
	stopErr := b.stop()
	elapsed := time.Since(t0)
	if !errors.Is(stopErr, sentinelTerm) {
		t.Errorf("stop() did not report injected TerminateJobObject failure: got %v", stopErr)
	}
	if elapsed > 4*time.Second {
		t.Errorf("stop() exceeded single stop bound (took %s, bound 3s)", elapsed)
	}
	if !winHandleGoneWithin(childH, 5*time.Second) {
		t.Errorf("child %d stayed alive after TerminateJobObject failure (job handle not closed)", childPID)
	}
	if !winHandleGoneWithin(descH, 5*time.Second) {
		t.Errorf("descendant %d stayed alive after TerminateJobObject failure (job handle not closed)", descPID)
	}
	if b.running() {
		t.Errorf("browser group still reports running after failed-terminate stop")
	}
	if !winHandleAlive(bystanderH) {
		t.Errorf("separately started bystander %d died during failed-terminate stop", bystanderPID)
	}
}
