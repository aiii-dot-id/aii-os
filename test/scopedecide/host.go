//go:build unix

package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/aiii-dot-id/aii-os/test/scopedecide/endline"
	"github.com/aiii-dot-id/aii-os/test/scopedecide/opener"
)

func hostCall(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 || args[0] == "" {
		usage(stderr)
		return 2
	}
	dir, err := filepath.Abs(filepath.Dir(args[0]))
	if err != nil {
		say(stderr, "the runner's folder cannot be read: %v", err)
		return 1
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		say(stderr, "the runner's folder %s cannot be read: %v", dir, err)
		return 1
	}
	runtimeDir := ""
	if runtime.GOOS == "linux" && os.Getenv("XDG_RUNTIME_DIR") == "" {
		runtimeDir = fmt.Sprintf("/run/user/%d", os.Getuid())
	}
	for _, f := range []string{dir, runtimeDir} {
		if strings.ContainsAny(f, "\t\n") {
			say(stderr, "the folder %q holds a tab or a newline", f)
			return 1
		}
	}
	return answer(stdout, "host line", fmt.Sprintf("%s\t%s\t%s\t%s\n", runtime.GOOS, dir, filepath.Dir(dir), runtimeDir), stderr)
}

var preferredGo = "/opt/go-current/bin/go"

func toolchain(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		usage(stderr)
		return 2
	}
	bin := args[0]
	if bin == "" {
		_, err := os.Lstat(preferredGo)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			p, err := exec.LookPath("go")
			if err != nil {
				say(stderr, "Go toolchain not found: nothing at %s, and no go on PATH (%v)", preferredGo, err)
				return 1
			}
			bin = p
		case err != nil:
			say(stderr, "the host's Go toolchain %s cannot be read: %v", preferredGo, err)
			return 1
		default:
			r, err := filepath.EvalSymlinks(preferredGo)
			if err != nil {
				say(stderr, "the host's Go toolchain %s cannot be resolved: %v", preferredGo, err)
				return 1
			}
			bin = r
		}
	}
	fi, err := os.Stat(bin)
	if err != nil || !fi.Mode().IsRegular() || fi.Mode()&0o111 == 0 {
		say(stderr, "Go toolchain is not executable: %s", bin)
		return 1
	}
	return answer(stdout, "toolchain path", bin+"\n", stderr)
}

func private(args []string, stdout, stderr io.Writer) int {
	if len(args) != 2 {
		usage(stderr)
		return 2
	}
	mode, err := strconv.ParseUint(args[1], 8, 32)
	if err != nil || mode > 0o777 {
		say(stderr, "the mode %q is not an octal mode", args[1])
		return 2
	}
	dir := args[0]
	if err := unix.Mkdir(dir, uint32(mode)); err != nil {
		say(stderr, "cannot make the scratch folder %s: %v", dir, err)
		return 1
	}
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		say(stderr, "cannot open the scratch folder %s: %v", dir, err)
		return 1
	}
	defer unix.Close(fd)
	if err := unix.Fchmod(fd, uint32(mode)); err != nil {
		say(stderr, "cannot make the scratch folder %s %o: %v", dir, mode, err)
		return 1
	}
	st, err := fstat(fd)
	if err == nil && seamOn("private-mode-wrong") {
		st.mode ^= 0o001
	}
	if err != nil || st.mode&0o7777 != uint32(mode) {
		say(stderr, "the scratch folder %s is not %o (%o, %v)", dir, mode, st.mode&0o7777, err)
		return 1
	}
	return 0
}

var unprivilegedClose = regexp.MustCompile(`^unprivileged: PASS [0-9]+ top-level tests / [0-9]+ required entries across [0-9]+ packages, 0 skipped$`)

func answered(args []string, stdout, stderr io.Writer) int {
	if len(args) != 3 {
		usage(stderr)
		return 2
	}
	record, sum, tmpdir := args[0], args[1], args[2]
	f, err := opener.Read(record, opener.Digest(sum))
	if err != nil {
		say(stderr, "the unprivileged record %s cannot be read as test/gatetmp took it: %v", record, err)
		return 1
	}
	raw := f.Bytes()
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	if !strings.HasSuffix(string(raw), "\n") || !unprivilegedClose.MatchString(lines[len(lines)-1]) {
		say(stderr, "the unprivileged record %s does not end with its stage's closing line", record)
		return 1
	}
	dir := filepath.Clean(filepath.Dir(record))
	if !strings.HasPrefix(filepath.Clean(tmpdir)+"/", dir+"/") {
		say(stderr, "the unprivileged record %s is not at or above this run's TMPDIR %s", record, tmpdir)
		return 1
	}
	return printRef(stdout, endline.Ref(record, sum), stderr)
}

