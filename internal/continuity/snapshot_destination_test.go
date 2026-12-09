package continuity

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/fileperm"
)

func TestTheBackupGuardIsAskedOfTheDataFolderAsItStands(t *testing.T) {
	data := filepath.Join(t.TempDir(), "data")
	if err := fileperm.MkdirOwnerOnly(data); err != nil {
		t.Fatal(err)
	}
	if ok, why, err := DataDirAcceptedForBackups(data); err != nil || !ok {
		t.Fatalf("a closed data folder: ok=%v why=%q err=%v", ok, why, err)
	}
	if err := fileperm.MkdirOwnerOnly(filepath.Join(data, BackupsDirName)); err != nil {
		t.Fatal(err)
	}
	if ok, why, err := DataDirAcceptedForBackups(data); err != nil || !ok {
		t.Fatalf("a closed data folder with a closed backups folder: ok=%v why=%q err=%v", ok, why, err)
	}
	if runtime.GOOS == "windows" {
		return
	}
	open := filepath.Join(t.TempDir(), "data")
	if err := os.Mkdir(open, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(open, 0o750); err != nil {
		t.Fatal(err)
	}
	if ok, why, err := DataDirAcceptedForBackups(open); err != nil || ok || why == "" {
		t.Fatalf("an open data folder: ok=%v why=%q err=%v; want a refusal with its reason", ok, why, err)
	}
}

func TestABackupsEntryThatIsNotAFolderIsRefusedAsTheWriterRefusesIt(t *testing.T) {
	closedData := func(t *testing.T) string {
		data := filepath.Join(t.TempDir(), "data")
		if err := fileperm.MkdirOwnerOnly(data); err != nil {
			t.Fatal(err)
		}
		return data
	}
	cases := []struct {
		name string
		make func(t *testing.T, data, backups string)
	}{
		{"a file", func(t *testing.T, data, backups string) {
			if err := os.WriteFile(backups, []byte("not a folder"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"a link to a closed folder", func(t *testing.T, data, backups string) {
			target := filepath.Join(filepath.Dir(data), "elsewhere")
			if err := fileperm.MkdirOwnerOnly(target); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, backups); err != nil {
				t.Skipf("no link can be made here: %v", err)
			}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			data := closedData(t)
			backups := filepath.Join(data, BackupsDirName)
			c.make(t, data, backups)
			if err := backupsDirShape(data, backups); !errors.Is(err, errBackupsNotADirectory) {
				t.Fatalf("control: the writer's shape check gave %v; want errBackupsNotADirectory", err)
			}
			ok, why, err := DataDirAcceptedForBackups(data)
			if err != nil || ok || !strings.Contains(why, "a link or a file") {
				t.Fatalf("THE STARTUP WOULD SAY BACKUPS WORK WHERE THE WRITER REFUSES: ok=%v why=%q err=%v", ok, why, err)
			}
		})
	}
}
