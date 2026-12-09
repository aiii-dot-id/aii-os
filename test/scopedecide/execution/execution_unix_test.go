//go:build unix

package execution

import (
	"bytes"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestExecutionRefusesNamedPipeLogWithoutBlocking(t *testing.T) {
	dir := t.TempDir()
	exp := writeExpected(t, dir, testRun, testPkg, testRole, []string{"TestAlpha"})
	fifo := filepath.Join(dir, "run.fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errBuf bytes.Buffer
	if rc := Main([]string{"-run", testRun, "-pkg", testPkg, "-role", testRole, "-sha", strings.Repeat("0", 64), refOf(t, exp), fifo, filepath.Join(dir, "out")}, &out, &errBuf); rc == 0 || !strings.Contains(errBuf.String(), "not a regular file") {
		t.Fatalf("fifo log rc=%d stderr=%q; want non-regular refusal", rc, errBuf.String())
	}
}
