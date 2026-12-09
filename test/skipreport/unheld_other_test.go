//go:build !unix

package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestOffUnixTheReadsWithNoCallerAreRefused(t *testing.T) {
	dir := t.TempDir()
	plain := filepath.Join(dir, "list.txt")
	if err := os.WriteFile(plain, []byte("internal/updates TestRan windows\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if list, err := readCritical(plain); err != nil || len(list) != 1 {
		t.Fatalf("the critical list off unix: %v, %v", list, err)
	}
	ref := fmt.Sprintf("%s@%x", plain, sha256.Sum256([]byte("internal/updates TestRan windows\n")))
	if _, err := readElsewhere(ref, "1:1"); err == nil || !strings.Contains(err.Error(), runtime.GOOS) {
		t.Errorf("-elsewhere off unix: %v", err)
	}
	if _, err := readAnswered(ref, nil); err == nil || !strings.Contains(err.Error(), runtime.GOOS) {
		t.Errorf("-answered off unix: %v", err)
	}
	if _, _, err := readLogRef(ref); err == nil || !strings.Contains(err.Error(), runtime.GOOS) {
		t.Errorf("a LOG@SHA256 off unix: %v", err)
	}
	if _, err := readLogs(plain+"@"+strings.Repeat("0", 64), "1:1"); err == nil || !strings.Contains(err.Error(), "its digest is") {
		t.Errorf("a list of logs off unix whose digest is not its ref's: %v", err)
	}
}
