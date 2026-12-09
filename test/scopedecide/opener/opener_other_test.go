//go:build !unix

package opener

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestReadRefusesEveryOpenOffUnix(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.log")
	if err := os.WriteFile(p, []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(p, Tree()); err == nil || !strings.Contains(err.Error(), "unix only, and this is "+runtime.GOOS) {
		t.Fatalf("Read off unix: %v", err)
	}
	if Same(File{}, File{}) {
		t.Fatal("Same of two files never read is true")
	}
}
