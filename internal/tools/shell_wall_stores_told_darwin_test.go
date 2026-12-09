//go:build darwin && !ios

package tools

import (
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

func TestDarwinTheOperatorsLogSaysOnceWhyTheStoresRefuseTheShell(t *testing.T) {
	storesToldFresh(t)
	log := logsink.CaptureForTest(t)
	const variable = "AZURE_CONFIG_DIR"
	t.Setenv(variable, "relative-n22-decoy")
	for call := 1; call <= 2; call++ {
		_, _, err := behindWall(t.TempDir(), shellWall{boundary: true}, "/bin/sh", []string{"-c", "true"})
		if err == nil || !strings.Contains(err.Error(), variable) {
			t.Fatalf("call %d: the wall must refuse, naming %s: %v", call, variable, err)
		}
	}
	var naming []string
	for _, line := range log.Lines() {
		if strings.Contains(line, variable) {
			naming = append(naming, line)
		}
	}
	t.Logf("the operator's log after two refusals holds %d line(s) naming %s: %q", len(naming), variable, naming)
	if len(naming) != 1 {
		t.Fatalf("N22 (f): after two refusals the operator's log must hold one line naming %s, and holds %d", variable, len(naming))
	}
}
