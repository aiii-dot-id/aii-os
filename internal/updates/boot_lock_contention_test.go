package updates

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const bootLockChildEnv = "AII_OS_UPDATES_BOOT_LOCK_CHILD"

type bootLockChildPlan struct {
	Exe     string `json:"exe"`
	DataDir string `json:"data_dir"`
	Phase   string `json:"phase"`
}

func runBootLockChild() bool {
	path := os.Getenv(bootLockChildEnv)
	if path == "" {
		return false
	}
	say := func(format string, a ...any) { fmt.Fprintf(os.Stdout, format+"\n", a...) }
	fail := func(err error) { say("ERROR %v", err); os.Exit(2) }
	raw, err := os.ReadFile(path)
	if err != nil {
		fail(err)
	}
	var plan bootLockChildPlan
	if err := json.Unmarshal(raw, &plan); err != nil {
		fail(err)
	}
	in := bufio.NewReader(os.Stdin)
	holdOnce := func() {
		held := false
		runningImageMatchesTarget = func(target) (bool, error) {
			if !held {
				held = true
				say("BOOT_LOCK_HELD")
				_, _ = in.ReadString('\n')
			}
			return true, nil
		}
	}
	switch plan.Phase {
	case "check_rollback":
		holdOnce()
		_ = checkRollbackAt(plan.DataDir, plan.Exe)
	case "write_boot_marker":
		_ = checkRollbackAt(plan.DataDir, plan.Exe)
		holdOnce()
		writeBootMarkerAt(plan.DataDir, plan.Exe)
	case "hold_rlock":
		tgt, err := targetOf(plan.Exe)
		if err != nil {
			fail(err)
		}
		release, err := rlockTarget(tgt)
		if err != nil {
			fail(err)
		}
		say("BOOT_LOCK_HELD")
		_, _ = in.ReadString('\n')
		release()
	default:
		fail(fmt.Errorf("unknown phase %q", plan.Phase))
	}
	say("DONE ok")
	os.Exit(0)
	return true
}

type bootLockChildProc struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	out    *bufio.Reader
	stderr *bytes.Buffer
	waited bool
}

func startBootLockChild(t *testing.T, testName string, plan bootLockChildPlan) *bootLockChildProc {
	t.Helper()
	raw, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	planPath := filepath.Join(t.TempDir(), "boot-lock-plan.json")
	if err := os.WriteFile(planPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^"+testName+"$", "-test.count=1")
	cmd.Env = append(os.Environ(), bootLockChildEnv+"="+planPath)
	p := &bootLockChildProc{cmd: cmd, stderr: new(bytes.Buffer)}
	cmd.Stderr = p.stderr
	if p.stdin, err = cmd.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	p.out = bufio.NewReader(stdout)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if !p.waited {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
		cancel()
	})
	return p
}

func (p *bootLockChildProc) expect(t *testing.T, want string) {
	t.Helper()
	for {
		line, err := p.out.ReadString('\n')
		if strings.HasPrefix(line, want) {
			return
		}
		if strings.HasPrefix(line, "ERROR ") || strings.HasPrefix(line, "DONE ") || err != nil {
			t.Fatalf("boot child: want %q, got %q (%v); stderr:\n%s", want, line, err, p.stderr.String())
		}
	}
}

func (p *bootLockChildProc) resumeAndWait(t *testing.T) {
	t.Helper()
	if _, err := io.WriteString(p.stdin, "\n"); err != nil {
		t.Fatalf("resume boot child: %v", err)
	}
	p.expect(t, "DONE ok")
	p.waited = true
	if err := p.cmd.Wait(); err != nil {
		t.Fatalf("boot child exit: %v\nstderr:\n%s", err, p.stderr.String())
	}
}

func TestConcurrentBootWritesBootMarkerWhenNoApplyRuns(t *testing.T) {
	if runBootLockChild() {
		return
	}
	cases := []struct {
		name               string
		childPhase         string
		releaseBeforeWrite bool
	}{
		{name: "sibling_holding_check_rollback_during_both", childPhase: "check_rollback"},
		{name: "sibling_holding_check_rollback_at_start_only", childPhase: "check_rollback", releaseBeforeWrite: true},
		{name: "sibling_holding_write_boot_marker", childPhase: "write_boot_marker"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			exe := program(t)
			dirA, dirB := t.TempDir(), t.TempDir()
			child := startBootLockChild(t, "TestConcurrentBootWritesBootMarkerWhenNoApplyRuns", bootLockChildPlan{
				Exe:     exe,
				DataDir: dirA,
				Phase:   tc.childPhase,
			})
			child.expect(t, "BOOT_LOCK_HELD")

			_ = checkRollbackAt(dirB, exe)
			if tc.releaseBeforeWrite {
				child.resumeAndWait(t)
			}
			writeBootMarkerAt(dirB, exe)
			if !tc.releaseBeforeWrite {
				child.resumeAndWait(t)
			}

			markerPath := filepath.Join(dirB, markerFile)
			raw, err := os.ReadFile(markerPath)
			if err != nil {
				t.Fatalf("concurrent boot with no Apply running did not write %s: %v", markerPath, err)
			}
			wantHash, err := imageHash(exe)
			if err != nil {
				t.Fatalf("hash target: %v", err)
			}
			var got bootMarkerPayload
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatalf("decode boot marker %q: %v", string(raw), err)
			}
			if got.NewSHA256 != wantHash {
				t.Fatalf("boot marker hash = %q, want %q", got.NewSHA256, wantHash)
			}
			if tc.childPhase == "write_boot_marker" {
				if !fileExists(dirA, markerFile) {
					t.Fatalf("sibling identity did not write its own %s", markerFile)
				}
			}
		})
	}
}

