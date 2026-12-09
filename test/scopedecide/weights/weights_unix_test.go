//go:build unix

package weights

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestWeightsRefusesNamedPipeWithoutBlocking(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "scope.fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	scopeFile := filepath.Join(dir, "scope.log")
	if err := os.WriteFile(scopeFile, []byte(sampleScopeLog), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		args []string
	}{
		{"fifo alone", []string{fifo}},
		{"valid log beside fifo", []string{scopeFile, fifo}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, errBuf bytes.Buffer
			if rc := Main(tc.args, &out, &errBuf); rc == 0 || out.Len() != 0 || !strings.Contains(errBuf.String(), "not a regular file") {
				t.Fatalf("rc=%d stdout=%q stderr=%q; want non-regular refusal", rc, out.String(), errBuf.String())
			}
		})
	}
}
