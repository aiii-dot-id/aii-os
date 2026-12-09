//go:build !unix

package openertest

import (
	"runtime"
	"testing"
)

func Need(t testing.TB) {
	t.Helper()
	t.Skip("reads through the opener, which reads on unix only; this is " + runtime.GOOS)
}
