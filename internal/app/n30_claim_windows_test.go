//go:build windows

package app

import (
	"path/filepath"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
	"github.com/aiii-dot-id/aii-os/internal/fileperm"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

func TestN30EAStartDoesNotSilentlySkipClosingADataFolderBehindAJunction(t *testing.T) {
	cfg, data := openDataHome(t)
	record := filepath.Join(t.TempDir(), "record-junction")
	if err := atomicfile.LinkDir(data, record); err != nil {
		t.Fatalf("the junction %s to %s was not made, so nothing below is a test of N30 e: %v", record, data, err)
	}
	cfg.Identity.KeyPath = filepath.Join(record, "identity.sec")
	cfg.Identity.LedgerPath = filepath.Join(record, "ledger.jsonl")
	cfg.Identity.DBPath = filepath.Join(record, "aii.db")
	a := New(cfg)
	logs := logsink.CaptureForTest(t)
	claimForTest(t, a, cfg)

	closed, err := fileperm.IsOwnerOnlyDir(data)
	if err != nil {
		t.Fatalf("the data folder could not be read back: %v", err)
	}

	said := logs.Contains("was not checked or closed to other accounts by this start") && logs.Contains(data)
	t.Logf("the data folder %s reads closed to other accounts: %v; the start said it was not closed: %v", data, closed, said)
	if !closed && !said {
		t.Fatalf("N30 e: A START SILENTLY SKIPPED CLOSING THE DATA FOLDER: the record folder %s is a junction to the data folder %s, which is still open to other accounts, and the start said nothing of it:\n%s", record, data, logs.String())
	}
}
