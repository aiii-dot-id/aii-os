package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestN38r3ALegacyEntryBesideAnUnrelatedResponderFailsClosedAndSaysMay(t *testing.T) {
	slot := n38Slot(t)
	if err := os.Mkdir(filepath.Join(slot, "serving.key"), 0o700); err != nil {
		t.Fatal(err)
	}
	port := n38Answerer(t, n38Key(t))
	err := WaitServing(port, slot, 0)
	if err == nil {
		t.Fatalf("WaitServing proved the slot from an unrelated responder beside an entry at the old place")
	}
	msg := err.Error()
	t.Logf("N38R3_WORDS %q", strings.ReplaceAll(msg, itoaN38(port), "$PORT"))
	if !strings.Contains(msg, "if that older aii is still running") {
		t.Errorf("N38R3_FAIL the words do not make the restart conditional: %q", msg)
	}
	if strings.Contains(msg, "is from before the update") {
		t.Errorf("N38R3_FAIL the words state as known that an older aii runs, from an Lstat: %q", msg)
	}
}
