//go:build windows

package browsertest

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const procThreadAttributeJobList = 0x0002000d

type WindowsJobHooks struct {
	AfterCreate  func(pid uint32) error
	BeforeResume func(pid uint32) error
	TerminateJob func(job windows.Handle) error
	StopTimeout  time.Duration
}

type WindowsJob struct {
	exited   chan struct{}
	exitCode atomic.Int64
	hooks    WindowsJobHooks

	mu       sync.Mutex
	job      windows.Handle
	stopOnce sync.Once
	stopErr  error
}

type winJobAccounting struct {
	UserTime, KernelTime, PeriodUserTime, PeriodKernelTime           int64
	PageFaults, TotalProcesses, ActiveProcesses, TerminatedProcesses uint32
}

func StartWindowsJob(cmd *exec.Cmd) (*WindowsJob, error) {
	return StartWindowsJobWithHooks(cmd, WindowsJobHooks{})
}

func StartWindowsJobWithHooks(cmd *exec.Cmd, hooks WindowsJobHooks) (*WindowsJob, error) {
	if cmd.Err != nil {
		return nil, cmd.Err
	}
	appPath, err := resolveWinAppPath(cmd)
	if err != nil {
		return nil, err
	}
	app16, err := windows.UTF16PtrFromString(appPath)
	if err != nil {
		return nil, fmt.Errorf("browser executable path: %w", err)
	}
	argv := cmd.Args
	if len(argv) == 0 {
		argv = []string{appPath}
	}
	cmdline16, err := windows.UTF16PtrFromString(makeWinCommandLine(argv))
	if err != nil {
		return nil, fmt.Errorf("browser command line: %w", err)
	}
	var dir16 *uint16
	if cmd.Dir != "" {
		dir16, err = windows.UTF16PtrFromString(cmd.Dir)
		if err != nil {
			return nil, fmt.Errorf("browser working directory: %w", err)
		}
	}
	env := cmd.Env
	if env == nil {
		env = os.Environ()
	}
	envBlock := winEnvironmentBlock(env)

	job, err := newBrowserJobObject()
	if err != nil {
		return nil, err
	}
	jobOwned := true
	defer func() {
		if jobOwned {
			_ = windows.TerminateJobObject(job, 1)
			_ = windows.CloseHandle(job)
		}
	}()

	handles, closeHandles, err := prepareWinStdioHandles(cmd)
	if err != nil {
		return nil, err
	}
	defer closeHandles()

	al, err := windows.NewProcThreadAttributeList(2)
	if err != nil {
		return nil, fmt.Errorf("browser attribute list: %w", err)
	}
	defer al.Delete()
	if err := al.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&handles[0]), uintptr(len(handles))*unsafe.Sizeof(handles[0])); err != nil {
		return nil, fmt.Errorf("browser handle list attribute: %w", err)
	}
	jobList := []windows.Handle{job}
	if err := al.Update(procThreadAttributeJobList, unsafe.Pointer(&jobList[0]), uintptr(len(jobList))*unsafe.Sizeof(jobList[0])); err != nil {
		return nil, fmt.Errorf("browser job list attribute: %w", err)
	}

	si := windows.StartupInfoEx{ProcThreadAttributeList: al.List()}
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Flags = windows.STARTF_USESTDHANDLES
	si.StdInput, si.StdOutput, si.StdErr = handles[0], handles[1], handles[2]

	var pi windows.ProcessInformation
	flags := uint32(windows.CREATE_SUSPENDED | windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_NO_WINDOW | windows.CREATE_UNICODE_ENVIRONMENT)
	err = windows.CreateProcess(app16, cmdline16, nil, nil, true, flags, &envBlock[0], dir16, &si.StartupInfo, &pi)
	runtime.KeepAlive(handles)
	runtime.KeepAlive(jobList)
	runtime.KeepAlive(envBlock)
	if err != nil {
		return nil, fmt.Errorf("create browser process %q: %w", appPath, err)
	}

	abortLaunch := func(cause error) (*WindowsJob, error) {
		_ = windows.TerminateJobObject(job, 1)
		_ = windows.TerminateProcess(pi.Process, 1)
		_, _ = windows.WaitForSingleObject(pi.Process, 5000)
		_ = windows.CloseHandle(pi.Thread)
		_ = windows.CloseHandle(pi.Process)
		return nil, cause
	}

	if hooks.AfterCreate != nil {
		if err := hooks.AfterCreate(pi.ProcessId); err != nil {
			return abortLaunch(err)
		}
	}
	if hooks.BeforeResume != nil {
		if err := hooks.BeforeResume(pi.ProcessId); err != nil {
			return abortLaunch(err)
		}
	}

	if _, err := windows.ResumeThread(pi.Thread); err != nil {
		return abortLaunch(fmt.Errorf("resume browser process: %w", err))
	}
	_ = windows.CloseHandle(pi.Thread)
	jobOwned = false

	w := &WindowsJob{
		exited: make(chan struct{}),
		hooks:  hooks,
		job:    job,
	}
	w.exitCode.Store(-1)
	go func() {
		_, _ = windows.WaitForSingleObject(pi.Process, windows.INFINITE)
		var code uint32
		if err := windows.GetExitCodeProcess(pi.Process, &code); err == nil {
			w.exitCode.Store(int64(code))
		}
		_ = windows.CloseHandle(pi.Process)
		close(w.exited)
	}()
	return w, nil
}

