package continuity

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestASetAsideRootHeldByAFileIsNeverAnEmptyList(t *testing.T) {
	windowsAnswer := func(p string) ([]os.DirEntry, error) {
		if st, err := os.Lstat(p); err == nil && !st.IsDir() {
			return nil, &fs.PathError{Op: "readdir", Path: p, Err: fs.ErrNotExist}
		}
		return os.ReadDir(p)
	}
	for _, listing := range []struct {
		name string
		read func(string) ([]os.DirEntry, error)
	}{{"windows_answer", windowsAnswer}, {"this_system", os.ReadDir}} {
		t.Run(listing.name, func(t *testing.T) {
			defer func(was func(string) ([]os.DirEntry, error)) { readSetAsideDir = was }(readSetAsideDir)
			readSetAsideDir = listing.read

			held := t.TempDir()
			if err := os.WriteFile(filepath.Join(held, setAsideDirName), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if set, err := SetAsideIn(held); err == nil {
				t.Fatalf("SetAsideIn: a file at the set-aside root read as %q kept aside and no error", set)
			} else if listing.name == "windows_answer" && !strings.Contains(err.Error(), "does not list as a folder") {
				t.Fatalf("SetAsideIn: the refusal does not say what is there: %v", err)
			}
			var cfg Settings
			cfg.Identity.LedgerPath = filepath.Join(held, "ledger.jsonl")
			if sets, err := readSetAsideSets(cfg); err == nil {
				t.Fatalf("readSetAsideSets: a file at the set-aside root read as %d sets and no error", len(sets))
			}

			absent := t.TempDir()
			if set, err := SetAsideIn(absent); err != nil || set != "" {
				t.Fatalf("SetAsideIn: an absent root is no set, got %q and %v", set, err)
			}
			cfg.Identity.LedgerPath = filepath.Join(absent, "ledger.jsonl")
			if sets, err := readSetAsideSets(cfg); err != nil || len(sets) != 0 {
				t.Fatalf("readSetAsideSets: an absent root is an empty list, got %d sets and %v", len(sets), err)
			}
		})
	}
}
