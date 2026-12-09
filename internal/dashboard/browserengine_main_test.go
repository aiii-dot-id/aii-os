package dashboard

import (
	"fmt"
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	maybeRunReplaceCAStub()
	code := m.Run()
	for _, line := range runDirsLeft(os.Lstat) {
		fmt.Fprintln(os.Stderr, line)
	}
	os.Exit(code)
}