func (w *WindowsJob) Exited() chan struct{} { return w.exited }

func (w *WindowsJob) ExitStatus() string {
	code := w.exitCode.Load()
	if code < 0 {
		return "unknown exit status"
	}
	return fmt.Sprintf("exit status %d", code)
}

func (w *WindowsJob) CheckRunning() (bool, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.job == 0 {
		return false, nil
	}
	active, err := queryWinJobActive(w.job)
	if err != nil {
		return false, err
	}
	return active > 0, nil
}

func (w *WindowsJob) Running() bool {
	alive, err := w.CheckRunning()
	return err != nil || alive
}

func (w *WindowsJob) Stop() error {
	w.stopOnce.Do(func() {
		timeout := w.hooks.StopTimeout
		if timeout <= 0 {
			timeout = 30 * time.Second
		}
		deadline := time.Now().Add(timeout)

		w.mu.Lock()
		job := w.job
		if job == 0 {
			w.mu.Unlock()
			return
		}
		termFn := w.hooks.TerminateJob
		if termFn == nil {
			termFn = func(h windows.Handle) error {
				return windows.TerminateJobObject(h, 1)
			}
		}
		termErr := termFn(job)
		var closeErr error
		if termErr != nil {
			closeErr = windows.CloseHandle(w.job)
			w.job = 0
		}
		w.mu.Unlock()

		waitErr := waitChanUntil(w.exited, deadline, "browser first process did not exit within stop bound")
		if termErr == nil {
			drainErr := w.drainJobUntil(deadline)
			w.mu.Lock()
			if w.job != 0 {
				closeErr = windows.CloseHandle(w.job)
				w.job = 0
			}
			w.mu.Unlock()
			waitErr = errors.Join(waitErr, drainErr)
		}
		w.stopErr = errors.Join(termErr, waitErr, closeErr)
	})
	return w.stopErr
}

