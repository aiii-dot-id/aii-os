//go:build windows

package browsertest

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const browserJobHelperEnv = "AII_BROWSERTEST_WIN_JOB_HELPER"

func TestHelperBrowserJobSleep(t *testing.T) {
	if os.Getenv(browserJobHelperEnv) != "1" {
		return
	}
	_, _ = fmt.Fprintln(os.Stdout, "ready")
	_, _ = io.ReadAll(os.Stdin)
}

func queryBrowserJobInfoPinnedForTest[T any](job windows.Handle, class uint32) (T, error) {
	var out T
	var retLen uint32
	var pinner runtime.Pinner
	pinner.Pin(&out)
	pinner.Pin(&retLen)
	defer pinner.Unpin()

	proc := windows.NewLazySystemDLL("kernel32.dll").NewProc("QueryInformationJobObject")
	if err := proc.Find(); err != nil {
		return out, err
	}
	wantLen := uint32(unsafe.Sizeof(out))
	r1, _, lastErr := proc.Call(
		uintptr(job),
		uintptr(class),
		uintptr(unsafe.Pointer(&out)),
		uintptr(wantLen),
		uintptr(unsafe.Pointer(&retLen)),
	)
	if r1 == 0 {
		if lastErr == nil || lastErr == windows.Errno(0) {
			return out, syscall.EINVAL
		}
		return out, lastErr
	}
	if retLen != wantLen {
		return out, fmt.Errorf("QueryInformationJobObject(class=%d) wrote %d bytes, want %d", class, retLen, wantLen)
	}
	return out, nil
}

//go:noinline
func runAtBrowserJobStackDepth(depth int, fn func() error) error {
	var pad [64]byte
	pad[0] = byte(depth)
	if depth <= 0 {
		if pad[0] == 0xff {
			return nil
		}
		return fn()
	}
	return runAtBrowserJobStackDepth(depth-1, fn)
}

func waitBrowserHelperReady(t *testing.T, r io.Reader) {
	t.Helper()
	readyCh := make(chan error, 1)
	go func() {
		sc := bufio.NewScanner(r)
		for sc.Scan() {
			if strings.TrimSpace(sc.Text()) == "ready" {
				readyCh <- nil
				return
			}
		}
		if err := sc.Err(); err != nil {
			readyCh <- err
			return
		}
		readyCh <- io.EOF
	}()
	select {
	case err := <-readyCh:
		if err != nil {
			t.Fatalf("browser job helper readiness: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for browser job helper")
	}
}

func TestBrowserJobObjectLimitsSurviveStackGrowth(t *testing.T) {
	if _, err := queryWinJobActive(windows.InvalidHandle); err == nil {
		t.Fatal("queryWinJobActive(InvalidHandle) returned nil error, want refusal")
	}

	const wantFlags = uint32(windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_DIE_ON_UNHANDLED_EXCEPTION)
	for depth := 0; depth <= 64; depth++ {
		errCh := make(chan error, 1)
		go func(d int) {
			errCh <- runAtBrowserJobStackDepth(d, func() error {
				job, err := newBrowserJobObject()
				if err != nil {
					return err
				}
				defer windows.CloseHandle(job)

				info, err := queryBrowserJobInfoPinnedForTest[windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION](job, windows.JobObjectExtendedLimitInformation)
				if err != nil {
					return fmt.Errorf("depth %d: readback extended limits: %w", d, err)
				}
				flags := info.BasicLimitInformation.LimitFlags
				if flags&wantFlags != wantFlags {
					return fmt.Errorf("depth %d: browser job limits %#x missing %#x", d, flags, wantFlags)
				}
				if flags&windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK != 0 {
					return fmt.Errorf("depth %d: browser job limits %#x unexpectedly grant breakaway", d, flags)
				}
				active, err := queryWinJobActive(job)
				if err != nil {
					return fmt.Errorf("depth %d: empty browser job queryWinJobActive: %w", d, err)
				}
				if active != 0 {
					return fmt.Errorf("depth %d: empty browser job active = %d, want 0", d, active)
				}
				return nil
			})
		}(depth)
		if err := <-errCh; err != nil {
			t.Fatal(err)
		}
	}
}

func TestBrowserJobAccountingDistinguishesLiveChildFromEmpty(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		_ = inR.Close()
		_ = inW.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = inW.Close()
		_ = outR.Close()
	})

	cmd := exec.Command(exe, "-test.run=^TestHelperBrowserJobSleep$", "-test.count=1")
	cmd.Env = append(os.Environ(), browserJobHelperEnv+"=1")
	cmd.Stdin = inR
	cmd.Stdout = outW
	cmd.Stderr = outW
	wj, err := StartWindowsJob(cmd)
	_ = inR.Close()
	_ = outW.Close()
	if err != nil {
		t.Fatalf("StartWindowsJob: %v", err)
	}
	t.Cleanup(func() { _ = wj.Stop() })

	waitBrowserHelperReady(t, outR)

	running, err := wj.CheckRunning()
	if err != nil {
		t.Fatalf("CheckRunning live child: %v", err)
	}
	if !running {
		t.Fatal("CheckRunning live child = false, want true")
	}

	wj.mu.Lock()
	job := wj.job
	wj.mu.Unlock()
	pinnedLive, err := queryBrowserJobInfoPinnedForTest[winJobAccounting](job, windows.JobObjectBasicAccountingInformation)
	if err != nil {
		t.Fatalf("live browser job pinned readback: %v", err)
	}
	if pinnedLive.ActiveProcesses < 1 {
		t.Fatalf("live browser job pinned ActiveProcesses = %d, want >= 1", pinnedLive.ActiveProcesses)
	}

	for depth := 0; depth <= 64; depth++ {
		errCh := make(chan error, 1)
		go func(d int) {
			errCh <- runAtBrowserJobStackDepth(d, func() error {
				got, err := queryWinJobActive(job)
				if err != nil {
					return fmt.Errorf("depth %d: queryWinJobActive: %w", d, err)
				}
				if got != pinnedLive.ActiveProcesses {
					return fmt.Errorf("depth %d: live browser job active = %d, want %d", d, got, pinnedLive.ActiveProcesses)
				}
				return nil
			})
		}(depth)
		if err := <-errCh; err != nil {
			t.Fatal(err)
		}
	}

	if err := wj.Stop(); err != nil {
		t.Fatalf("WindowsJob.Stop: %v", err)
	}
	select {
	case <-wj.Exited():
	case <-time.After(5 * time.Second):
		t.Fatal("browser job helper did not exit after Stop")
	}
	runningAfter, err := wj.CheckRunning()
	if err != nil {
		t.Fatalf("CheckRunning after Stop: %v", err)
	}
	if runningAfter {
		t.Fatal("CheckRunning after Stop = true, want false")
	}
}

