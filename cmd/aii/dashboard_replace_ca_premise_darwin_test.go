//go:build darwin

package main

import (
	"syscall"
	"testing"
)

const replaceCAUserImmutable = 0x00000002

func refuseReplacing(t *testing.T, path string) (lift func(), can bool) {
	t.Helper()
	var st syscall.Stat_t
	if err := syscall.Lstat(path, &st); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Chflags(path, int(st.Flags)|replaceCAUserImmutable); err != nil {
		t.Fatalf("set the user immutable flag on %s: %v", path, err)
	}
	lifted := false
	return func() {
		if lifted {
			return
		}
		lifted = true
		if err := syscall.Chflags(path, int(st.Flags)); err != nil {
			t.Errorf("lift the user immutable flag on %s: %v", path, err)
		}
	}, true
}
