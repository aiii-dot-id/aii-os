//go:build windows

package continuity

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
)

func n30Base(t *testing.T) string {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return base
}

func n30Junction(t *testing.T, target, alias string) {
	t.Helper()
	if err := atomicfile.LinkDir(target, alias); err != nil {
		t.Fatalf("the junction %s to %s was not made, so nothing below is a test of N30: %v", alias, target, err)
	}
}

func TestN30BDataFolderReachedThroughAJunctionIsRefusedForSnapshots(t *testing.T) {
	base := n30Base(t)
	elsewhere := filepath.Join(base, "elsewhere")
	data := filepath.Join(elsewhere, "data")
	home := filepath.Join(base, "home")
	for _, d := range []string{data, home} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"ledger.jsonl", "aii.db"} {
		if err := os.WriteFile(filepath.Join(data, name), []byte("N30 decoy\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	atData := filepath.Join(home, "data")
	n30Junction(t, data, atData)
	above := filepath.Join(base, "home-above")
	n30Junction(t, elsewhere, above)

	rt := New(Wires{Active: func(id Identity) Identity { return id }})
	layout := func(dir string) (string, error) {
		cfg := Settings{PrivateDataDir: dir, Identity: Identity{
			LedgerPath: filepath.Join(dir, "ledger.jsonl"),
			DBPath:     filepath.Join(dir, "aii.db"),
		}}
		return rt.snapshotLayoutPaths(cfg, filepath.Join(dir, BackupsDirName))
	}

	t.Run("control_the_folder_by_its_own_path_is_accepted", func(t *testing.T) {
		if root, err := layout(data); err != nil || root != data {
			t.Fatalf("CONTROL: the data folder named by its own path %q was not accepted (root %q, %v): the refusals below would prove nothing, and a folder with no link in its path is being refused", data, root, err)
		}
	})

	t.Run("a_junction_stands_above_the_data_folder_and_is_accepted", func(t *testing.T) {
		dir := filepath.Join(above, "data")
		if root, err := layout(dir); err != nil || root != dir {
			t.Fatalf("N30 r5: A DATA FOLDER BELOW A JUNCTION WAS REFUSED, OR NOT KEPT BY ITS NAME: %q gave root %q, %v", dir, root, err)
		}
	})
	for name, dir := range map[string]string{
		"the_data_folder_is_a_junction": atData,
	} {
		t.Run(name, func(t *testing.T) {
			root, err := layout(dir)
			if err == nil {
				t.Fatalf("N30 b: A DATA FOLDER REACHED THROUGH A JUNCTION WAS ACCEPTED FOR SNAPSHOTS: %q was accepted as %q; it leads to %q", dir, root, data)
			}
			t.Logf("refused with: %v", err)
			if !strings.Contains(err.Error(), "redirected") {
				t.Errorf("N30 b: %q was refused, but not as a redirected data folder: %v", dir, err)
			}
		})
	}
}

func TestN30CRestoreFolderIsTheFolderAJunctionLeadsTo(t *testing.T) {
	base := n30Base(t)
	record := filepath.Join(base, "record")
	if err := os.MkdirAll(filepath.Join(record, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(base, "record-junction")
	n30Junction(t, record, alias)

	t.Run("control_a_folder_with_no_link_keeps_its_name", func(t *testing.T) {
		if got := canonicalDir(record); got != record {
			t.Fatalf("CONTROL: canonicalDir(%q) = %q: a folder with no link in its path changed its name, so the comparisons below would prove nothing", record, got)
		}
	})
	same := func(t *testing.T, what, viaJunction, direct string) {
		t.Helper()
		if got, want := canonicalDir(viaJunction), canonicalDir(direct); got != want {
			t.Errorf("N30 c: %s: canonicalDir(%q) = %q, and the folder it leads to is %q", what, viaJunction, got, want)
		}
	}
	t.Run("the_folder_is_a_junction", func(t *testing.T) {
		same(t, "THE RESTORE'S FOLDER KEPT THE JUNCTION'S NAME", alias, record)
	})
	t.Run("a_junction_above_a_folder_that_is_there", func(t *testing.T) {
		same(t, "A JUNCTION ABOVE THE FOLDER WAS KEPT", filepath.Join(alias, "sub"), filepath.Join(record, "sub"))
	})
	t.Run("a_junction_above_a_folder_that_is_missing", func(t *testing.T) {
		same(t, "A JUNCTION ABOVE A MISSING FOLDER WAS KEPT", filepath.Join(alias, "missing", "deeper"), filepath.Join(record, "missing", "deeper"))
	})
	t.Run("restoreDir_of_a_record_named_through_a_junction", func(t *testing.T) {
		cfg := Settings{Identity: Identity{LedgerPath: filepath.Join(alias, "ledger.jsonl")}}
		if got, want := restoreDir(cfg), canonicalDir(record); got != want {
			t.Errorf("N30 c: THE UNFINISHED-RESTORE FOLDER IS THE JUNCTION'S NAME: restoreDir = %q, and the record's folder is %q", got, want)
		}
	})
	t.Run("one_folder_under_two_names_is_one_folder", func(t *testing.T) {
		cfg := Settings{Identity: Identity{
			LedgerPath: filepath.Join(record, "ledger.jsonl"),
			DBPath:     filepath.Join(alias, "aii.db"),
		}}
		if err := restorable(cfg); err != nil {
			t.Errorf("N30 c: A DATABASE NAMED THROUGH A JUNCTION TO THE RECORD'S OWN FOLDER WAS READ AS ANOTHER FOLDER: %v", err)
		}
	})
	t.Run("a_journal_written_under_the_junctions_name_is_an_alias", func(t *testing.T) {
		aside := filepath.Join(alias, setAsideDirName, "n30-decoy")
		if got, ok := restoreJournalAliasDir(aside, canonicalDir(record)); !ok || got != alias {
			t.Errorf("N30 c: A JOURNAL PATH UNDER THE JUNCTION'S NAME WAS NOT TAKEN AS AN ALIAS OF THE RECORD'S FOLDER: restoreJournalAliasDir(%q, %q) = %q, %v", aside, canonicalDir(record), got, ok)
		}
	})
}
