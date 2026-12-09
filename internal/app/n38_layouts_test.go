package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
	"github.com/aiii-dot-id/aii-os/internal/install"
)

func TestN38r2TheProofsDirectoryIsKeptOnEveryLayout(t *testing.T) {
	for _, layout := range []string{"L0-stock", "L1-vault", "L2-top", "L3-outside", "L4-data-link"} {
		t.Run(layout, func(t *testing.T) {
			slot := t.TempDir()
			elsewhere := t.TempDir()
			ledgerDir := filepath.Join(slot, "data")
			switch layout {
			case "L1-vault":
				ledgerDir = filepath.Join(slot, "vault")
			case "L2-top":
				ledgerDir = slot
			case "L3-outside":
				ledgerDir = elsewhere
			case "L4-data-link":
				if err := os.Symlink(elsewhere, filepath.Join(slot, "data")); err != nil {
					t.Skipf("no symlink here: %v", err)
				}
			}
			if err := os.MkdirAll(ledgerDir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(slot, "data"), 0o700); err != nil {
				t.Fatal(err)
			}
			cfg := defaultConfig()
			cfg.SourcePath = filepath.Join(slot, "config", "config.json")
			cfg.Identity.LedgerPath = filepath.Join(ledgerDir, "ledger.jsonl")
			cfg.Identity.DBPath = filepath.Join(ledgerDir, "aii.db")
			cfg.Identity.KeyPath = filepath.Join(ledgerDir, "identity.sec")
			proof := realPath(install.ServingKeyPath(slot))
			holds := func(rules []*firewall.Rule) string {
				for _, r := range rules {
					if r.Enforced && inside(r.Path, proof) {
						return r.ID
					}
				}
				return ""
			}
			if id := holds(substratePlaces(*cfg, slot)); id == "" {
				t.Errorf("N38 r2-1 %s: no enforced place of the floor holds the proof %s", layout, proof)
			}
			if id := holds(substrateObjects(*cfg, slot)); id == "" {
				t.Errorf("N38 r2-1 %s: no enforced object of the Linux wall holds the proof %s", layout, proof)
			}
			for _, r := range substratePlaces(*cfg, slot) {
				if r.Enforced && inside(r.Path, realPath(slot)) {
					t.Errorf("N38 r2-1 %s: %s closes the whole home %s", layout, r.ID, r.Path)
				}
			}
		})
	}
}