func TestBrowserJobOpenHandleTransitionsLiveToZeroOnTerminate(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	openJob, err := newBrowserJobObject()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = windows.TerminateJobObject(openJob, 1)
		_ = windows.CloseHandle(openJob)
	})
	childCmd := exec.Command(exe, "-test.run=^TestHelperBrowserJobSleep$", "-test.count=1")
	childCmd.Env = append(os.Environ(), browserJobHelperEnv+"=1")
	childIn, err := childCmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	childOut, err := childCmd.StdoutPipe()
	if err != nil {
		_ = childIn.Close()
		t.Fatal(err)
	}
	if err := childCmd.Start(); err != nil {
		_ = childIn.Close()
		t.Fatal(err)
	}
	childWaitDone := make(chan struct{})
	go func() {
		_ = childCmd.Wait()
		close(childWaitDone)
	}()
	t.Cleanup(func() {
		_ = childIn.Close()
		_ = windows.TerminateJobObject(openJob, 1)
		select {
		case <-childWaitDone:
			return
		case <-time.After(5 * time.Second):
		}
		_ = childCmd.Process.Kill()
		select {
		case <-childWaitDone:
		case <-time.After(2 * time.Second):
		}
	})
	waitBrowserHelperReady(t, childOut)

	procH, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(childCmd.Process.Pid))
	if err != nil {
		t.Fatalf("open helper process: %v", err)
	}
	assignErr := windows.AssignProcessToJobObject(openJob, procH)
	_ = windows.CloseHandle(procH)
	if assignErr != nil {
		t.Fatalf("assign helper to openJob: %v", assignErr)
	}

	liveCount, err := queryWinJobActive(openJob)
	if err != nil || liveCount != 1 {
		t.Fatalf("openJob live queryWinJobActive = (%d, %v), want (1, nil)", liveCount, err)
	}
	if err := windows.TerminateJobObject(openJob, 1); err != nil {
		t.Fatalf("TerminateJobObject(openJob): %v", err)
	}
	select {
	case <-childWaitDone:
	case <-time.After(5 * time.Second):
		t.Fatal("helper did not exit after TerminateJobObject")
	}
	drainDeadline := time.Now().Add(5 * time.Second)
	for {
		afterCount, err := queryWinJobActive(openJob)
		if err != nil {
			t.Fatalf("openJob post-terminate queryWinJobActive: %v", err)
		}
		if afterCount == 0 {
			return
		}
		if time.Now().After(drainDeadline) {
			t.Fatalf("openJob post-terminate queryWinJobActive = %d, want 0", afterCount)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
