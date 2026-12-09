//go:build windows

package continuity

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
)

func TestN30R4ASubstDriveDataFolderIsRefusedInTheDriveLetterWords(t *testing.T) {
	base := t.TempDir()
	data := filepath.Join(base, "x", "data")
	if err := os.MkdirAll(data, 0o700); err != nil {
		t.Fatal(err)
	}
	letter := ""
	for l := 'Z'; l >= 'G'; l-- {
		if _, err := os.Stat(string(l) + `:\`); err != nil {
			letter = string(l)
			break
		}
	}
	if letter == "" {
		t.Fatalf("FIXTURE: no free drive letter from G: to Z:; nothing below is a test of N30 r4-1")
	}
	drive := letter + ":"
	if out, err := exec.Command("subst", drive, filepath.Join(base, "x")).CombinedOutput(); err != nil {
		t.Fatalf("FIXTURE: subst %s was not made: %v %s; nothing below is a test of N30 r4-1", drive, err, out)
	}
	t.Cleanup(func() {
		if out, err := exec.Command("subst", drive, "/D").CombinedOutput(); err != nil {
			t.Errorf("CLEANUP: subst %s /D: %v %s", drive, err, out)
		}
	})
	own, err := firewall.ResolveExisting(data)
	if err != nil {
		t.Fatalf("FIXTURE: the decoy folder's own path could not be resolved: %v", err)
	}
	name := drive + `\data`
	_, err = dataDirOwnPath(name)
	t.Logf("the decision of %s said: %v", name, err)
	want := "no private snapshot workspace: the identity's data folder " + name + " is named through a drive letter that stands for " + own + ". Backups are written only into a data folder named by its own path, so none is written while the identity is started under that drive letter."
	if err == nil || err.Error() != want {
		t.Errorf("the refusal of a subst drive's folder is not the drive-letter sentence whole:\n got: %v\nwant: %s", err, want)
	}
	if !errors.Is(err, ErrDataDirRedirected) {
		t.Errorf("the refusal does not answer ErrDataDirRedirected: %v", err)
	}
}
