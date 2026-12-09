//go:build !windows

package test

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

const reapHolderPy = `import ctypes, errno, os, select, signal, subprocess, sys, time
seconds, body, argv = sys.argv[1], sys.argv[2], sys.argv[3:]
os.set_inheritable(3, False)
status = os.fdopen(3, 'w', buffering=1)


def say(m):
    status.write(m + '\n')
    status.flush()


def code(st):
    return os.waitstatus_to_exitcode(st) if os.WIFEXITED(st) else 128 + os.WTERMSIG(st)


def subreaper():
    """1 only if the prctl took, reads back, and an orphan of this holder's own is reparented to it."""
    libc = ctypes.CDLL(None, use_errno=True)
    try:
        prctl = libc.prctl
    except AttributeError:
        return 0, 'this libc has no prctl'
    if prctl(36, 1, 0, 0, 0) != 0:
        return 0, 'prctl(PR_SET_CHILD_SUBREAPER) refused: %s' % os.strerror(ctypes.get_errno())
    v = ctypes.c_int(0)
    if prctl(37, ctypes.byref(v), 0, 0, 0) != 0 or v.value != 1:
        return 0, 'PR_GET_CHILD_SUBREAPER does not read back 1'
    r, w = os.pipe()
    p = os.fork()
    if p == 0:
        os.close(r)
        if os.fork() == 0:
            first = os.getppid()
            for _ in range(400):
                if os.getppid() != first:
                    break
                time.sleep(0.005)
            os.write(w, b'%d %d' % (os.getppid(), os.getpid()))
            os._exit(0)
        os._exit(0)
    os.close(w)
    os.waitpid(p, 0)
    got = os.read(r, 64).split()
    os.close(r)
    if len(got) != 2:
        return 0, 'the orphan of the measurement did not report'
    if int(got[1]) and int(got[0]) == os.getpid():
        os.waitpid(int(got[1]), 0)
        return 1, ''
    return 0, 'an orphan of the holder went to %s, not the holder' % got[0].decode()


sub, why = subreaper()
if not sub:
    say('ready 0 0 none none: not the subreaper of what it starts (%s)' % why)
    sys.stdin.read()
    sys.exit(1)
r, w = os.pipe()
pid = os.fork()
if pid == 0:
    os.close(w)
    try:
        go = os.read(r, 2)
    except OSError:
        go = b''
    if go != b'go':
        os._exit(127)
    os.close(r)
    null = os.open('/dev/null', os.O_RDONLY)
    os.dup2(null, 0)
    try:
        os.execvp(argv[0], argv)
    except OSError:
        os._exit(126)
os.close(r)
try:
    if os.environ.get('AII_REAP_HOLDER_NO_PIDFD') == 'child':
        raise OSError(errno.ENOSYS, 'planted: no pidfd for the child')
    pfd = os.pidfd_open(pid)
except OSError as e:
    os.close(w)
    _, st = os.waitpid(pid, 0)
    say('ready 1 0 none none: no pidfd (%s); the command exited %d without running' % (e.strerror or e, code(st)))
    pfd = None
if pfd is not None:
    with open('/proc/%d/stat' % pid, 'rb') as f:
        raw = f.read().decode('ascii', 'replace')
    start = int(raw[raw.rindex(')') + 2:].split()[19])
    os.write(w, b'go')
    os.close(w)
    say('ready 1 1 %d %d' % (pid, start))
exited, last, buf = None if pfd is not None else 127, None, b''
poller = select.poll()
poller.register(0, select.POLLIN)
if pfd is not None:
    poller.register(pfd, select.POLLIN)


def reaped(p, st):
    global exited
    if pfd is not None and p == pid and exited is None:
        exited = code(st)
        poller.unregister(pfd)
        say('exit %d' % exited)


def handle(line):
    global last
    if line in ('signal INT', 'signal TERM'):
        if pfd is None:
            say('not signalled: no pidfd')
        elif exited is not None:
            say('not signalled: exited %d' % exited)
        else:
            try:
                signal.pidfd_send_signal(pfd, signal.SIGINT if line.endswith('INT') else signal.SIGTERM)
                say('signalled ' + line.split()[1])
            except OSError as e:
                say('not signalled: %s' % e.strerror)
    elif line == 'sweep':
        p = subprocess.run([sys.executable, '-I', '-B', body, str(os.getpid()), seconds], stdin=subprocess.DEVNULL,
                           stdout=subprocess.DEVNULL, stderr=subprocess.PIPE, close_fds=True)
        while True:
            try:
                q, st = os.waitpid(-1, os.WNOHANG)
            except ChildProcessError:
                break
            if q == 0:
                break
            reaped(q, st)
        last = p.returncode
        say('swept %d' % last)
        for l in p.stderr.decode('utf-8', 'replace').splitlines():
            say('| ' + l)
        say('swept-end')
    elif line == 'close':
        sys.exit(0 if last == 0 else 1)
    else:
        say('unknown command: ' + line)


while True:
    for fd, _ in poller.poll():
        if pfd is not None and fd == pfd and exited is None:
            reaped(*os.waitpid(pid, 0))
        elif fd == 0:
            data = os.read(0, 4096)
            if not data:
                sys.exit(0 if last == 0 else 1)
            buf += data
            while b'\n' in buf:
                line, buf = buf.split(b'\n', 1)
                handle(line.decode('utf-8', 'replace').strip())
`

