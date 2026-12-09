//go:build windows

package supervisor

import (
	"fmt"
	"os/exec"
	"runtime"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func queryJobInfoPinnedForTest[T any](job windows.Handle, class uint32) (T, error) {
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
func runAtJobStackDepth(depth int, fn func() error) error {
	var pad [64]byte
	pad[0] = byte(depth)
	if depth <= 0 {
		if pad[0] == 0xff {
			return nil
		}
		return fn()
	}
	return runAtJobStackDepth(depth-1, fn)
}

const expectedContainedJobUIRestrictions = windows.JOB_OBJECT_UILIMIT_DESKTOP |
	windows.JOB_OBJECT_UILIMIT_DISPLAYSETTINGS |
	windows.JOB_OBJECT_UILIMIT_EXITWINDOWS |
	windows.JOB_OBJECT_UILIMIT_GLOBALATOMS |
	windows.JOB_OBJECT_UILIMIT_HANDLES |
	windows.JOB_OBJECT_UILIMIT_READCLIPBOARD |
	windows.JOB_OBJECT_UILIMIT_SYSTEMPARAMETERS |
	windows.JOB_OBJECT_UILIMIT_WRITECLIPBOARD

func assertContainedJobLimits(t *testing.T, job windows.Handle, ceiling uint64) {
	t.Helper()
	info, err := queryJobInfoPinnedForTest[windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION](job, windows.JobObjectExtendedLimitInformation)
	if err != nil {
		t.Fatalf("ceiling %d: readback extended limits: %v", ceiling, err)
	}
	flags := info.BasicLimitInformation.LimitFlags
	for name, flag := range map[string]uint32{
		"JOB_OBJECT_LIMIT_DIE_ON_UNHANDLED_EXCEPTION": windows.JOB_OBJECT_LIMIT_DIE_ON_UNHANDLED_EXCEPTION,
		"JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE":          windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE,
	} {
		if flags&flag == 0 {
			t.Errorf("ceiling %d: the job's limits are %#x, without %s", ceiling, flags, name)
		}
	}
	if flags&windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK != 0 {
		t.Errorf("ceiling %d: the job's limits %#x unexpectedly grant JOB_OBJECT_LIMIT_BREAKAWAY_OK", ceiling, flags)
	}
	if memory := flags&windows.JOB_OBJECT_LIMIT_PROCESS_MEMORY != 0; memory != (ceiling > 0) || (memory && uint64(info.ProcessMemoryLimit) != ceiling) {
		t.Errorf("ceiling %d: the job's limits are %#x with a process memory limit of %d", ceiling, flags, info.ProcessMemoryLimit)
	}

	ui, err := queryJobInfoPinnedForTest[windows.JOBOBJECT_BASIC_UI_RESTRICTIONS](job, windows.JobObjectBasicUIRestrictions)
	if err != nil {
		t.Fatalf("ceiling %d: readback UI restrictions: %v", ceiling, err)
	}
	if ui.UIRestrictionsClass != expectedContainedJobUIRestrictions {
		t.Errorf("ceiling %d: UI restrictions are %#x, want %#x", ceiling, ui.UIRestrictionsClass, expectedContainedJobUIRestrictions)
	}
}

func TestTheJobOfANativeChildEndsItOnAnUnhandledException(t *testing.T) {
	for _, ceiling := range []uint64{0, 256 << 20} {
		job, _, err := newJobObject(ceiling)
		if err != nil {
			t.Fatal(err)
		}
		assertContainedJobLimits(t, job, ceiling)
		if cerr := windows.CloseHandle(job); cerr != nil {
			t.Fatal(cerr)
		}
	}
}

func TestNewJobObjectSurvivesStackGrowthAcrossDepths(t *testing.T) {
	const ceiling = uint64(256 << 20)
	for depth := 0; depth <= 64; depth++ {
		errCh := make(chan error, 1)
		go func(d int) {
			errCh <- runAtJobStackDepth(d, func() error {
				job, _, err := newJobObject(ceiling)
				if err != nil {
					return err
				}
				defer windows.CloseHandle(job)

				info, err := queryJobInfoPinnedForTest[windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION](job, windows.JobObjectExtendedLimitInformation)
				if err != nil {
					return fmt.Errorf("depth %d: readback extended limits: %w", d, err)
				}
				wantFlags := uint32(windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE |
					windows.JOB_OBJECT_LIMIT_DIE_ON_UNHANDLED_EXCEPTION |
					windows.JOB_OBJECT_LIMIT_PROCESS_MEMORY)
				if info.BasicLimitInformation.LimitFlags&wantFlags != wantFlags || uint64(info.ProcessMemoryLimit) != ceiling {
					return fmt.Errorf("depth %d: got flags=%#x memory=%d, want flags&%#x=%#x memory=%d",
						d, info.BasicLimitInformation.LimitFlags, info.ProcessMemoryLimit, wantFlags, wantFlags, ceiling)
				}
				ui, err := queryJobInfoPinnedForTest[windows.JOBOBJECT_BASIC_UI_RESTRICTIONS](job, windows.JobObjectBasicUIRestrictions)
				if err != nil {
					return fmt.Errorf("depth %d: readback UI restrictions: %w", d, err)
				}
				if ui.UIRestrictionsClass != expectedContainedJobUIRestrictions {
					return fmt.Errorf("depth %d: UI restrictions %#x, want %#x", d, ui.UIRestrictionsClass, expectedContainedJobUIRestrictions)
				}
				return nil
			})
		}(depth)
		if err := <-errCh; err != nil {
			t.Fatal(err)
		}
	}
}

func TestContainedJobAccountingDistinguishesLiveChildFromEmptyAndRetires(t *testing.T) {
	if _, err := queryJobActiveProcesses(windows.InvalidHandle); err == nil {
		t.Fatal("queryJobActiveProcesses(InvalidHandle) returned nil error, want refusal")
	}

	job, _, err := newJobObject(0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = windows.TerminateJobObject(job, 1)
		_ = windows.CloseHandle(job)
	})

	active, err := queryJobActiveProcesses(job)
	if err != nil {
		t.Fatalf("empty job queryJobActiveProcesses: %v", err)
	}
	if active != 0 {
		t.Fatalf("empty job active processes = %d, want 0", active)
	}
	pinnedEmpty, err := queryJobInfoPinnedForTest[jobBasicAccountingInfo](job, windows.JobObjectBasicAccountingInformation)
	if err != nil {
		t.Fatalf("empty job pinned readback: %v", err)
	}
	if pinnedEmpty.ActiveProcesses != 0 {
		t.Fatalf("empty job pinned active processes = %d, want 0", pinnedEmpty.ActiveProcesses)
	}

	cmd := exec.Command(fakechildBin)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		t.Fatal(err)
	}
	waitDone := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(waitDone)
	}()
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = windows.TerminateJobObject(job, 1)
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

	procH, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err != nil {
		t.Fatalf("open child process: %v", err)
	}
	assignErr := windows.AssignProcessToJobObject(job, procH)
	_ = windows.CloseHandle(procH)
	if assignErr != nil {
		t.Fatalf("assign child to job: %v", assignErr)
	}

	pinnedLive, err := queryJobInfoPinnedForTest[jobBasicAccountingInfo](job, windows.JobObjectBasicAccountingInformation)
	if err != nil {
		t.Fatalf("live job pinned readback: %v", err)
	}
	if pinnedLive.ActiveProcesses != 1 {
		t.Fatalf("live job pinned active processes = %d, want 1", pinnedLive.ActiveProcesses)
	}

	for depth := 0; depth <= 64; depth++ {
		errCh := make(chan error, 1)
		go func(d int) {
			errCh <- runAtJobStackDepth(d, func() error {
				got, err := queryJobActiveProcesses(job)
				if err != nil {
					return fmt.Errorf("depth %d: queryJobActiveProcesses: %w", d, err)
				}
				if got != 1 {
					return fmt.Errorf("depth %d: live job active processes = %d, want 1", d, got)
				}
				return nil
			})
		}(depth)
		if err := <-errCh; err != nil {
			t.Fatal(err)
		}
	}

	if err := terminateAndWaitJob(job); err != nil {
		t.Fatalf("terminateAndWaitJob: %v", err)
	}
	select {
	case <-waitDone:
	case <-time.After(5 * time.Second):
		t.Fatal("child process did not exit after terminateAndWaitJob")
	}

	activeAfter, err := queryJobActiveProcesses(job)
	if err != nil {
		t.Fatalf("post-termination queryJobActiveProcesses: %v", err)
	}
	if activeAfter != 0 {
		t.Fatalf("post-termination active processes = %d, want 0", activeAfter)
	}
}
