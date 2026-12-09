package tools

import (
	"runtime"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
	"github.com/aiii-dot-id/aii-os/internal/hostcap"
)

func TestTheShellsDefinitionSaysMacOSsNamedLimitWithTheSandboxOffToo(t *testing.T) {
	limit := "can outlive the command's time limit, a stop and SAFE. If you start one, end it yourself."
	wall := "Commands run behind the operating system's wall"
	r := NewRegistry(t.TempDir(), firewall.DefaultPolicy(), Timeouts{})
	if !hostcap.Can(hostcap.Shell).Available {

		for _, d := range r.ToolDefinitionsIn(64, false) {
			if d.Function.Name == "shell" {
				t.Fatalf("a host with no shell offers one: %q", d.Function.Description)
			}
		}
		return
	}
	for _, off := range []bool{false, true} {
		r.SetSandboxOff(off)
		desc := shellDefDescription(t, r, false)
		if runtime.GOOS == "darwin" {
			if !strings.Contains(desc, limit) {
				t.Errorf("sandbox off=%v: the shell's definition on a Mac lacks the named limit: %q", off, desc)
			}
			if strings.Contains(desc, wall) == off {
				t.Errorf("sandbox off=%v: the wall's sentence must stand only while the sandbox is on: %q", off, desc)
			}
		} else if strings.Contains(desc, limit) {
			t.Errorf("sandbox off=%v: off a Mac the definition carries macOS's named limit: %q", off, desc)
		}
	}
}
