package genesis_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/fileperm"
	"github.com/aiii-dot-id/aii-os/internal/genesis"
	"github.com/aiii-dot-id/aii-os/internal/genesis/genesistest"
)

func TestBirthCreatesMissingDataDirOwnerOnly(t *testing.T) {
	ancestor := t.TempDir()
	dataDir := filepath.Join(ancestor, "nested", "home", "data")
	root := genesistest.NewRoot(t)
	born, err := genesis.Birth(&genesis.BirthConfig{
		Ring0Bundle: root.Ring0Bundle(t),
		Root:        root.Env,
		KeyPath:     filepath.Join(dataDir, "identity.sec"),
		LedgerPath:  filepath.Join(dataDir, "ledger.jsonl"),
		DBPath:      filepath.Join(dataDir, "aii.db"),
	})
	if err != nil {
		t.Fatalf("Birth: %v", err)
	}
	defer born.Ledger.Close()

	for _, created := range []string{
		filepath.Join(ancestor, "nested"),
		filepath.Join(ancestor, "nested", "home"),
		dataDir,
	} {
		ok, err := fileperm.IsOwnerOnlyDir(created)
		if err != nil || !ok {
			var mode os.FileMode
			if fi, serr := os.Stat(created); serr == nil {
				mode = fi.Mode().Perm()
			}
			t.Fatalf("created directory %s is not owner-only: IsOwnerOnlyDir=(%v, %v), mode=%#o", created, ok, err, mode)
		}
	}
}

func TestBirthCreatesSplitMissingDirsOwnerOnly(t *testing.T) {
	ancestor := t.TempDir()
	root := genesistest.NewRoot(t)
	keyDir := filepath.Join(ancestor, "keys", "deep")
	ledgerDir := filepath.Join(ancestor, "ledger")
	dbDir := filepath.Join(ancestor, "ledger", "db")
	born, err := genesis.Birth(&genesis.BirthConfig{
		Ring0Bundle: root.Ring0Bundle(t),
		Root:        root.Env,
		KeyPath:     filepath.Join(keyDir, "identity.sec"),
		LedgerPath:  filepath.Join(ledgerDir, "ledger.jsonl"),
		DBPath:      filepath.Join(dbDir, "aii.db"),
	})
	if err != nil {
		t.Fatalf("Birth split: %v", err)
	}
	defer born.Ledger.Close()

	for _, created := range []string{
		filepath.Join(ancestor, "keys"),
		keyDir,
		ledgerDir,
		dbDir,
	} {
		ok, err := fileperm.IsOwnerOnlyDir(created)
		if err != nil || !ok {
			t.Fatalf("split created directory %s is not owner-only: (%v, %v)", created, ok, err)
		}
	}
}

func TestBirthRefusesNonDirectoryParent(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := genesistest.NewRoot(t)
	if born, err := genesis.Birth(&genesis.BirthConfig{
		Ring0Bundle: root.Ring0Bundle(t),
		Root:        root.Env,
		KeyPath:     filepath.Join(blocker, "identity.sec"),
		LedgerPath:  filepath.Join(blocker, "ledger.jsonl"),
		DBPath:      filepath.Join(blocker, "aii.db"),
	}); err == nil {
		born.Ledger.Close()
		t.Fatal("expected error when parent path is a regular file")
	}
	if b, err := os.ReadFile(blocker); err != nil || string(b) != "keep" {
		t.Fatalf("blocker file altered: %q, %v", b, err)
	}
}
