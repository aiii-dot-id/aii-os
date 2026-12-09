//go:build linux && !android

package tools

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"unsafe"
)

// The name of a process may hold spaces and parentheses, and stands
// before the fields this reads: a name written to look like a status
// line must not be read as one.
func TestAProcessStatusLineIsReadFromItsLastParenthesis(t *testing.T) {
	const rest = " 1 777 777 0 -1 4194304 0 0 0 0 0 0 0 0 20 0 1 0 123456 0 0"
	// The same line with PF_EXITING (4) in the flags of field 9: the
	// process has begun to exit and the kernel has not marked it Z yet.
	const exiting = " 1 777 777 0 -1 4194308 0 0 0 0 0 0 0 0 20 0 1 0 123456 0 0"
	for _, c := range []struct {
		name, line string
		pgid       int
		started    uint64
		live       bool
	}{
		{"a plain name", "42 (sleep) S" + rest, 777, 123456, true},
		{"a name that looks like the line", "42 (a) R 1 9 9 0) S" + rest, 777, 123456, true},
		{"exited and not yet reaped", "42 (sleep) Z" + rest, 0, 0, false},
		{"begun to exit, not yet a zombie", "42 (sleep) R" + exiting, 0, 0, false},
		{"begun to exit, in a disk wait", "42 (sleep) D" + exiting, 0, 0, false},
		{"cut short", "42 (sleep) S 1 777", 0, 0, false},
		{"not a status line", "", 0, 0, false},
	} {
		pgid, started, live := procStat([]byte(c.line))
		if pgid != c.pgid || started != c.started || live != c.live {
			t.Errorf("%s: group %d started %d live %v, want %d %d %v", c.name, pgid, started, live, c.pgid, c.started, c.live)
		}
	}
}

// when os.Open("/proc") succeeds and dir.Readdirnames(-1) fails,
// processGroups must return nil (never a non-nil empty or partial map that
// causes leftJobs to forget kept background jobs).
func TestProcessGroupsFailsClosedOnReaddirError(t *testing.T) {
	if os.Getenv("AII_QR2_SECCOMP_HELPER") == "1" {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		var arch uint32
		switch runtime.GOARCH {
		case "amd64":
			arch = 0xc000003e // AUDIT_ARCH_X86_64
		case "arm64":
			arch = 0xc00000b7 // AUDIT_ARCH_AARCH64
		default:
			os.Exit(77)
		}
		const (
			prSetNoNewPrivs = 38
			prSetSeccomp    = 22
			seccompModeBPF  = 2
		)
		if _, _, errno := syscall.RawSyscall6(syscall.SYS_PRCTL, prSetNoNewPrivs, 1, 0, 0, 0, 0); errno != 0 {
			t.Fatalf("PR_SET_NO_NEW_PRIVS: %v", errno)
		}
		filter := []syscall.SockFilter{
			{Code: 0x20, K: 4},
			{Code: 0x15, Jt: 0, Jf: 3, K: arch},
			{Code: 0x20, K: 0},
			{Code: 0x15, Jt: 0, Jf: 1, K: uint32(syscall.SYS_GETDENTS64)},
			{Code: 0x06, K: 0x00050000 | uint32(syscall.EIO)},
			{Code: 0x06, K: 0x7fff0000},
		}
		prog := syscall.SockFprog{
			Len:    uint16(len(filter)),
			Filter: &filter[0],
		}
		if _, _, errno := syscall.RawSyscall(syscall.SYS_PRCTL, prSetSeccomp, seccompModeBPF, uintptr(unsafe.Pointer(&prog))); errno != 0 {
			if errno == syscall.EINVAL || errno == syscall.ENOSYS {
				os.Exit(77)
			}
			t.Fatalf("PR_SET_SECCOMP: %v", errno)
		}
		got := processGroups()
		if got != nil {
			t.Fatalf("processGroups() returned non-nil map (len=%d) on Readdirnames EIO; kept jobs would be lost", len(got))
		}
		// The strict reading of a keeper's group is not whole either, so no
		// group is taken for empty.
		if r := readGroupsStrict([]int{4242})[4242]; r.known {
			t.Fatalf("readGroupsStrict on Readdirnames EIO said the reading was whole: %+v", r)
		}
		return
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestProcessGroupsFailsClosedOnReaddirError$")
	cmd.Env = append(os.Environ(), "AII_QR2_SECCOMP_HELPER=1")
	out, err := cmd.CombinedOutput()
	if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 77 {
		t.Skip("seccomp BPF helper unsupported on this architecture/kernel")
	}
	if err != nil {
		t.Fatalf("seccomp Readdirnames helper failed: %v\n%s", err, out)
	}
}

type stubProcDir struct {
	names []string
	err   error
}

func (s stubProcDir) Readdirnames(int) ([]string, error) { return s.names, s.err }
func (s stubProcDir) Close() error                       { return nil }

// a partial Readdirnames list accompanied by an error must never be
// treated as a complete /proc snapshot (which would retain seen groups while
// silently dropping unseen kept jobs).
func TestPartialReaddirnamesListIsNeverTreatedAsComplete(t *testing.T) {
	root := t.TempDir()
	for _, proc := range []struct {
		pid, stat string
	}{
		{"42", "42 (sleep) S 1 777 777 0 -1 4194304 0 0 0 0 0 0 0 0 20 0 1 0 111 0 0"},
		{"84", "84 (sleep) S 1 888 888 0 -1 4194304 0 0 0 0 0 0 0 0 20 0 1 0 222 0 0"},
	} {
		if err := os.MkdirAll(filepath.Join(root, proc.pid), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, proc.pid, "stat"), []byte(proc.stat), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	complete := readProcessGroups(stubProcDir{names: []string{"42", "84"}}, root)
	if complete[777][42] != 111 || complete[888][84] != 222 {
		t.Fatalf("complete read = %v, want groups 777 and 888", complete)
	}

	partial := readProcessGroups(stubProcDir{names: []string{"42"}, err: io.ErrUnexpectedEOF}, root)
	if partial != nil {
		t.Fatalf("partial read with error returned non-nil map %v; unseen group 888 would be forgotten", partial)
	}
}
