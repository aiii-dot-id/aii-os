//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const stopWaitTimeout = 10 * time.Second

type StopProcessError struct {
	PID  uint32
	Path string
	Err  error
}

func (e *StopProcessError) Error() string {
	return fmt.Sprintf("could not stop %s (pid %d): %v", e.Path, e.PID, e.Err)
}

func (e *StopProcessError) Unwrap() error { return e.Err }

type processOps interface {
	listPIDs() ([]uint32, error)
	queryPath(pid uint32) (path string, ok bool)
	terminateAndWait(pid uint32, installDir string, wait time.Duration) error
}

func ownsPath(exePath, installDir string) bool {
	if exePath == "" || installDir == "" {
		return false
	}
	dir := strings.ToLower(filepath.Clean(installDir))
	p := strings.ToLower(filepath.Clean(exePath))
	if !strings.HasSuffix(dir, string(filepath.Separator)) {
		dir += string(filepath.Separator)
	}
	return strings.HasPrefix(p, dir)
}

func stopOurProcesses(installDir string) error {
	return stopOwnedProcesses(installDir, uint32(os.Getpid()), winProcessOps{}, stopWaitTimeout)
}

func stopOwnedProcesses(installDir string, self uint32, ops processOps, wait time.Duration) error {
	if strings.TrimSpace(installDir) == "" {
		return errors.New("install directory is empty")
	}
	pids, err := ops.listPIDs()
	if err != nil {
		return fmt.Errorf("enumerate running processes: %w", err)
	}
	seen := make(map[uint32]struct{}, len(pids))
	var failures []error
	for _, pid := range pids {
		if pid == 0 || pid == self {
			continue
		}
		if _, dup := seen[pid]; dup {
			continue
		}
		seen[pid] = struct{}{}
		path, ok := ops.queryPath(pid)
		if !ok || !ownsPath(path, installDir) {

			continue
		}
		if err := ops.terminateAndWait(pid, installDir, wait); err != nil {
			failures = append(failures, &StopProcessError{PID: pid, Path: path, Err: err})
		}
	}
	return errors.Join(failures...)
}

type winProcessOps struct{}

func (winProcessOps) listPIDs() ([]uint32, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, fmt.Errorf("create process snapshot: %w", err)
	}
	defer windows.CloseHandle(snap)

	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	if err := windows.Process32First(snap, &e); err != nil {
		if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
			return nil, nil
		}
		return nil, fmt.Errorf("read process list: %w", err)
	}
	var pids []uint32
	for {
		pids = append(pids, e.ProcessID)
		if err := windows.Process32Next(snap, &e); err != nil {
			if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
				return pids, nil
			}
			return nil, fmt.Errorf("read process list: %w", err)
		}
	}
}

func (winProcessOps) queryPath(pid uint32) (string, bool) {
	return processPath(pid)
}

func (w winProcessOps) terminateAndWait(pid uint32, installDir string, wait time.Duration) error {
	access := uint32(windows.PROCESS_QUERY_LIMITED_INFORMATION | windows.PROCESS_TERMINATE | windows.SYNCHRONIZE)
	h, err := windows.OpenProcess(access, false, pid)
	if err != nil {
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {

			if _, stillThere := w.queryPath(pid); !stillThere {
				return nil
			}
		}
		return fmt.Errorf("open process: %w", err)
	}
	defer windows.CloseHandle(h)

	curPath, ok := imagePathOfHandle(h)
	if !ok {
		if ev, werr := windows.WaitForSingleObject(h, 0); werr == nil && ev == windows.WAIT_OBJECT_0 {
			return nil
		}
		return errors.New("re-verify process image path failed")
	}
	if !ownsPath(curPath, installDir) {
		return nil
	}

	if err := windows.TerminateProcess(h, 0); err != nil {
		if ev, werr := windows.WaitForSingleObject(h, 0); werr == nil && ev == windows.WAIT_OBJECT_0 {
			return nil
		}
		return fmt.Errorf("terminate: %w", err)
	}

	waitMs := uint32(wait / time.Millisecond)
	if waitMs == 0 {
		waitMs = 1
	}
	ev, err := windows.WaitForSingleObject(h, waitMs)
	if err != nil {
		return fmt.Errorf("wait for exit: %w", err)
	}
	if ev != windows.WAIT_OBJECT_0 {
		return fmt.Errorf("did not exit within %s (wait state %#x)", wait, ev)
	}
	return nil
}

func processPath(pid uint32) (string, bool) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", false
	}
	defer windows.CloseHandle(h)
	return imagePathOfHandle(h)
}

func imagePathOfHandle(h windows.Handle) (string, bool) {
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		return "", false
	}
	return windows.UTF16ToString(buf[:n]), true
}
