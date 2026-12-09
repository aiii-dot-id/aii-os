//go:build linux && !android

package tools

import (
	"strings"
	"testing"
)

func TestOnLinuxTheDescriptionSaysTheNamedLimitForEveryAccount(t *testing.T) {
	prev := shellAccountRoot
	t.Cleanup(func() { shellAccountRoot = prev })
	for _, root := range []bool{true, false} {
		shellAccountRoot = func() bool { return root }
		desc := (&ShellTool{}).Description()
		if strings.Count(desc, linuxDetachedDescription) != 1 {
			t.Errorf("root %v: the named limit is not said exactly once: %q", root, desc)
		}
		if walled := strings.Contains(desc, shellWallSentenceLinux); walled == root {
			t.Errorf("root %v: the wall's sentence is said %v: %q", root, walled, desc)
		}
		if !root && strings.Index(desc, shellWallSentenceLinux) > strings.Index(desc, linuxDetachedDescription) {
			t.Errorf("the named limit comes before the wall's sentence: %q", desc)
		}
	}
}
