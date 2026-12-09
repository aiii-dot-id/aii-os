package app

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/install"
)

func TestN38TheProofLiesInsideTheWalledDataDirectory(t *testing.T) {
	slot := t.TempDir()
	data := identityDataDir(filepath.Join(slot, "data", "ledger.jsonl"))
	key := install.ServingKeyPath(slot)
	rel, err := filepath.Rel(data, key)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		t.Errorf("the proof %s lies outside the walled data directory %s", key, data)
	}
}
