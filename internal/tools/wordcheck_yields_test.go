//go:build !windows

package tools

import "testing"

func wordCheckYieldsAsBuilt(t *testing.T) {
	t.Helper()
	prev := shellWordCheckYields
	shellWordCheckYields = shippedWordCheckYields
	t.Cleanup(func() { shellWordCheckYields = prev })
}
