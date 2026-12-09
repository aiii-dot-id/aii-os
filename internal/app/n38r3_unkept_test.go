package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/install"
)

func TestN38r3TheUnkeptNoteIsDerivedPerCase(t *testing.T) {
	cause := errors.New("permission denied")
	for _, c := range []string{"old-key", "no-old-key"} {
		t.Run(c, func(t *testing.T) {
			slot := t.TempDir()
			old := filepath.Join(slot, install.ServingKeyName)
			if c == "old-key" {
				if err := os.WriteFile(old, []byte("x\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			page, logged := servingUnkeptWords(slot, cause)
			t.Logf("N38_WORDS r3-4 %s page %q", c, page)
			older := strings.Contains(page, "from before the update") && strings.Contains(page, old)
			other := strings.Contains(page, "another program holds the port")
			if c == "old-key" && (!older || other) {
				t.Errorf("N38 r3-4 old-key: the note does not say an older aii may be running at %s: %q", old, page)
			}
			if c == "no-old-key" && (older || !other) {
				t.Errorf("N38 r3-4 no-old-key: the note does not say another program holds the port: %q", page)
			}
			if strings.Contains(page, cause.Error()) || !strings.Contains(logged, cause.Error()) {
				t.Errorf("N38 r3-4 %s: the reason belongs in the log line only: page %q log %q", c, page, logged)
			}
		})
	}
}
