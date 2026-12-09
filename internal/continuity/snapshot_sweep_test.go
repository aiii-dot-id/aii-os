package continuity

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBootSweepPreservesEntriesOutsideTheValidatedLayout(t *testing.T) {
	for _, layout := range []string{"split", "redirected-parent", "unproven-root"} {
		t.Run(layout, func(t *testing.T) {
			sub := ""
			if layout == "split" {
				sub = "other"
			}
			a, data, _ := maintAppWithDatabaseIn(t, sub)
			cfg := a.configSnapshot()
			if layout == "redirected-parent" {
				alias := filepath.Join(t.TempDir(), "home")
				if err := os.Symlink(data, alias); err != nil {
					t.Skipf("directory symlinks unavailable: %v", err)
				}
				cfg.PrivateDataDir = alias
				cfg.Identity.DBPath = filepath.Join(alias, "aii.db")
				cfg.Identity.LedgerPath = filepath.Join(alias, "ledger.jsonl")
				a.continuity.w.Active = func(id Identity) Identity { return id }
			}
			if layout == "unproven-root" {
				cfg.PrivateDataDir = ""
			}
			dir := a.backupsDir(cfg)
			paths := []string{filepath.Join(dir, ".snapshot-42.tmp"), filepath.Join(data, ".aii-snapshot-clear-43.tmp")}
			for _, p := range paths {
				if err := os.MkdirAll(p, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(p, "marker"), []byte("keep"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			a.continuity.SweepSnapshotDebrisAtBoot(cfg)
			for _, p := range paths {
				if b, err := os.ReadFile(filepath.Join(p, "marker")); err != nil || string(b) != "keep" {
					t.Errorf("%s: lost marker, %v", p, err)
				}
			}
		})
	}
}

func TestBootSweepRemovesOnlyWriterDebrisOfTheExpectedType(t *testing.T) {
	a, _, _ := maintApp(t)
	cfg := a.configSnapshot()
	dir := a.backupsDir(cfg)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name              string
		directory, remove bool
	}{
		{".snapshot-81.tmp", true, true}, {".snapshot-verify-82.tmp", true, true}, {".snapshot-sign-83.tmp", true, true},
		{".snapshot-seal-84.tmp", true, true}, {".snapshot-85.tar.age.tmp", false, true},
		{".snapshot-archive", true, false}, {".snapshot-verify-notes.tmp", true, false},
		{".snapshot-replaced-88.tmp", true, false},
		{".snapshot-86.tmp", false, false}, {".snapshot-87.tar.age.tmp", true, false},
	}
	for _, tc := range cases {
		p := filepath.Join(dir, tc.name)
		var err error
		if tc.directory {
			err = os.Mkdir(p, 0700)
		} else {
			err = os.WriteFile(p, []byte("fixture"), 0600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	a.continuity.SweepSnapshotDebrisAtBoot(cfg)
	for _, tc := range cases {
		_, err := os.Lstat(filepath.Join(dir, tc.name))
		if tc.remove && !os.IsNotExist(err) {
			t.Errorf("known writer debris %s remained: %v", tc.name, err)
		}
		if !tc.remove && err != nil {
			t.Errorf("unowned or recovery entry %s was lost: %v", tc.name, err)
		}
	}
}
