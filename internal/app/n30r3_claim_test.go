package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
	"github.com/aiii-dot-id/aii-os/internal/continuity"
	"github.com/aiii-dot-id/aii-os/internal/firewall"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

type n30r3Seam interface {
	closeDataDirToOthersWith(ledgerDir string, kept, existing func(string) (string, error))
}

func n30r3Home(t *testing.T) (base, home, data string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home = filepath.Join(base, "home")
	data = filepath.Join(home, "data")
	if err := os.MkdirAll(data, 0o700); err != nil {
		t.Fatal(err)
	}
	return base, home, data
}

func n30r3Config(home, ledgerDir, dbDir string) *Config {
	cfg := defaultConfig()
	cfg.SourcePath = filepath.Join(home, "config.json")
	cfg.Logs.Dir = filepath.Join(home, "log")
	cfg.Identity.KeyPath = filepath.Join(ledgerDir, "identity.sec")
	cfg.Identity.LedgerPath = filepath.Join(ledgerDir, "ledger.jsonl")
	cfg.Identity.DBPath = filepath.Join(dbDir, "aii.db")
	return cfg
}

const n30r3S2 = "was not checked or closed to other accounts by this start"

func TestN30R3OneFailedResolutionIsNoProofThatTheRecordFolderIsTheDataFolder(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(base, "other")
	if err := atomicfile.LinkDir(home, other); err != nil {
		t.Fatalf("the link %s to %s was not made, so nothing below is a test of N30 r3-1: %v", other, home, err)
	}

	standard := filepath.Join(home, "data")
	ledgerDir := filepath.Join(other, "data")
	_, lerr := firewall.ResolveExisting(ledgerDir)
	_, serr := firewall.ResolveExisting(standard)
	fl, fs := firewall.ResolvePath(ledgerDir), firewall.ResolvePath(standard)
	t.Logf("FIXTURE names: record %q, data %q; firewall.ResolveExisting errors: %v, %v; firewall.ResolvePath: %q, %q", ledgerDir, standard, lerr, serr, fl, fs)
	if ledgerDir == standard || lerr == nil || serr == nil || fl != fs {
		t.Fatalf("FIXTURE: two unequal names with one fallback result were not made; nothing below is a test of N30 r3-1")
	}
	kept := func(dir string) (string, error) { return filepath.Abs(dir) }
	run := func(t *testing.T, existing func(string) (string, error)) *logsink.Capture {
		t.Helper()
		a := New(n30r3Config(home, ledgerDir, ledgerDir))
		seam, ok := any(a).(n30r3Seam)
		if !ok {
			t.Skip("NOT A RESULT: this tree has no closeDataDirToOthersWith (it is r2 or older), so its start cannot be given a resolver that fails")
		}
		logs := logsink.CaptureForTest(t)
		seam.closeDataDirToOthersWith(ledgerDir, kept, existing)
		t.Logf("the start said (%d bytes): %q", len(logs.String()), logs.String())
		return logs
	}
	t.Run("control_both_names_opened_and_one_folder_found_is_said", func(t *testing.T) {
		logs := run(t, func(string) (string, error) { return standard, nil })
		if !logs.Contains(n30r3S2) {
			t.Fatalf("CONTROL: with both names opened and one folder found the start did not say the record folder is the data folder under another name; the row below would prove nothing")
		}
	})
	t.Run("one_failed_full_resolution_is_not_said", func(t *testing.T) {
		calls := 0
		logs := run(t, func(name string) (string, error) {
			calls++
			if name == ledgerDir {
				return "", errors.New("the full name could not be read (the test's resolver)")
			}
			return standard, nil
		})
		if calls == 0 {
			t.Errorf("N30 r3-1: the start never asked the resolver it was given; it decided by something else")
		}
		if logs.Contains(n30r3S2) {
			t.Fatalf("N30 r3-1: A START SAID THE RECORD FOLDER IS THE DATA FOLDER UNDER ANOTHER NAME WITHOUT OPENING BOTH NAMES: %s could not be resolved, and only firewall.ResolvePath's fallback (%s) agrees with %s", ledgerDir, fl, standard)
		}
	})
}

