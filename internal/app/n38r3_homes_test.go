package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
	"github.com/aiii-dot-id/aii-os/internal/install"
)

func TestN38r3TheProofIsKeptForEveryHome(t *testing.T) {
	for _, c := range []string{"D1", "H1", "H2", "H2s", "H3", "LH"} {
		t.Run(c, func(t *testing.T) {
			slot := t.TempDir()
			elsewhere := t.TempDir()
			outHome := t.TempDir()
			if c == "D1" {
				if err := os.Symlink(elsewhere, filepath.Join(slot, "data")); err != nil {
					t.Skipf("no symlink here: %v", err)
				}
			}
			if err := os.MkdirAll(filepath.Join(slot, "data", "work"), 0o700); err != nil {
				t.Fatal(err)
			}
			ledgerDir := filepath.Join(slot, "data")
			home := slot
			switch c {
			case "H1":
				home = outHome
			case "H2":
				home = filepath.Join(slot, "data")
			case "H2s":
				home = filepath.Join(slot, "data", "work")
			case "H3":
				home, ledgerDir = filepath.Join(slot, "data"), elsewhere
			case "LH":
				home, ledgerDir = outHome, elsewhere
			}
			cfg := defaultConfig()
			cfg.SourcePath = filepath.Join(slot, "config", "config.json")
			cfg.Identity.LedgerPath = filepath.Join(ledgerDir, "ledger.jsonl")
			cfg.Identity.DBPath = filepath.Join(ledgerDir, "aii.db")
			cfg.Identity.KeyPath = filepath.Join(ledgerDir, "identity.sec")
			cfg.Tools.CWD = home
			proof := realPath(install.ServingKeyPath(slot))
			holds := func(rules []*firewall.Rule) string {
				for _, r := range rules {
					if r.Enforced && inside(r.Path, proof) {
						return r.ID
					}
				}
				return ""
			}
			if id := holds(substratePlaces(*cfg, home)); id == "" {
				t.Errorf("N38 r3-2 %s: no enforced place of the floor holds the proof %s (home %s)", c, proof, home)
			}
			if id := holds(substrateObjects(*cfg, home)); id == "" {
				t.Errorf("N38 r3-2 %s: no enforced object of the Linux wall holds the proof %s (home %s)", c, proof, home)
			}
			for _, r := range substratePlaces(*cfg, home) {
				if r.Enforced && inside(r.Path, realPath(home)) {
					t.Errorf("N38 r3-2 %s: %s closes the whole home %s", c, r.ID, r.Path)
				}
			}
		})
	}
}
