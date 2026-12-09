package continuity

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
	"github.com/aiii-dot-id/aii-os/internal/fileperm"
)

func TestN30R5ADataFolderBelowALinkedFolderIsNotRefusedAsRedirected(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "real", "home")
	data := filepath.Join(home, "data")
	if err := fileperm.MkdirOwnerOnlyIfAbsent(data); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ledger.jsonl", "aii.db"} {
		if err := os.WriteFile(filepath.Join(data, name), []byte("N30 r5 decoy\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	above := filepath.Join(base, "home-link")
	if err := atomicfile.LinkDir(home, above); err != nil {
		t.Fatalf("FIXTURE: the link %s to %s was not made, so nothing below is a test of N30 r5: %v", above, home, err)
	}
	atData := filepath.Join(base, "data-link")
	if err := atomicfile.LinkDir(data, atData); err != nil {
		t.Fatalf("FIXTURE: the link %s to %s was not made, so nothing below is a test of N30 r5: %v", atData, data, err)
	}
	rt := New(Wires{Active: func(id Identity) Identity { return id }})
	writer := func(dir string) (string, error) {
		cfg := Settings{PrivateDataDir: dir, Identity: Identity{
			LedgerPath: filepath.Join(dir, "ledger.jsonl"),
			DBPath:     filepath.Join(dir, "aii.db"),
		}}
		return rt.snapshotLayoutPaths(cfg, filepath.Join(dir, BackupsDirName))
	}

	t.Run("control_the_folder_by_its_own_path_is_accepted", func(t *testing.T) {
		if root, err := writer(data); err != nil || root != data {
			t.Fatalf("CONTROL: the writer refused %s, a folder with no link in its path (root %q, %v): the row below would prove nothing", data, root, err)
		}
		if ok, why, err := DataDirAcceptedForBackups(data); err != nil || !ok {
			t.Fatalf("CONTROL: the start's answer refused %s (%v, %q, %v): the row below would prove nothing", data, ok, why, err)
		}
	})
	t.Run("control_a_link_at_the_data_folder_itself_is_still_refused_as_redirected", func(t *testing.T) {
		_, werr := writer(atData)
		ok, why, err := DataDirAcceptedForBackups(atData)
		if werr == nil || !errors.Is(werr, ErrDataDirRedirected) || ok || !errors.Is(err, ErrDataDirRedirected) {
			t.Fatalf("CONTROL: a data folder whose own name is a link was not refused as redirected by both: writer %v; start ok=%v why=%q err=%v", werr, ok, why, err)
		}
	})
	t.Run("a_folder_below_a_link_is_accepted_by_its_name", func(t *testing.T) {
		name := filepath.Join(above, "data")
		root, werr := writer(name)
		ok, why, err := DataDirAcceptedForBackups(name)
		t.Logf("the writer: root=%q err=%v", root, werr)
		t.Logf("the start's answer: ok=%v why=%q err=%v", ok, why, err)
		if werr != nil || root != name {
			t.Errorf("N30 r5: THE BACKUP WRITER REFUSED A DATA FOLDER ONLY BECAUSE A FOLDER ABOVE IT IS REACHED THROUGH A LINK: %s (it is %s): %v", name, data, werr)
		}
		if err != nil || !ok {
			t.Errorf("N30 r5: THE START'S ANSWER REFUSED A DATA FOLDER ONLY BECAUSE A FOLDER ABOVE IT IS REACHED THROUGH A LINK: %s: ok=%v why=%q err=%v", name, ok, why, err)
		}
	})
}
