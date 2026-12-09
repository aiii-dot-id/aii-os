package dashboard

import (
	"strings"
	"testing"
)

func TestTheUIPolicyAllowsTheVoiceItPlays(t *testing.T) {
	if !strings.Contains(uiCSP, "media-src") || !strings.Contains(uiCSP, "blob:") {
		t.Fatalf("uiCSP does not admit the audio the page plays: %s", uiCSP)
	}
}
