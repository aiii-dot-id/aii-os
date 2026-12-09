//go:build linux && !android

package supervisor

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

func recordedTree(t *testing.T) (*procTree, *os.File) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.Close() })
	tree, err := statusTree(r)
	if err != nil {
		t.Fatal(err)
	}
	tree.started(os.Getpid())
	return tree, w
}

func sleeper(t *testing.T) *exec.Cmd {
	t.Helper()
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Skipf("no sleep program to stand in for a sandbox's pid 1: %v", err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return cmd
}

func TestARecordedSandboxIsEndedAndSeenToEnd(t *testing.T) {
	tree, w := recordedTree(t)
	pid1 := sleeper(t)
	fmt.Fprintf(w, "{ \"child-pid\": %d }\n", pid1.Process.Pid)
	tree.note(os.Getpid())
	if !tree.holds() {
		t.Fatal("a sandbox whose end is not yet established is not held")
	}
	if err := tree.retire(); err != nil {
		t.Fatalf("a recorded sandbox's pid 1 was not retired: %v", err)
	}
	if tree.holds() {
		t.Fatal("a retired sandbox is still held")
	}
	if err := pid1.Wait(); err == nil || !strings.Contains(err.Error(), "killed") {
		t.Fatalf("the sandbox's pid 1 did not end by the host's kill: %v", err)
	}
	if err := tree.retire(); err != nil {
		t.Fatalf("a second retirement of an ended sandbox is not the same clean end: %v", err)
	}
}

func TestAKillWithTheRecordOwedIsRetirementPending(t *testing.T) {
	tree, _ := recordedTree(t)
	start := time.Now()
	tree.note(os.Getpid())
	if took := time.Since(start); took < sandboxRecordBound || took > sandboxRecordBound+time.Second {
		t.Fatalf("the kill was held %s, not the record's bound of %s", took, sandboxRecordBound)
	}
	start = time.Now()
	err := tree.retire()
	if err == nil {
		t.Fatal("a sandbox killed before its record was taken as retired")
	}
	if took := time.Since(start); took > sandboxRecordBound+time.Second {
		t.Fatalf("the retirement took %s, past its bound", took)
	}
	if !tree.holds() {
		t.Fatal("a sandbox whose end is not established is no longer held")
	}
}

func TestALateRecordIsStillRetired(t *testing.T) {
	tree, w := recordedTree(t)
	tree.note(os.Getpid())
	pid1 := sleeper(t)
	fmt.Fprintf(w, "{ \"child-pid\": %d }\n", pid1.Process.Pid)
	if err := tree.retire(); err != nil {
		t.Fatalf("a record that came after the bound was not retired: %v", err)
	}
	if err := pid1.Wait(); err == nil {
		t.Fatal("the late-recorded pid 1 was not ended")
	}
}

func TestAnOuterThatEndsWithNoRecordLeavesNothingToRetire(t *testing.T) {
	tree, w := recordedTree(t)
	fmt.Fprintf(w, "{ \"exit-code\": 1 }\n")
	w.Close()
	if err := tree.retire(); err != nil {
		t.Fatalf("an outer that ended with no record and no kill was not retired: %v", err)
	}
}

func TestARecordNamingAnotherProcessIsRefused(t *testing.T) {
	tree, w := recordedTree(t)
	fmt.Fprintf(w, "{ \"child-pid\": %d }\n", os.Getppid())
	err := tree.retire()
	if err == nil || !strings.Contains(err.Error(), "is not the sandbox's pid 1") {
		t.Fatalf("a record naming this process's parent was not refused: %v", err)
	}
	if !tree.holds() {
		t.Fatal("a refused record released the sandbox")
	}
	if err := syscall.Kill(os.Getppid(), 0); err != nil && !errors.Is(err, syscall.EPERM) {
		t.Fatalf("the parent named by the record is gone: %v", err)
	}
}

func TestAStatusBrokenBeforeItsRecordIsNotACleanEnd(t *testing.T) {
	for _, raw := range []string{"{ \"child-pid\": ", "{ \"child-pid\" 12 }\n", "not json\n"} {
		tree, w := recordedTree(t)
		fmt.Fprint(w, raw)
		w.Close()
		err := tree.retire()
		if err == nil || !strings.Contains(err.Error(), "could not be read before a child-pid record") {
			t.Errorf("status %q was taken as no sandbox: %v", raw, err)
		}
		if !tree.holds() {
			t.Errorf("status %q released the sandbox", raw)
		}
	}
}

func TestARefusedStartWithItsRecordOwedIsTheCleanUpError(t *testing.T) {
	tree, _ := recordedTree(t)
	cmd := sleeper(t)
	alive := make(chan error, 1)
	testHookNoteWaiting = func() { alive <- cmd.Process.Signal(syscall.Signal(0)) }
	t.Cleanup(func() { testHookNoteWaiting = nil })
	s := &Supervisor{spec: Spec{PluginID: "org.example.refused"}}
	err := s.refuseStarted(&child{cmd: cmd, tree: tree}, errors.New("the envelope was refused"))
	select {
	case aerr := <-alive:
		if aerr != nil {
			t.Fatalf("the outer was killed with its sandbox's record still owed: %v", aerr)
		}
	default:
		t.Fatal("the refusal killed the outer without noting it first")
	}
	var cleanup *ContainmentCleanupError
	if !errors.As(err, &cleanup) || !strings.Contains(err.Error(), "the envelope was refused") {
		t.Fatalf("a refused start whose sandbox is not established was not the clean-up error naming its cause: %v", err)
	}
	if err := cmd.Process.Signal(syscall.Signal(0)); err == nil {
		t.Fatal("the refused outer is still running after the refusal")
	}
}
