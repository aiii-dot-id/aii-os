package tools

import (
	"os"
	"testing"
)

var shippedWordCheckYields func() bool

func TestMain(m *testing.M) {
	shippedWordCheckYields = shellWordCheckYields
	shellWordCheckYields = func() bool { return false }

	done := syntheticStoreAccount()
	code := m.Run()
	done()
	os.Exit(code)
}
