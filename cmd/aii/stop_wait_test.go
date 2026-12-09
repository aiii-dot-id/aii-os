package main

import (
	"io"
	"strings"
	"testing"
)

// AII STOP REFUSES A WAIT THAT IS NOT MORE THAN ZERO. Such a
// wait leaves no time to ask, so a stop under it could be said as asked and
// never be asked. It is refused before anything is dispatched, as a usage
// error. PATH and HOME are the test's own, so no service manager is in
// reach whatever happens.
func TestStopRefusesAWaitThatIsNotMoreThanZero(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	for _, wait := range []string{"0s", "-1s"} {
		var stderr strings.Builder
		if code := runStop([]string{"-wait", wait, "identity-90"}, io.Discard, &stderr); code != 2 || !strings.Contains(stderr.String(), "-wait must be more than zero") {
			t.Errorf("-wait %s: exit %d, stderr %q; want 2 and the refusal", wait, code, stderr.String())
		}
	}
}