const sweepSeconds = 5

func sweepBody(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("run_race_scope.sh")
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	open := "\tcat << 'PYSWEEP'\n"
	a := strings.Index(s, open)
	if a < 0 {
		t.Fatal("run_race_scope.sh embeds no sweep")
	}
	b := strings.Index(s[a+len(open):], "\nPYSWEEP\n")
	if b < 0 {
		t.Fatal("run_race_scope.sh's sweep has no end")
	}
	return s[a+len(open):a+len(open)+b] + "\n"
}

type reapHolder struct {
	cmd   *exec.Cmd
	in    io.WriteCloser
	lines chan string
	exit  chan int
	child int

	mu     sync.Mutex
	reaped bool
	done   chan struct{}
	werr   error
	broken error
	endBy  time.Time
}

var (
	reapGroupKill = func(pgid int) { _ = syscall.Kill(-pgid, syscall.SIGKILL) }
	reapExited    = holderExited
)

type heldOptions struct {
	dir    string
	env    []string
	out    io.Writer
	prefix []string
}

func startHeld(t *testing.T, o heldOptions, argv ...string) (*reapHolder, string) {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		return nil, "no python3: the reaper cannot hold what this subtest starts"
	}
	h, ready := startHolder(t, o, argv...)
	f := strings.Fields(strings.SplitN(ready, ":", 2)[0])
	if len(f) != 5 || f[0] != "ready" {
		h.abort()
		t.Fatalf("the holder's first line is not its ready line: %q", ready)
	}
	if f[1] != "1" || f[2] != "1" {
		h.abort()
		return nil, "the reaper's guarantee is unavailable here: " + ready
	}
	var err error
	if h.child, err = strconv.Atoi(f[3]); err != nil {
		h.abort()
		t.Fatalf("the holder's ready line names no child: %q", ready)
	}
	return h, ""
}

func startHolder(t *testing.T, o heldOptions, argv ...string) (*reapHolder, string) {
	t.Helper()
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Fatal(err)
	}
	body := filepath.Join(t.TempDir(), "sweep.py")
	if err := os.WriteFile(body, []byte(sweepBody(t)), 0o600); err != nil {
		t.Fatal(err)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	args := append([]string{py, "-I", "-c", reapHolderPy, strconv.Itoa(sweepSeconds), body}, argv...)
	if len(o.prefix) > 0 {
		args = append(append([]string{}, o.prefix...), args...)
	}
	h := &reapHolder{cmd: exec.Command(args[0], args[1:]...), lines: make(chan string, 64), exit: make(chan int, 1), done: make(chan struct{})}
	h.cmd.Dir, h.cmd.Env, h.cmd.Stdout, h.cmd.Stderr = o.dir, o.env, o.out, o.out
	h.cmd.ExtraFiles = []*os.File{w}
	h.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if h.in, err = h.cmd.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	if err := h.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	w.Close()
	go func() {
		sc := bufio.NewScanner(r)
		for sc.Scan() {
			line := sc.Text()
			if n, ok := strings.CutPrefix(line, "exit "); ok {
				code, _ := strconv.Atoi(n)
				h.exit <- code
				continue
			}
			h.lines <- line
		}
		close(h.lines)
		r.Close()
	}()
	go func() {
		reapExited(h.cmd.Process.Pid)
		h.mu.Lock()
		h.reaped = true
		h.mu.Unlock()
		h.werr = h.cmd.Wait()
		close(h.done)
	}()
	ready, err := h.next(10 * time.Second)
	if err != nil {
		h.abort()
		t.Fatalf("the holder did not say it was ready: %v", err)
	}
	return h, ready
}

