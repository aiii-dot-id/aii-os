package app

import (
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/llm"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

func TestTheFallbackSaysWhatIsTrueOfTheWindow(t *testing.T) {
	buf := logsink.CaptureForTest(t)
	for _, c := range []struct {
		name  string
		entry providerEntry
		says  []string
		not   string
	}{
		{"no window known", providerEntry{Name: "dark"}, []string{`provider "dark" declares no context_length and none was discovered`}, "leaves no room"},
		{"a known window too small for its reserves", providerEntry{Name: "small", ContextLength: 9000, MaxOutputTokens: 8192},
			[]string{`provider "small" has a known context_length of 9000`, "output reserve of 8192", "the margin of", "max_output_tokens"}, "declares no context_length"},
	} {
		buf.Reset()
		budget, source := promptBudgetFor(c.entry, 0)
		if budget != llm.DefaultContextBudgetTokens || source != budgetFallback {
			t.Fatalf("rig: %s falls back to the default: %d (%s)", c.name, budget, source)
		}
		out := buf.String()
		for _, s := range c.says {
			if !strings.Contains(out, s) {
				t.Errorf("%s: the fallback line does not say %q: %s", c.name, s, out)
			}
		}
		if strings.Contains(out, c.not) {
			t.Errorf("%s: the fallback line says %q, which is not true of it: %s", c.name, c.not, out)
		}
	}
}
