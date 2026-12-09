package test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func copySpaceTools(t *testing.T, root string) {
	t.Helper()
	for _, file := range []string{"gate_space.py", "gate_space.json"} {
		body, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		write(t, root, "test/"+file, string(body))
	}
}

func TestGateFilesystemAdmission(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("the POSIX statvfs preflight runs on Linux and macOS")
	}
	cmd := exec.Command("python3", "-I", "-B", "gate_space_checks.py")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("capacity controls: %v\n%s", err, out)
	}
	if runtime.GOOS == "linux" {
		for _, args := range [][]string{{"sh", "gate.sh"}, {"bash", "run_race_scope.sh", "browser"}} {
			t.Run(args[1], func(t *testing.T) {
				missing := filepath.Join(t.TempDir(), "absent-runtime")
				cmd := exec.Command(args[0], args[1:]...)
				cmd.Env = append(os.Environ(), "AII_GO="+filepath.Join(t.TempDir(), "never-exec"), "GATE_ONLY=browser", "XDG_RUNTIME_DIR="+missing)
				out, err := cmd.CombinedOutput()
				if err == nil || !strings.Contains(string(out), "cannot establish filesystem admission") || !strings.Contains(string(out), missing) {
					t.Fatalf("entry point did not refuse the absent runtime: %v\n%s", err, out)
				}
			})
		}
	}
}
