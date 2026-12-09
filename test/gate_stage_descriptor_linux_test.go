package test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAStageChildThatOutlivesTheGateHoldsNoLockItsCallerHeld(t *testing.T) {
	for _, tool := range []string{"sh", "flock"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s", tool)
		}
	}
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	if err := exec.Command("git", "-C", root, "rev-parse", "--git-dir").Run(); err != nil {
		t.Skip("the gate binds its evidence to a git tree, and this is an extracted archive (TestGateRetainsEvidenceAndRecordsAFailure holds the refusal)")
	}
	goBin := os.Getenv("AII_GO")
	if goBin == "" {
		if p, err := exec.LookPath("go"); err == nil {
			goBin = p
		} else {
			goBin = "go"
		}
	}
	for _, c := range []struct {
		name, only, stray string
		record            bool
	}{
		{"one_stage_with_a_record", "selftest-stray", "serial", true},
		{"one_stage_without_a_record", "selftest-stray", "serial", false},
		{"a_stage_run_with_the_others", "selftest-together", "left", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			lock := filepath.Join(dir, "caller.lock")
			if err := os.WriteFile(lock, nil, 0o600); err != nil {
				t.Fatal(err)
			}

			t.Cleanup(func() { _ = os.Remove(filepath.Join(dir, "keep-"+c.stray)) })
			evidence := ""
			if c.record {
				evidence = t.TempDir()
			}

			cmd := gateCommand(t, context.Background(), root, gateTmpParent(t),
				append(os.Environ(), "EVIDENCE_DIR="+evidence, "GATE_ONLY="+c.only, "AII_GO="+goBin,
					"AII_GATE_SELFTEST_DIR="+dir, "AII_GATE_SELFTEST_FAILS=", "AII_GATE_SELFTEST_STRAY="+c.stray, "AII_TEST_CALLER_LOCK="+lock),
				"sh", "-c", `exec 8<>"$AII_TEST_CALLER_LOCK"; flock -n 8 || exit 97; exec "$@"`, "caller")
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("rig: the gate with a stage that leaves a child did not pass: %v\n%s", err, out)
			}
			during, err := os.ReadFile(filepath.Join(dir, "during-"+c.stray))
			if err != nil {
				t.Fatalf("rig: the stage never said whether the lock was held while the gate ran: %v\n%s", err, out)
			}
			switch got := strings.TrimSpace(string(during)); got {
			case "held":
			case "free":
				t.Fatalf("while the gate ran, the lock its caller held on descriptor 8 was free: the gate let go of its caller's hold before its end")
			default:
				t.Fatalf("rig: the stage could not read the lock while the gate ran (%q)", got)
			}
			if !beating(t, filepath.Join(dir, "beat-"+c.stray)) {
				t.Fatalf("rig: the child the stage left was not running when the gate ended; nothing here was shown\n%s", out)
			}
			if _, err := os.Stat(lock); err != nil {
				t.Fatalf("rig: the lock file is gone: %v", err)
			}
			var ee *exec.ExitError
			switch err := exec.Command("flock", "-n", "-E", "75", lock, "true").Run(); {
			case err == nil:
			case errors.As(err, &ee) && ee.ExitCode() == 75:
				t.Fatalf("the child a stage left behind still holds the lock the gate's caller held on descriptor 8 after the gate ended")
			default:
				t.Fatalf("rig: the lock could not be read after the gate ended: %v", err)
			}

			if !beating(t, filepath.Join(dir, "beat-"+c.stray)) {
				t.Fatalf("rig: the child was gone before the lock was read")
			}
		})
	}
}

func beating(t *testing.T, path string) bool {
	t.Helper()
	var first time.Time
	seen := false
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		now, err := os.Stat(path)
		switch {
		case err != nil && !seen && errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			return false
		case !seen:
			first, seen = now.ModTime(), true
		case now.ModTime().After(first):
			return true
		}
	}
	return false
}
