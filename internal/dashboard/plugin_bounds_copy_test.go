package dashboard

import (
	"strings"
	"testing"
)

func TestTechnicalLimitsCopyNamesFixedRestartAndRetryBounds(t *testing.T) {
	var hint string
	for _, w := range pageWords(t) {
		if w.file == "settings-technical-forms.js" && w.key == "pluginRestartsHint" {
			hint = w.text
			break
		}
	}
	if hint == "" {
		t.Fatal("pluginRestartsHint not found in settings-technical-forms.js")
	}
	for _, want := range []string{"250ms", "8s", "10m", "30s", "jittered", "window", "deadline", "card"} {
		if !strings.Contains(hint, want) {
			t.Errorf("pluginRestartsHint %q missing %q", hint, want)
		}
	}
	if n := len(strings.Fields(hint)); n > 25 {
		t.Errorf("pluginRestartsHint has %d words, want <= 25 (TestWordsMeetTheStandard)", n)
	}
}
