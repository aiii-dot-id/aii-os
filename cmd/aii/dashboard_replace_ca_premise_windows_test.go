//go:build windows

package main

import (
	"os"
	"testing"
)

func refuseReplacing(t *testing.T, path string) (lift func(), can bool) {
	t.Helper()
	if err := os.Chmod(path, 0o000); err != nil {
		t.Fatal(err)
	}
	lifted := false
	return func() {
		if lifted {
			return
		}
		lifted = true
		if err := os.Chmod(path, 0o644); err != nil {
			t.Errorf("lift the read-only attribute on %s: %v", path, err)
		}
	}, true
}