func subreaperMeasured(args []string, stdout, stderr io.Writer) int {
	if len(args) == 1 && args[0] == "-orphan" {

		c := exec.Command("sleep", "30")
		if err := c.Start(); err != nil {
			return 1
		}
		return answer(stdout, "orphan's pid", fmt.Sprintln(c.Process.Pid), stderr)
	}
	if len(args) != 1 {
		usage(stderr)
		return 2
	}
	caller, err := strconv.Atoi(args[0])
	if err != nil || caller <= 0 {
		usage(stderr)
		return 2
	}
	if runtime.GOOS != "linux" {
		return answer(stdout, "subreaper", fmt.Sprintln(caller), stderr)
	}
	self, err := os.Executable()
	if err != nil {
		say(stderr, "this program's own path cannot be read: %v", err)
		return 1
	}
	var out bytes.Buffer
	child := exec.Command(self, "subreaper-measured", "-orphan")
	child.Stdout = &out
	if err := child.Run(); err != nil {
		say(stderr, "the orphan could not be made: %v", err)
		return 1
	}
	gc, err := strconv.Atoi(strings.TrimSpace(out.String()))
	if err != nil {
		say(stderr, "the orphan's pid %q is not a number", out.String())
		return 1
	}
	defer syscall.Kill(gc, syscall.SIGKILL)
	parent := ""
	for i := 0; i < 50; i++ {
		raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", gc))
		if err != nil {
			break
		}
		if _, rest, ok := strings.Cut(string(raw), ") "); ok {
			if f := strings.Fields(rest); len(f) >= 2 {
				parent = f[1]
				if parent == strconv.Itoa(caller) {
					break
				}
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if v := seamValue("subreaper-parent"); v != "" {
		parent = v
	}
	if parent == "" {
		parent = "nothing"
	}
	if rc := answer(stdout, "parent seen", parent+"\n", stderr); rc != 0 {
		return rc
	}
	if parent != strconv.Itoa(caller) {
		return 1
	}
	return 0
}

func alive(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		usage(stderr)
		return 2
	}
	pid, err := strconv.Atoi(args[0])
	if err != nil || pid <= 0 {
		usage(stderr)
		return 2
	}
	if seamOn("alive-unobservable") {
		return 3
	}
	if runtime.GOOS == "linux" {
		raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
			return 1
		}
		if err != nil {
			return 3
		}
		_, rest, ok := strings.Cut(string(raw), ") ")
		if !ok || rest == "" {
			return 3
		}
		switch rest[0] {
		case 'Z', 'X':
			return 1
		}
		return 0
	}
	return psObserve("ps", pid)
}

func psObserve(ps string, pid int) int {
	var out, errb bytes.Buffer
	cmd := exec.Command(ps, "-o", "stat=", "-p", strconv.Itoa(pid))
	cmd.Stdout, cmd.Stderr = &out, &errb
	runErr := cmd.Run()
	var exit *exec.ExitError
	if runErr != nil && !errors.As(runErr, &exit) {
		return 3
	}
	stat := strings.TrimSpace(out.String())
	switch {
	case stat == "" && errb.Len() == 0 && exit != nil && exit.ExitCode() == 1:
		return 1
	case stat == "" || runErr != nil:
		return 3
	case strings.HasPrefix(stat, "Z"):
		return 1
	}
	return 0
}

func sweepReady(args []string, stdout, stderr io.Writer) int {
	if len(args) != 0 {
		usage(stderr)
		return 2
	}
	raw, err := io.ReadAll(bufio.NewReader(os.Stdin))
	if err != nil {
		say(stderr, "the sweep could not be read: %v", err)
		return 1
	}
	if fi, err := os.Stat("/proc"); err != nil || !fi.IsDir() {
		if runtime.GOOS == "linux" {
			say(stderr, "no /proc on Linux, so this run's strays cannot be found")
			return 1
		}
		return 3
	}
	if !strings.HasSuffix(strings.TrimRight(string(raw), "\n"), "sys.exit(main())") {
		say(stderr, "the sweep read is not whole")
		return 1
	}
	return 0
}
