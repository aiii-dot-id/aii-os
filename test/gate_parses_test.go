package test

import (
	"os/exec"
	"path/filepath"
	"testing"
)

func TestTheGateParsesInEveryShellThatCanRunIt(t *testing.T) {
	root := repoRoot(t)
	scripts := []string{"test/gate.sh", "packaging/deb/build-deb.sh"}
	found := 0
	for _, sh := range []string{"sh", "bash", "dash"} {
		path, err := exec.LookPath(sh)
		if err != nil {
			continue
		}
		found++
		for _, s := range scripts {
			out, err := exec.Command(path, "-n", filepath.Join(root, s)).CombinedOutput()
			if err != nil {
				t.Errorf("%s -n %s: %v\n%s", path, s, err, out)
			}
		}
	}
	if found == 0 {
		t.Fatal("no sh, bash or dash on PATH: the gate cannot be started here at all")
	}
}
