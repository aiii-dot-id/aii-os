//go:build !windows && !darwin

package main

import "testing"

func refuseReplacing(t *testing.T, path string) (lift func(), can bool) {
	t.Helper()
	return func() {}, false
}