func TestN30R3TheJunctionRemedyNamesOnlyTheSettingsThatNameTheFolderThroughIt(t *testing.T) {
	start := func(t *testing.T, db string) (said string, logs *logsink.Capture) {
		t.Helper()
		base, home, data := n30r3Home(t)
		record := filepath.Join(base, "record")
		if err := atomicfile.LinkDir(data, record); err != nil {
			t.Fatalf("the link %s to %s was not made, so nothing below is a test of N30 r3-3: %v", record, data, err)
		}
		elsewhere := filepath.Join(base, "elsewhere")
		if err := os.Mkdir(elsewhere, 0o700); err != nil {
			t.Fatal(err)
		}
		dbDir := map[string]string{"through": record, "own": data, "elsewhere": elsewhere}[db]
		a := New(n30r3Config(home, record, dbDir))
		logs = logsink.CaptureForTest(t)
		if runtime.GOOS == "windows" {
			a.closeDataDirToOthers(record)
		} else if seam, ok := any(a).(n30r3Seam); ok {
			seam.closeDataDirToOthersWith(record, func(dir string) (string, error) { return filepath.Abs(dir) }, firewall.ResolveExisting)
		} else {
			t.Skip("NOT A RESULT: off Windows a start follows the link before it compares, and this tree has no closeDataDirToOthersWith (it is r2 or older) to keep the link's name")
		}
		t.Logf("db_path's folder: %s (%s); the start said:\n%s", dbDir, db, logs.String())
		if !logs.Contains(n30r3S2) || !logs.Contains(data) {
			t.Fatalf("CONTROL: the start did not say that the record folder %s is the data folder %s under another name; nothing below is a test of the remedy", record, data)
		}
		return logs.String(), logs
	}
	const both = "To fix it, change ledger_path and db_path in the configuration"
	const ledgerOnly = "To fix it, change ledger_path in the configuration"
	t.Run("ledger_and_database_both_named_through_the_link", func(t *testing.T) {
		if _, logs := start(t, "through"); !logs.Contains(both) {
			t.Fatalf("N30 r3-3: both settings name the folder through the link, and the remedy does not say %q", both)
		}
	})
	for _, db := range []string{"elsewhere", "own"} {
		t.Run("ledger_through_the_link_and_the_database_"+map[string]string{"elsewhere": "in_another_folder", "own": "by_the_folders_own_path"}[db], func(t *testing.T) {
			_, logs := start(t, db)
			if logs.Contains("db_path") {
				t.Errorf("N30 r3-3: THE REMEDY NAMES db_path, WHICH DOES NOT NAME THE DATA FOLDER THROUGH THE LINK")
			}
			if !logs.Contains(ledgerOnly) {
				t.Errorf("N30 r3-3: the remedy does not say %q", ledgerOnly)
			}
		})
	}
}

func TestN30R3TheStartKnowsTheRedirectedRefusalByItsClassNotItsWords(t *testing.T) {

	isS3 := func(logs *logsink.Capture) bool {
		return logs.Contains("No backup can be written for this identity, because") || logs.Contains("until that is fixed; then start the identity again")
	}
	start := func(t *testing.T, answer func(string) (bool, string, error)) *logsink.Capture {
		t.Helper()
		_, home, data := n30r3Home(t)
		cfg := n30r3Config(home, data, data)
		a := New(cfg)
		real := dataDirAccepted
		dataDirAccepted = answer
		t.Cleanup(func() { dataDirAccepted = real })
		logs := logsink.CaptureForTest(t)
		claimForTest(t, a, cfg)
		t.Logf("the start said:\n%s", logs.String())
		return logs
	}
	t.Run("of_the_class_with_other_words_is_said_as_redirected", func(t *testing.T) {
		const words = "a refusal that begins with words of its own"
		logs := start(t, func(string) (bool, string, error) {
			return false, "", fmt.Errorf(words+": %w", continuity.ErrDataDirRedirected)
		})
		if !isS3(logs) {
			t.Fatalf("N30 r3-5: A REFUSAL OF THE REDIRECTED CLASS WAS NOT SAID AS ONE, BECAUSE ITS WORDS BEGIN DIFFERENTLY")
		}
		if !logs.Contains(words) {
			t.Errorf("N30 r3-5: the start did not say the refusal's own words")
		}
	})
	t.Run("the_refusals_first_words_without_the_class_is_not", func(t *testing.T) {
		logs := start(t, func(string) (bool, string, error) {
			return false, "the private data directory is redirected: these are only the words, from a reason of another kind.", nil
		})
		if isS3(logs) {
			t.Fatalf("N30 r3-5: A REASON THAT ONLY BEGINS WITH THE REFUSAL'S WORDS WAS SAID AS THE REDIRECTED REFUSAL")
		}
		if !logs.Contains("these are only the words") {
			t.Errorf("N30 r3-5: the guard's reason was not said at all")
		}
	})
}

func TestN30R3AStartSaysTheRuledWordsWholeOfADataFolderThatIsALink(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, real := filepath.Join(base, "home"), filepath.Join(base, "the-folder-itself")
	for _, dir := range []string{home, real} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	data := filepath.Join(home, "data")
	if err := atomicfile.LinkDir(real, data); err != nil {
		t.Fatalf("the link %s to %s was not made, so nothing below is a test of N30 r3: %v", data, real, err)
	}
	cfg := n30r3Config(home, data, data)
	a := New(cfg)
	logs := logsink.CaptureForTest(t)
	claimForTest(t, a, cfg)
	want := "No backup can be written for this identity, because the identity's data folder " + data + " is redirected: it leads to " + real + ". Backups are written only into a data folder that is a real folder at its own name. To fix it, with the identity stopped, make " + data + " itself a real folder instead of a link or junction, then start the identity again."
	t.Logf("the start said:\n%s", logs.String())
	if !logs.Contains(want) {
		t.Fatalf("N30 r3-2, r3-6: A START DID NOT SAY THE RULED WORDS WHOLE; wanted:\n%s", want)
	}
	if logs.Contains("where this installation's folder is set") {
		t.Errorf("N30 r3-2: the start still names a setting no operator can find")
	}
}
