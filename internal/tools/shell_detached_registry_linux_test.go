//go:build linux && !android

package tools

import (
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
)

func TestOnLinuxTheDescriptionSaysTheNamedLimitForEveryAccountAndSetting(t *testing.T) {
	prev := shellAccountRoot
	t.Cleanup(func() { shellAccountRoot = prev })
	r := NewRegistry(t.TempDir(), firewall.DefaultPolicy(), Timeouts{})
	for _, root := range []bool{true, false} {
		for _, off := range []bool{false, true} {
			shellAccountRoot = func() bool { return root }
			r.SetSandboxOff(off)
			shell, ok := r.Get("shell")
			if !ok {
				t.Fatal("fixture: the registry offers no shell")
			}
			if got := strings.Count(shell.Description(), linuxDetachedDescription); got != 1 {
				t.Errorf("root %v, sandbox off %v: the named limit is said %d times, want once: %q", root, off, got, shell.Description())
			}
		}
	}
}