func (h *reapHolder) next(d time.Duration) (string, error) {
	select {
	case l, ok := <-h.lines:
		if !ok {
			return "", fmt.Errorf("the holder's status pipe closed")
		}
		return l, nil
	case <-time.After(d):
		return "", fmt.Errorf("no word from the holder in %v", d)
	}
}

func (h *reapHolder) say(cmd string) error {
	_, err := io.WriteString(h.in, cmd+"\n")
	return err
}

func (h *reapHolder) signal(name string) error {
	if err := h.say("signal " + name); err != nil {
		return err
	}
	l, err := h.next(5 * time.Second)
	if err != nil {
		return err
	}
	if l != "signalled "+name {
		return fmt.Errorf("the holder did not signal its command: %s", l)
	}
	return nil
}

func (h *reapHolder) sweep() (rc int, said string, err error) {
	if err := h.say("sweep"); err != nil {
		return 0, "", err
	}
	l, err := h.next(time.Duration(sweepSeconds+5) * time.Second)
	if err != nil {
		return 0, "", err
	}
	n, ok := strings.CutPrefix(l, "swept ")
	if !ok {
		return 0, "", fmt.Errorf("the holder answered a sweep with %q", l)
	}
	if rc, err = strconv.Atoi(n); err != nil {
		return 0, "", fmt.Errorf("the holder's sweep result is not a number: %q", l)
	}
	var lines []string
	for {
		l, err := h.next(5 * time.Second)
		if err != nil {
			return 0, "", err
		}
		if l == "swept-end" {
			return rc, strings.Join(lines, "\n"), nil
		}
		lines = append(lines, strings.TrimPrefix(l, "| "))
	}
}

func (h *reapHolder) close() error {
	if h.broken != nil {
		h.abort()
		return h.broken
	}
	_ = h.say("close")
	_ = h.in.Close()
	select {
	case <-h.done:
		return h.werr
	case <-time.After(10 * time.Second):
		h.fail(fmt.Errorf("the holder did not end within 10 s of close"))
		return h.broken
	}
}

func (h *reapHolder) fail(err error) {
	if h.broken == nil {
		h.broken = err
		h.endBy = time.Now().Add(15 * time.Second)
	}
	h.abort()
}

func (h *reapHolder) abort() {
	_ = h.in.Close()
	h.mu.Lock()
	if !h.reaped {
		reapGroupKill(h.cmd.Process.Pid)
	}
	h.mu.Unlock()

	end := h.endBy
	if end.IsZero() {
		end = time.Now().Add(15 * time.Second)
	}
	select {
	case <-h.done:
		return
	case <-time.After(time.Until(end.Add(-5 * time.Second))):
	}
	_ = h.cmd.Process.Kill()
	select {
	case <-h.done:
	case <-time.After(time.Until(end)):
	}
}

func reapFixture(t *testing.T, h *reapHolder) {
	t.Helper()
	if h.broken != nil {
		t.Errorf("cleanup unverified: %v", h.broken)
		return
	}
	rc, said, err := h.sweep()
	if err != nil {
		h.fail(fmt.Errorf("cleanup unverified: %v", err))
		t.Error(h.broken)
		return
	}
	if rc != 0 {
		t.Errorf("the reaper could not end everything this subtest started (sweep rc %d):\n%s", rc, said)
	}
}