func TestWriteBootMarkerDefersWhileRealApplyHoldsLock(t *testing.T) {
	if sharedChild() {
		return
	}
	rel := newSharedRelease(t, "new binary")
	for _, step := range []string{"locked", "backed-up"} {
		t.Run(step, func(t *testing.T) {
			exe := program(t)
			dirA := rel.identity(t)
			dirB := t.TempDir()

			a := startSharedChild(t, "TestWriteBootMarkerDefersWhileRealApplyHoldsLock", sharedChildPlan{
				Exe:     exe,
				DataDir: dirA,
				Files:   rel.files,
				Version: rel.version,
				PauseAt: step,
			})
			a.expect(t, "AT "+step)

			bootHealthy(dirB, exe)
			markerPath := filepath.Join(dirB, markerFile)
			if _, err := os.Stat(markerPath); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("WriteBootMarker wrote %s while real Apply held the lock at %s (stat err=%v)", markerPath, step, err)
			}

			a.resume(t)
			a.expect(t, "DONE ok")
			a.wait(t)

			bootHealthy(dirB, exe)
			if _, err := os.Stat(markerPath); err != nil {
				t.Fatalf("healthy boot after Apply released the lock did not write %s: %v", markerPath, err)
			}
		})
	}
}

func TestPhase2RetiresUpdateAfterTransientSiblingRLockClears(t *testing.T) {
	if runBootLockChild() {
		return
	}
	exe, dirA := program(t), t.TempDir()
	writeFile(t, dirA, markerFile, "ok")
	tgt, err := swapForTest(t, exe, []byte("new binary"), dirA)
	if err != nil {
		t.Fatalf("swap: %v", err)
	}
	if rolled := checkRollbackAt(dirA, exe); rolled != "" {
		t.Fatalf("first boot of update rolled back: %q", rolled)
	}

	child := startBootLockChild(t, "TestPhase2RetiresUpdateAfterTransientSiblingRLockClears", bootLockChildPlan{
		Exe:   exe,
		Phase: "hold_rlock",
	})
	child.expect(t, "BOOT_LOCK_HELD")

	released := make(chan error, 1)
	go func() {
		time.Sleep(150 * time.Millisecond)
		_, werr := io.WriteString(child.stdin, "\n")
		released <- werr
	}()

	writeBootMarkerAt(dirA, exe)
	if werr := <-released; werr != nil {
		t.Fatalf("release sibling RLock: %v", werr)
	}
	child.expect(t, "DONE ok")
	child.waited = true
	if err := child.cmd.Wait(); err != nil {
		t.Fatalf("sibling exit: %v\nstderr:\n%s", err, child.stderr.String())
	}

	if !fileExists(dirA, markerFile) {
		t.Fatal("Phase 1 did not write .boot_completed")
	}
	if exists(tgt.backup) || exists(tgt.record) {
		t.Fatalf("Phase 2 did not retire backup/record after transient sibling RLock cleared: backup=%v record=%v", exists(tgt.backup), exists(tgt.record))
	}
}

func TestPhase2LegacyCompanionRetirementTakesExclusiveLock(t *testing.T) {
	if runBootLockChild() {
		return
	}
	exe, dirA := program(t), t.TempDir()
	tgt := targetForTest(t, exe)
	h, err := imageHash(exe)
	if err != nil {
		t.Fatalf("hash exe: %v", err)
	}
	raw, err := json.Marshal(updatePending{NewSHA256: h})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, dirA, pendingFile, string(raw))

	child := startBootLockChild(t, "TestPhase2LegacyCompanionRetirementTakesExclusiveLock", bootLockChildPlan{
		Exe:   exe,
		Phase: "hold_rlock",
	})
	child.expect(t, "BOOT_LOCK_HELD")

	writeBootMarkerAt(dirA, exe)
	if !fileExists(dirA, markerFile) {
		t.Fatal("Phase 1 did not write .boot_completed while sibling held RLock")
	}
	if exists(tgt.incomplete) {
		t.Fatalf("tgt.incomplete (%s) was written while sibling still held RLock", tgt.incomplete)
	}
	if !fileExists(dirA, pendingFile) {
		t.Fatal("legacy update_pending.json was retired while sibling still held RLock")
	}

	child.resumeAndWait(t)

	writeBootMarkerAt(dirA, exe)
	if !exists(tgt.incomplete) {
		t.Fatalf("tgt.incomplete (%s) was not written once exclusive Lock was free", tgt.incomplete)
	}
	if fileExists(dirA, pendingFile) {
		t.Fatal("legacy update_pending.json was not set aside once exclusive Lock was free")
	}
}
