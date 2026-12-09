//go:build linux

package pluginhost

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestANativeStartAbandonedDuringReadinessLeavesNoProcess(t *testing.T) {
	abandonAndLook(t, "org.example.abandoned-native-left", "")
}

func TestANativeStartAbandonedWhenItsSandboxOutlivesItsOuterLeavesNoProcess(t *testing.T) {
	sandboxDiesWithParent = false
	t.Cleanup(func() { sandboxDiesWithParent = true })
	models := t.TempDir()
	if err := os.WriteFile(filepath.Join(models, "stray.fakechild-mode"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	abandonAndLook(t, "org.example.abandoned-native-outlives", models)
}

func abandonAndLook(t *testing.T, id, models string) {
	t.Helper()
	res, v, raw := neverReadyNative(t, id)
	root := adoptDescendants(t)
	opts := &Options{ReadyTimeout: map[string]time.Duration{id: 10 * time.Minute}}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(300 * time.Millisecond); cancel() }()
	started := time.Now()
	sup, dir, _, err := startSupervisedNativeWith(ctx, res, &v, raw, nil, opts, &AcceleratorProfile{Backend: "cpu"}, startupAllowance(opts, id, &AcceleratorProfile{Backend: "cpu"}), models, nil)
	if sup != nil {
		defer sup.Close()
	}
	if dir != "" {
		defer os.RemoveAll(dir)
	}
	assertAbandoned(t, err, time.Since(started), sup != nil)

	var left []int
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		left, err = childrenNaming(os.ReadFile, root)
		if err != nil {
			t.Fatalf("this process's children could not be read, so nothing is known of what the start left: %v", err)
		}
		if len(left) == 0 || time.Now().After(deadline) {
			break
		}
	}
	if len(left) != 0 {
		t.Errorf("the abandoned start left %d process(es) naming its plugin folder under %s, five seconds after it returned: pids %v", len(left), root, left)
	}
}

func TestChildrenNamingSeesAnAdoptedDescendantAndRefusesAnUnreadLook(t *testing.T) {
	root := adoptDescendants(t)

	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("no sleep program on this host to stand in as a kept descendant")
	}
	b, err := os.ReadFile(sleep)
	if err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(root, "keeper")
	if err := os.WriteFile(keep, b, 0o700); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("sh", "-c", `"$0" 30 </dev/null >/dev/null 2>&1 &`, keep).CombinedOutput(); err != nil {
		t.Fatalf("the keeper did not start: %v %s", err, out)
	}
	var found []int
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if found, err = childrenNaming(os.ReadFile, root); err != nil {
			t.Fatal(err)
		}
		if len(found) != 0 || time.Now().After(deadline) {
			break
		}
	}
	if len(found) != 1 {
		t.Fatalf("an adopted descendant naming the root was not seen once: %v", found)
	}
	unread := func(name string) ([]byte, error) {
		if strings.HasSuffix(name, "/cmdline") {
			return nil, fs.ErrPermission
		}
		return os.ReadFile(name)
	}
	if got, err := childrenNaming(unread, root); err == nil {
		t.Fatalf("a command line that could not be read was taken as an absence: %v", got)
	}
	endAndCollect(found)
	if got, err := childrenNaming(os.ReadFile, root); err != nil || len(got) != 0 {
		t.Fatalf("after the keeper was ended and collected: %v %v", got, err)
	}
}

func adoptDescendants(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("TMPDIR", root)
	if err := unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0); err != nil {
		t.Fatalf("this process could not become its descendants' subreaper: %v", err)
	}
	t.Cleanup(func() {
		left, err := childrenNaming(os.ReadFile, root)
		if err != nil {
			t.Errorf("at the end, this process's children could not be read: %v", err)
		}
		endAndCollect(left)
		_ = unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 0, 0, 0, 0)
	})
	return root
}

func endAndCollect(pids []int) {
	for _, pid := range pids {
		_ = unix.Kill(pid, unix.SIGKILL)
		var ws unix.WaitStatus
		_, _ = unix.Wait4(pid, &ws, 0, nil)
	}
}

func childrenNaming(read func(string) ([]byte, error), root string) ([]int, error) {
	tasks, err := os.ReadDir("/proc/self/task")
	if err != nil {
		return nil, err
	}
	var found []int
	for _, task := range tasks {
		b, err := read(filepath.Join("/proc/self/task", task.Name(), "children"))
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, unix.ESRCH) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, f := range strings.Fields(string(b)) {
			pid, err := strconv.Atoi(f)
			if err != nil {
				return nil, err
			}
			cmd, err := read("/proc/" + f + "/cmdline")
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, unix.ESRCH) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if bytes.Contains(cmd, []byte(root)) {
				found = append(found, pid)
			}
		}
	}
	return found, nil
}
