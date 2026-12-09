package test

import (
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func TestTheRealGateRunsItsTemporaryRootToolFromTheTree(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test/gate.sh is a POSIX shell script")
	}
	raw, err := os.ReadFile("gate.sh")
	if err != nil {
		t.Fatal(err)
	}
	const line = "    \"$GO\" run ./test/gatetmp \"$@\"\n"
	if strings.Count(string(raw), line) != 1 {
		t.Fatalf("test/gate.sh does not run test/gatetmp as %q", line)
	}
	goBin := os.Getenv("AII_GO")
	if goBin == "" {
		goBin = "go"
	}
	cmd := exec.Command("sh", "-c", `GO=$1; shift; "$GO" run ./test/gatetmp "$@"`, "gate", goBin, "make", t.TempDir(), "fmt")
	cmd.Dir = repoRoot(t)
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "AII_GATETMP=") {
			env = append(env, kv)
		}
	}
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil || !regexp.MustCompile(`^/\S+/aiig\.[0-9a-f]{6}\t[0-9]+:[0-9]+\t[0-9a-f]{32}\n$`).Match(out) {
		t.Fatalf("the gate's own call of test/gatetmp from the tree: %q %v", out, err)
	}
}
