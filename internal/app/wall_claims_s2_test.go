package app

import (
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/ring"
)

func TestRing5LocalFloorReflectsActiveShellWallAndDisablesCleanly(t *testing.T) {
	a, _ := newSwitchApp(t)
	onFact := a.toolReg.ShellWallTurnFact(true)
	offFact := a.toolReg.ShellWallTurnFact(false)
	if onFact == "" {
		t.Fatal("expected a non-empty desktop wall fact for a request that offers the shell, with the sandbox on")
	}
	floor := a.rings.GetContent(ring.Ring5)
	if !strings.Contains(floor, "Your substrate files are protected. These are facts of your architecture — enforced below you, not rules you obey:") {
		t.Fatalf("Ring 5 missing updated intro:\n%s", floor)
	}
	if !strings.Contains(floor, "Your structured file tools reach only your home directory and granted roots; paths outside fail.") {
		t.Fatalf("Ring 5 missing updated structured-file boundary sentence:\n%s", floor)
	}
	aNoShell, _ := newSwitchAppWith(t, func(cfg *Config, _ string) {
		cfg.Tools.Disabled = []string{"shell"}
	})
	for name, f := range map[string]string{"shell on": floor, "shell off": aNoShell.rings.GetContent(ring.Ring5)} {
		for _, fact := range []string{onFact, offFact} {
			for _, line := range strings.Split(fact, "\n") {
				if line != "" && strings.Contains(f, line) {
					t.Errorf("Ring 5 (%s) still carries the wall fact's line %q:\n%s", name, line, f)
				}
			}
		}
		if strings.Contains(f, "Native plugins reach the network") || strings.Contains(f, "native plugins reach the network") {
			t.Errorf("Ring 5 (%s) still carries native plugins' boundary:\n%s", name, f)
		}
	}
}