func (w *WindowsJob) drainJobUntil(deadline time.Time) error {
	for {
		w.mu.Lock()
		job := w.job
		if job == 0 {
			w.mu.Unlock()
			return nil
		}
		active, err := queryWinJobActive(job)
		w.mu.Unlock()
		if err != nil {
			return fmt.Errorf("query browser job accounting: %w", err)
		}
		if active == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("browser job still has %d active processes after TerminateJobObject", active)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func resolveWinAppPath(cmd *exec.Cmd) (string, error) {
	if cmd.Path == "" {
		return "", errors.New("browser command has empty Path")
	}
	if filepath.IsAbs(cmd.Path) {
		return cmd.Path, nil
	}
	if strings.ContainsAny(cmd.Path, `/\`) {
		return filepath.Abs(cmd.Path)
	}
	return exec.LookPath(cmd.Path)
}

func prepareWinStdioHandles(cmd *exec.Cmd) ([]windows.Handle, func(), error) {
	cur := windows.CurrentProcess()
	var dups []windows.Handle
	closeAll := func() {
		for _, h := range dups {
			_ = windows.CloseHandle(h)
		}
	}
	dupFile := func(src any, flag int) (windows.Handle, error) {
		var f *os.File
		var closeSrc bool
		if src == nil {
			devNull, err := os.OpenFile(os.DevNull, flag, 0)
			if err != nil {
				return 0, fmt.Errorf("open %s for browser stdio: %w", os.DevNull, err)
			}
			f = devNull
			closeSrc = true
		} else {
			file, ok := src.(*os.File)
			if !ok {
				return 0, fmt.Errorf("browser stdio requires *os.File or nil, got %T", src)
			}
			f = file
		}
		var dup windows.Handle
		err := windows.DuplicateHandle(cur, windows.Handle(f.Fd()), cur, &dup, 0, true, windows.DUPLICATE_SAME_ACCESS)
		runtime.KeepAlive(f)
		if closeSrc {
			_ = f.Close()
		}
		if err != nil {
			return 0, fmt.Errorf("duplicate browser stdio handle: %w", err)
		}
		dups = append(dups, dup)
		return dup, nil
	}

	inH, err := dupFile(cmd.Stdin, os.O_RDONLY)
	if err != nil {
		closeAll()
		return nil, nil, err
	}
	outH, err := dupFile(cmd.Stdout, os.O_WRONLY)
	if err != nil {
		closeAll()
		return nil, nil, err
	}
	errH, err := dupFile(cmd.Stderr, os.O_WRONLY)
	if err != nil {
		closeAll()
		return nil, nil, err
	}
	return []windows.Handle{inH, outH, errH}, closeAll, nil
}

var _ io.Reader = (*os.File)(nil)

var (
	modKernel32BrowserJob         = windows.NewLazySystemDLL("kernel32.dll")
	procSetInformationJobObject   = modKernel32BrowserJob.NewProc("SetInformationJobObject")
	procQueryInformationJobObject = modKernel32BrowserJob.NewProc("QueryInformationJobObject")
)

func winBrowserJobCallErr(lastErr error) error {
	if lastErr == nil || lastErr == windows.Errno(0) {
		return syscall.EINVAL
	}
	return lastErr
}

func setWinJobInfo(job windows.Handle, class uint32, info unsafe.Pointer, size uint32) error {
	if err := procSetInformationJobObject.Find(); err != nil {
		return err
	}
	r1, _, lastErr := procSetInformationJobObject.Call(
		uintptr(job),
		uintptr(class),
		uintptr(info),
		uintptr(size),
	)
	if r1 == 0 {
		return winBrowserJobCallErr(lastErr)
	}
	return nil
}

func queryWinJobInfo(job windows.Handle, class uint32, info unsafe.Pointer, size uint32, retLen *uint32) error {
	if err := procQueryInformationJobObject.Find(); err != nil {
		return err
	}
	r1, _, lastErr := procQueryInformationJobObject.Call(
		uintptr(job),
		uintptr(class),
		uintptr(info),
		uintptr(size),
		uintptr(unsafe.Pointer(retLen)),
	)
	if r1 == 0 {
		return winBrowserJobCallErr(lastErr)
	}
	return nil
}

func newBrowserJobObject() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, fmt.Errorf("create browser job object: %w", err)
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{
			LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_DIE_ON_UNHANDLED_EXCEPTION,
		},
	}
	if err := setWinJobInfo(
		job,
		windows.JobObjectExtendedLimitInformation,
		unsafe.Pointer(&info),
		uint32(unsafe.Sizeof(info)),
	); err != nil {
		_ = windows.CloseHandle(job)
		return 0, fmt.Errorf("set browser job limits: %w", err)
	}
	return job, nil
}

func queryWinJobActive(job windows.Handle) (uint32, error) {
	var acct winJobAccounting
	if err := queryWinJobInfo(
		job,
		windows.JobObjectBasicAccountingInformation,
		unsafe.Pointer(&acct),
		uint32(unsafe.Sizeof(acct)),
		nil,
	); err != nil {
		return 0, err
	}
	return acct.ActiveProcesses, nil
}

func waitChanUntil(ch <-chan struct{}, deadline time.Time, msg string) error {
	rem := time.Until(deadline)
	if rem <= 0 {
		select {
		case <-ch:
			return nil
		default:
			return errors.New(msg)
		}
	}
	timer := time.NewTimer(rem)
	defer timer.Stop()
	select {
	case <-ch:
		return nil
	case <-timer.C:
		return errors.New(msg)
	}
}

func winEnvironmentBlock(env []string) []uint16 {
	sorted := append([]string{}, env...)
	sort.Slice(sorted, func(i, j int) bool {
		return strings.ToUpper(sorted[i]) < strings.ToUpper(sorted[j])
	})
	var block []uint16
	for _, kv := range sorted {
		if kv == "" {
			continue
		}
		u, err := windows.UTF16FromString(kv)
		if err != nil {
			continue
		}
		block = append(block, u...)
	}
	if len(block) == 0 {
		return []uint16{0, 0}
	}
	return append(block, 0)
}

func makeWinCommandLine(argv []string) string {
	parts := make([]string, len(argv))
	for i, a := range argv {
		parts[i] = syscall.EscapeArg(a)
	}
	return strings.Join(parts, " ")
}
