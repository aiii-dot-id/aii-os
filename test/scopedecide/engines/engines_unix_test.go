//go:build unix

package engines

import (
	"bytes"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/test/scopedecide/endline"
)

func TestEnginesRefusesANamedPipeAtALogWithinItsDeadline(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "0.log")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	listPath := filepath.Join(dir, "logs")
	sum, err := endline.WriteFile(listPath, testRun, "-", "logs", []string{strings.Repeat("0", 64) + " " + fifo})
	if err != nil {
		t.Fatal(err)
	}
	list := endline.Ref(listPath, sum)
	type result struct {
		rc       int
		out, msg string
	}
	done := make(chan result, 1)
	go func() {
		var out, errBuf bytes.Buffer
		rc := Main([]string{"-run", testRun, list}, &out, &errBuf)
		done <- result{rc, out.String(), errBuf.String()}
	}()
	select {
	case r := <-done:
		if r.rc == 0 || r.out != "" || !strings.Contains(r.msg, "cannot read browser log "+fifo) || !strings.Contains(r.msg, "a named pipe, not a regular file") {
			t.Fatalf("engines over a named pipe: rc=%d stdout=%q stderr=%q", r.rc, r.out, r.msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("engines over a named pipe with no writer did not end within 2 seconds")
	}
}
