//go:build linux && !android

package supervisor

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

type procTree struct {
	status *os.File
	record chan struct{}
	outer  int

	mu       sync.Mutex
	pid      int
	pidfd    int
	none     bool
	gone     bool
	recErr   error
	blind    bool
	finished bool
}

func treeKeeperArgv() []string { return nil }

func startTree(cmd, keeper *exec.Cmd) (*procTree, error) { return nil, nil }

func statusTree(status *os.File) (*procTree, error) {
	return &procTree{status: status, record: make(chan struct{}), pidfd: -1}, nil
}

func (t *procTree) started(outer int) {
	if t == nil {
		return
	}
	t.outer = outer
	go t.read()
}

func (t *procTree) abandoned() {
	if t != nil {
		t.status.Close()
	}
}

func (t *procTree) read() {
	dec := json.NewDecoder(t.status)
	taken := false
	take := func(pid, fd int, none bool, err error) {
		t.mu.Lock()
		t.pid, t.pidfd, t.none, t.recErr = pid, fd, none, err
		t.mu.Unlock()
		close(t.record)
		taken = true
	}
	for {
		var obj map[string]json.RawMessage
		if err := dec.Decode(&obj); err != nil {
			if !taken {
				if errors.Is(err, io.EOF) {

					take(0, -1, true, nil)
				} else {

					take(0, -1, false, fmt.Errorf("bubblewrap's status could not be read before a child-pid record: %w", err))
				}
			}
			return
		}
		raw, ok := obj["child-pid"]
		if !ok || taken {
			continue
		}
		pid, err := strconv.Atoi(string(bytes.TrimSpace(raw)))
		if err != nil || pid <= 0 {
			take(0, -1, false, fmt.Errorf("bubblewrap's child-pid record %q is not a pid", raw))
			continue
		}
		fd, err := unix.PidfdOpen(pid, 0)
		if errors.Is(err, unix.ESRCH) {

			t.mu.Lock()
			t.gone = true
			t.mu.Unlock()
			take(pid, -1, false, nil)
			continue
		}
		if err != nil {
			take(pid, -1, false, fmt.Errorf("no pidfd for the sandbox's pid 1, %d: %w", pid, err))
			continue
		}
		if parent, err := parentOf(pid); err != nil || parent != t.outer {
			unix.Close(fd)
			take(pid, -1, false, fmt.Errorf("pid %d is not the sandbox's pid 1: its parent is %d, not the outer process %d (%v)", pid, parent, t.outer, err))
			continue
		}
		take(pid, fd, false, nil)
	}
}

func parentOf(pid int) (int, error) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, err
	}
	i := bytes.LastIndexByte(b, ')')
	if i < 0 {
		return 0, errors.New("unreadable stat")
	}
	f := bytes.Fields(b[i+1:])
	if len(f) < 2 {
		return 0, errors.New("unreadable stat")
	}
	return strconv.Atoi(string(f[1]))
}

var sandboxSignal = unix.PidfdSendSignal

var testHookNoteWaiting func()

func (t *procTree) note(root int) {
	if t == nil {
		return
	}
	if testHookNoteWaiting != nil {
		testHookNoteWaiting()
	}
	select {
	case <-t.record:
	case <-time.After(sandboxRecordBound):
		t.mu.Lock()
		t.blind = true
		t.mu.Unlock()
	}
}

func (t *procTree) holds() bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return !t.finished
}

func (t *procTree) retire() error {
	if t == nil || t.outer == 0 {

		return nil
	}
	select {
	case <-t.record:
	case <-time.After(sandboxRecordBound):
		return errors.New("bubblewrap had not recorded the sandbox's pid 1, so its end is not established")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.finished {
		return nil
	}
	switch {
	case t.recErr != nil:
		return t.recErr
	case t.none && t.blind:
		return errors.New("the outer process was killed before bubblewrap recorded the sandbox's pid 1, so its end is not established")
	case t.gone:
		t.finish()
		return nil
	case t.none:

		t.finish()
		return nil
	}
	if err := sandboxSignal(t.pidfd, unix.SIGKILL, nil, 0); err != nil && !errors.Is(err, unix.ESRCH) {
		return fmt.Errorf("the sandbox's pid 1, %d, could not be sent SIGKILL: %w", t.pid, err)
	}
	deadline := time.Now().Add(closeGraceKill)
	for {
		left := time.Until(deadline)
		if left <= 0 {
			return fmt.Errorf("the sandbox's pid 1, %d, had not ended %s after its kill", t.pid, closeGraceKill)
		}
		fds := []unix.PollFd{{Fd: int32(t.pidfd), Events: unix.POLLIN}}
		n, err := unix.Poll(fds, int(left/time.Millisecond)+1)
		if err != nil && !errors.Is(err, unix.EINTR) {
			return fmt.Errorf("the sandbox's pid 1, %d, could not be watched: %w", t.pid, err)
		}
		if n > 0 && fds[0].Revents&unix.POLLIN != 0 {
			t.finish()
			return nil
		}
	}
}

func (t *procTree) finish() {
	if t.pidfd >= 0 {
		unix.Close(t.pidfd)
		t.pidfd = -1
	}
	t.finished = true
	t.status.Close()
}
