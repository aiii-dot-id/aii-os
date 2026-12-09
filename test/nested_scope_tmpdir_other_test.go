//go:build !unix

package test

import (
	"os"
	"testing"
)

func nestedScopeTMPDIR(t *testing.T) string {
	t.Helper()
	return "TMPDIR=" + os.TempDir()
}
