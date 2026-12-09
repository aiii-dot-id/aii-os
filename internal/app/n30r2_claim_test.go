package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

func TestN30R2AStartSaysTheBackupWritersRefusalOfADataFolderThatIsALink(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	start := func(t *testing.T, linked bool) (data string, logs *logsink.Capture) {
		t.Helper()
		home := filepath.Join(base, t.Name(), "home")
		if err := os.MkdirAll(home, 0o700); err != nil {
			t.Fatal(err)
		}
		data = filepath.Join(home, "data")
		if linked {
			real := filepath.Join(base, t.Name(), "elsewhere")
			if err := os.MkdirAll(real, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := atomicfile.LinkDir(real, data); err != nil {
				t.Fatalf("the link %s to %s was not made, so nothing below is a test of N30 r2: %v", data, real, err)
			}
		} else if err := os.Mkdir(data, 0o700); err != nil {
			t.Fatal(err)
		}
		cfg := defaultConfig()
		cfg.SourcePath = filepath.Join(home, "config.json")
		cfg.Logs.Dir = filepath.Join(home, "log")
		cfg.Identity.KeyPath = filepath.Join(data, "identity.sec")
		cfg.Identity.LedgerPath = filepath.Join(data, "ledger.jsonl")
		cfg.Identity.DBPath = filepath.Join(data, "aii.db")
		a := New(cfg)
		logs = logsink.CaptureForTest(t)
		claimForTest(t, a, cfg)
		return data, logs
	}

	const refusal = "is redirected: it leads to"
	accepts := []string{"backups are written into it", "backups can be written into it again"}
	t.Run("control_a_data_folder_named_by_its_own_path", func(t *testing.T) {
		data, logs := start(t, false)
		if logs.Contains(refusal) {
			t.Fatalf("CONTROL: a start said that %s, a folder named by its own path, is redirected:\n%s", data, logs.String())
		}
	})
	t.Run("the_data_folder_is_a_link_and_the_record_is_named_through_it", func(t *testing.T) {
		data, logs := start(t, true)
		t.Logf("the start said:\n%s", logs.String())
		for _, words := range accepts {
			if logs.Contains(words) {
				t.Errorf("N30 r2 1: A START SAID BACKUPS ARE WRITTEN INTO A DATA FOLDER THE BACKUP WRITER REFUSES (%q): %s", words, data)
			}
		}
		if !logs.Contains(refusal) || !logs.Contains(data) {
			t.Fatalf("N30 r2 1: A START DID NOT SAY THAT NO BACKUP IS WRITTEN INTO A DATA FOLDER THAT IS A LINK: %s", data)
		}
	})
}
