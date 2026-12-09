//go:build windows

package main

import (
	"bytes"
	"fmt"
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

const (
	wallProbeSelfJobHelperEnv = "AII_WALLPROBE_SELFJOB_HELPER"
	wallProbeSelfJobDepthEnv  = "AII_WALLPROBE_SELFJOB_DEPTH"
)

func querySelfJobInfoPinned[T any](job windows.Handle, class uint32) (T, error) {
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
func callSelfJobAtDepth(depth int) string {
	var pad [64]byte
	pad[0] = byte(depth)
	if depth <= 0 {
		if pad[0] == 0xff {
			return ""
		}
		return selfJob()
	}
	return callSelfJobAtDepth(depth - 1)
}

func TestHelperWallProbeSelfJob(t *testing.T) {
	if os.Getenv(wallProbeSelfJobHelperEnv) != "1" {
		return
	}
	depth := 0
	_, _ = fmt.Sscanf(os.Getenv(wallProbeSelfJobDepthEnv), "%d", &depth)

	resCh := make(chan string, 1)
	go func() { resCh <- callSelfJobAtDepth(depth) }()
	res := <-resCh
	fmt.Println("self-job=" + res)
	if res != "ok" {
		os.Exit(2)
	}
	info, err := querySelfJobInfoPinned[windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION](selfJobHandle, windows.JobObjectExtendedLimitInformation)
	if err != nil {
		fmt.Println("query-err=" + err.Error())
		os.Exit(3)
	}
	hasKillOnClose := info.BasicLimitInformation.LimitFlags&windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE != 0
	fmt.Printf("limit-flags=%#x\n", info.BasicLimitInformation.LimitFlags)
	fmt.Printf("limit-kill-on-close=%t\n", hasKillOnClose)
	if !hasKillOnClose {
		os.Exit(4)
	}
	fmt.Println("armed")
	_ = windows.CloseHandle(selfJobHandle)

	fmt.Println("survived")
	os.Exit(5)
}

func TestWallProbeSelfJobLimitTakesEffect(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, depth := range []int{0, 16, 32, 48, 64} {
		t.Run(fmt.Sprintf("depth_%d", depth), func(t *testing.T) {
			cmd := exec.Command(exe, "-test.run=^TestHelperWallProbeSelfJob$", "-test.count=1")
			cmd.Env = append(os.Environ(),
				wallProbeSelfJobHelperEnv+"=1",
				fmt.Sprintf("%s=%d", wallProbeSelfJobDepthEnv, depth),
			)
			var outBuf bytes.Buffer
			cmd.Stdout = &outBuf
			cmd.Stderr = &outBuf
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			waitDone := make(chan struct{})
			var waitErr error
			go func() {
				waitErr = cmd.Wait()
				close(waitDone)
			}()
			t.Cleanup(func() {
				select {
				case <-waitDone:
					return
				case <-time.After(5 * time.Second):
				}
				_ = cmd.Process.Kill()
				select {
				case <-waitDone:
				case <-time.After(2 * time.Second):
				}
			})

			select {
			case <-waitDone:
			case <-time.After(10 * time.Second):
				t.Fatalf("depth %d: wallprobe selfJob child did not exit", depth)
			}
			out := outBuf.String()
			for _, want := range []string{"self-job=ok", "limit-kill-on-close=true", "armed"} {
				if !strings.Contains(out, want) {
					t.Fatalf("depth %d: missing %q in child output (waitErr=%v):\n%s", depth, want, waitErr, out)
				}
			}
			if strings.Contains(out, "survived") {
				t.Fatalf("depth %d: child survived closing selfJobHandle:\n%s", depth, out)
			}
			if strings.Contains(out, "\nPASS\n") || strings.HasPrefix(out, "PASS\n") {
				t.Fatalf("depth %d: child reached normal test PASS instead of terminating on CloseHandle:\n%s", depth, out)
			}
			if code := cmd.ProcessState.ExitCode(); code == 2 || code == 3 || code == 4 || code == 5 {
				t.Fatalf("depth %d: child exited with failure code %d (waitErr=%v):\n%s", depth, code, waitErr, out)
			}
		})
	}
}
