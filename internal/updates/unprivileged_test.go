//go:build !windows

package updates

import (
	"os"
	"testing"
)

// ROOT CANNOT SEE A DIRECTORY IT MAY NOT WRITE. A test whose property is
// "this user cannot write here" has nothing to observe as root.
//
// ranUnprivileged is called first by such a test. Not root: it answers
// false and the test goes on. Root: the test takes a named skip. Running it
// again as the unprivileged user would hand that user a folder of root's
// making; these tests do not run as root, and their evidence is a run as
// an ordinary account.
func ranUnprivileged(t *testing.T) bool {
	t.Helper()
	if os.Geteuid() != 0 {
		return false
	}
	t.Skip("this test does not run as root: root cannot observe what it checks, and nothing is handed to an unprivileged user; its evidence is the run as an ordinary account")
	return true
}
