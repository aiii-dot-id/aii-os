//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestOnlyProcessesInsideTheInstallDirectoryAreOurs(t *testing.T) {
	const install = `C:\Users\j\AppData\Local\AII OS`

	for _, c := range []struct {
		name string
		exe  string
		want bool
	}{
		{"our binary", `C:\Users\j\AppData\Local\AII OS\aii.exe`, true},
		{"our launcher", `C:\Users\j\AppData\Local\AII OS\AII OS.exe`, true},
		{"nested under us", `C:\Users\j\AppData\Local\AII OS\bin\aii.exe`, true},
		{"case differs, same place", `c:\users\j\appdata\local\aii os\aii.exe`, true},

		// The ones the image-name kill destroyed.
		{"someone else's program with our name", `C:\Tools\aii.exe`, false},
		{"another install of ours", `D:\Portable\AII OS\aii.exe`, false},
		// A prefix match without a separator would claim this.
		{"a sibling whose name starts the same", `C:\Users\j\AppData\Local\AII OS Extras\aii.exe`, false},
		{"a different user's install", `C:\Users\k\AppData\Local\AII OS\aii.exe`, false},
		{"empty path", "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := ownsPath(c.exe, install); got != c.want {
				t.Fatalf("ownsPath(%q) = %v, want %v — the installer must stop only what it is replacing", c.exe, got, c.want)
			}
		})
	}

	// No install directory means nothing is ours, rather than everything.
	if ownsPath(`C:\anything\aii.exe`, "") {
		t.Fatal("an empty install directory must claim nothing")
	}
}

// TestSetupStopHelperChild is a helper subprocess re-execed from copies of the
// test binary placed inside temp install and sibling directories so native
// Windows tests can prove stopOurProcesses terminates and waits for owned
// processes without touching sibling installs.
func TestSetupStopHelperChild(t *testing.T) {
	ready := os.Getenv("AII_SETUP_TEST_CHILD_READY")
	if ready == "" {
		return
	}
	if err := os.WriteFile(ready, []byte(fmt.Sprintf("%d", os.Getpid())), 0o644); err != nil {
		t.Fatal(err)
	}
	time.Sleep(60 * time.Second)
}

