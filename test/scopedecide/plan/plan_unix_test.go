//go:build unix

package plan

import (
	"bytes"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestPlanRefusesNonRegularWeightsFileWithoutBlocking(t *testing.T) {
	dir := t.TempDir()
	testsFile := writeList(t, filepath.Join(dir, "stay.tests"), testRun, testPkg, testRole, []string{"TestAlpha", "TestBravo"})
	fifo := filepath.Join(dir, "weights.fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errBuf bytes.Buffer
	if rc := Main([]string{"-run", testRun, "-role", testRole, testsFile, filepath.Join(dir, "p"), "2", fifo, testPkg}, &out, &errBuf); rc == 0 || !strings.Contains(errBuf.String(), "not a regular file") {
		t.Fatalf("fifo weights rc=%d stderr=%q; want non-regular refusal", rc, errBuf.String())
	}
}
