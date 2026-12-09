package test

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

const drillStandInEnv = "AII_TEST_DRILL_STAND_IN"

// TestMain lets the test binary stand in for a running identity
// (liveSlotProcess). Every other run goes straight to the tests.
func TestMain(m *testing.M) {
	if os.Getenv(drillStandInEnv) == "1" {
		// Parked until its input closes or it is killed. Its command line
		// carries the slot's -dir marker; that is all slot_pid reads.
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}
	os.Exit(runWithStageTools(m))
}

// runWithStageTools builds, once for this test binary, the gate's stage
// programs its fixtures run, and names each in the variable every fixture
// inherits:
//   - test/gatetmp in AII_GATETMP: test/gate.sh takes the temporary root's
//     decisions from it, and a fixture's go is a stand-in that cannot build it;
//   - test/handover in AII_HANDOVER, built with its seams (the build tag
//     handoverseams): test/run_wall.sh runs it, and the wall's controls plant
//     their faults through AII_HANDOVER_SEAM. A gate's own build has no seam.
//   - test/scopedecide in AII_SCOPEDECIDE, built with its seams (the build
//     tag scopedecideseams): test/run_race_scope.sh takes its decisions from
//     it, and its controls plant faults through AII_SCOPEDECIDE_SEAM. A
//     runner's own build has no seam.
//   - test/skipreport in AII_SKIPREPORT: the runner's skip report, which it
//     otherwise builds with the go it is given, and a fixture's go is a
//     stand-in.
//
// A name already set is kept for the two without seams. The two with seams
// are always this binary's own builds: a gate's scope stage names its own
// test/scopedecide, built without them, in the same variable
// , and a copy kept from there lets every planted fault pass
// (TestTheSuitesSeamToolsCarryTheirSeams).
func runWithStageTools(m *testing.M) int {
	// The reaper's two-sided inner run (AII_REAP_TWOSIDED_INNER,
	// reaper_twosided_test.go) is this binary run again with PATH and TMPDIR
	// alone, for one test of its own, under its harness's trace: it runs no
	// fixture that needs a stage program, and builds none.
	if runtime.GOOS == "windows" || os.Getenv("AII_REAP_TWOSIDED_INNER") != "" {
		return m.Run()
	}
	dir, err := os.MkdirTemp("", "stage-tools-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, "test: no folder for the stage programs:", err)
		return 1
	}
	defer os.RemoveAll(dir)
	goBin := os.Getenv("AII_GO")
	if goBin == "" {
		goBin = "go"
	}
	for _, tool := range []struct {
		env, name string
		args      []string
		seams     bool
	}{
		{"AII_GATETMP", "gatetmp", []string{"./gatetmp"}, false},
		{"AII_HANDOVER", "handover", []string{"-tags", "handoverseams", "./handover"}, true},
		{"AII_SCOPEDECIDE", "scopedecide", []string{"-tags", "scopedecideseams", "./scopedecide"}, true},
		{"AII_SKIPREPORT", "skipreport", []string{"./skipreport"}, false},
	} {
		if !tool.seams && os.Getenv(tool.env) != "" {
			continue
		}
		bin := filepath.Join(dir, tool.name)
		args := append([]string{"build", "-o", bin}, tool.args...)
		if out, err := exec.Command(goBin, args...).CombinedOutput(); err != nil {
			fmt.Fprintf(os.Stderr, "test: test/%s could not be built: %v\n%s", tool.name, err, out)
			return 1
		}
		if err := os.Setenv(tool.env, bin); err != nil {
			fmt.Fprintln(os.Stderr, "test:", err)
			return 1
		}
	}
	return m.Run()
}

// liveSlotProcess starts a process slot_pid (packaging/drills/lib.sh) must
// find for this slot, held open on its input, and stops it when the test
// ends. Elsewhere slot_pid is pgrep over every command line, so a shell
// carrying the -dir marker is found — and a final external `sleep` can be
// exec'd by sh (macOS does this), erasing the marker, so the shell parks
// on a read. On Windows slot_pid asks WMI for aii.exe processes only; a
// shell there is never looked at, so the stand-in is this test binary
// copied under that name and run with the marker.
func liveSlotProcess(t *testing.T, slot string) (*exec.Cmd, io.WriteCloser) {
	t.Helper()
	live := exec.Command("sh", "-c", "read -r pending; : # -dir "+slot)
	if runtime.GOOS == "windows" {
		self, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(self)
		if err != nil {
			t.Fatal(err)
		}
		exe := filepath.Join(t.TempDir(), "aii.exe")
		if err := os.WriteFile(exe, raw, 0o755); err != nil {
			t.Fatal(err)
		}
		live = exec.Command(exe, "-dir", slot)
		live.Env = append(os.Environ(), drillStandInEnv+"=1")
	}
	input, err := live.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := live.Start(); err != nil {
		t.Fatal(err)
	}
	// Killed and reaped before the directory holding the stand-in is
	// removed: Windows cannot delete a running image.
	t.Cleanup(func() {
		input.Close()
		_ = live.Process.Kill()
		_ = live.Wait()
	})
	return live, input
}

// uniqueSlotName names a fixture slot nothing else on the host carries.
// slot_pid on Windows matches the slot's NAME on an aii.exe command line
// ("*-dir*<slot>*"); a fixture slot called "s" matched the host's own
// running identity ("-dir C:\Users\...") and the stop drill waited on it.
func uniqueSlotName(t *testing.T) string {
	t.Helper()
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return "drill-slot-" + hex.EncodeToString(b)
}