func TestStopOurProcessesTerminatesAndWaitsForOwnedChildOnly(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	selfBytes, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	ownedDir := filepath.Join(root, "AII OS")
	siblingDir := filepath.Join(root, "AII OS Extras")
	for _, d := range []string{ownedDir, siblingDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	startChild := func(dir, name string) (*exec.Cmd, string) {
		t.Helper()
		exe := filepath.Join(dir, name)
		if err := os.WriteFile(exe, selfBytes, 0o755); err != nil {
			t.Fatal(err)
		}
		ready := filepath.Join(dir, "ready.pid")
		cmd := exec.Command(exe, "-test.run=^TestSetupStopHelperChild$")
		cmd.Env = append(os.Environ(), "AII_SETUP_TEST_CHILD_READY="+ready)
		if err := cmd.Start(); err != nil {
			t.Fatalf("start child %s: %v", exe, err)
		}
		t.Cleanup(func() {
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
				_, _ = cmd.Process.Wait()
			}
		})
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(ready); err == nil {
				return cmd, exe
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("child %s never wrote ready file", exe)
		return nil, ""
	}

	ownedCmd, ownedExe := startChild(ownedDir, "aii.exe")
	siblingCmd, _ := startChild(siblingDir, "aii.exe")

	if err := stopOurProcesses(ownedDir); err != nil {
		t.Fatalf("stopOurProcesses(%q) returned unexpected error: %v", ownedDir, err)
	}

	// Because stopOurProcesses must wait for the owned child to exit before
	// returning, replacing its image file must succeed immediately without a
	// sleep/retry loop.
	if err := os.WriteFile(ownedExe, []byte("replaced-immediately"), 0o755); err != nil {
		t.Fatalf("owned executable %s was still locked after stopOurProcesses returned: %v", ownedExe, err)
	}
	_, _ = ownedCmd.Process.Wait()

	// The sibling directory ("AII OS Extras") must NOT have been stopped.
	siblingDone := make(chan error, 1)
	go func() { siblingDone <- siblingCmd.Wait() }()
	select {
	case err := <-siblingDone:
		t.Fatalf("stopOurProcesses stopped sibling process outside %q (wait err=%v)", ownedDir, err)
	case <-time.After(200 * time.Millisecond):
		// Still running as required; kill in cleanup.
		_ = siblingCmd.Process.Kill()
		<-siblingDone
	}
}

type fakeProcessOps struct {
	pids       []uint32
	listErr    error
	paths      map[uint32]string
	termErr    map[uint32]error
	terminated []uint32
}

func (f *fakeProcessOps) listPIDs() ([]uint32, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.pids, nil
}

func (f *fakeProcessOps) queryPath(pid uint32) (string, bool) {
	p, ok := f.paths[pid]
	return p, ok
}

func (f *fakeProcessOps) terminateAndWait(pid uint32, _ string, _ time.Duration) error {
	f.terminated = append(f.terminated, pid)
	return f.termErr[pid]
}

// Partial-replace stop handling:
//   - process enumeration failure is returned (never dropped),
//   - unestablished/uninspectable PIDs and foreign/sibling PIDs are never
//     terminated and never fail installation,
//   - positively identified owned processes that fail terminate or wait are
//     recorded as *StopProcessError naming path, pid, and cause.
func TestStopOwnedProcessesPreservesErrorsAndPathScoping(t *testing.T) {
	const installDir = `C:\Users\j\AppData\Local\Programs\AII OS`

	t.Run("enumeration error fails closed", func(t *testing.T) {
		wantErr := errors.New("snapshot denied")
		ops := &fakeProcessOps{listErr: wantErr}
		err := stopOwnedProcesses(installDir, 100, ops, time.Second)
		if !errors.Is(err, wantErr) {
			t.Fatalf("expected enumeration error %v, got %v", wantErr, err)
		}
		if len(ops.terminated) != 0 {
			t.Fatalf("terminated %v on enumeration failure", ops.terminated)
		}
	})

	t.Run("unestablished and foreign processes are skipped without error", func(t *testing.T) {
		ops := &fakeProcessOps{
			pids: []uint32{0, 100, 200, 201, 202, 203},
			paths: map[uint32]string{
				100: installDir + `\aii-setup.exe`,                             // self
				200: `C:\Tools\aii.exe`,                                        // foreign
				201: `C:\Users\j\AppData\Local\Programs\AII OS Extras\aii.exe`, // sibling prefix
				// 202 absent -> unestablished (cannot open/query)
				203: installDir + `\aii.exe`, // owned
			},
		}
		if err := stopOwnedProcesses(installDir, 100, ops, time.Second); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !slices.Equal(ops.terminated, []uint32{203}) {
			t.Fatalf("terminated = %v, want [203] alone", ops.terminated)
		}
	})

	t.Run("unstopped positively identified owned processes are recorded", func(t *testing.T) {
		termDenied := errors.New("access denied")
		waitTimeout := errors.New("did not exit within 1s")
		ops := &fakeProcessOps{
			pids: []uint32{301, 302, 303, 304},
			paths: map[uint32]string{
				301: installDir + `\aii.exe`,
				302: installDir + `\AII OS.exe`,
				303: installDir + `\worker.exe`,
				// 304 unestablished -> ignored
			},
			termErr: map[uint32]error{
				301: termDenied,
				303: waitTimeout,
			},
		}
		err := stopOwnedProcesses(installDir, 100, ops, time.Second)
		if err == nil {
			t.Fatal("expected error for unstopped owned processes")
		}
		if !slices.Equal(ops.terminated, []uint32{301, 302, 303}) {
			t.Fatalf("expected installer to attempt all owned pids [301 302 303], got %v", ops.terminated)
		}
		if !errors.Is(err, termDenied) || !errors.Is(err, waitTimeout) {
			t.Fatalf("error %v must preserve both underlying failures", err)
		}
		var stopErr *StopProcessError
		if !errors.As(err, &stopErr) {
			t.Fatalf("error %v must wrap *StopProcessError", err)
		}
		msg := err.Error()
		for _, want := range []string{`aii.exe`, `pid 301`, `worker.exe`, `pid 303`} {
			if !strings.Contains(msg, want) {
				t.Fatalf("error %q must contain %q", msg, want)
			}
		}
	})
}
