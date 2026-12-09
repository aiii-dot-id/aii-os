package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/fileperm"
)

func conflictLine(name, home string) string {
	f := layoutConflict
	return fmt.Sprintf(f, name, home, filepath.Join(home, ConfigDirName))
}

func TestN25R2TheMovesEightSentencesAreTrueOnLinuxAndWindows(t *testing.T) {
	for _, c := range []struct{ name, got, want string }{
		{"a layoutMoved", layoutMoved, "Moved config.json and providers.json into the config folder so the identity's shell can run."},
		{"a layoutMovedConfigOnly", layoutMovedConfigOnly, "Moved config.json into the config folder so the identity's shell can run."},
		{"b layoutStaysWindows", layoutStaysWindows, "The identity's shell cannot run while config.json and providers.json sit directly in the identity's folder %s; move both into %s, with the identity stopped."},
		{"b layoutStaysConfigOnly", layoutStaysConfigOnly, "The identity's shell cannot run while config.json sits directly in the identity's folder %s; move it into %s, with the identity stopped."},
		{"c layoutResidueOne", layoutResidueOne, "Moved config.json into %s. This file is still directly in the identity's folder %s and is no longer read: %s. Remove it with the identity stopped once you have checked it against the copy in %s."},
		{"c layoutResidue", layoutResidue, "Moved config.json into %s. These files are still directly in the identity's folder %s and are no longer read: %s. Remove them with the identity stopped once you have checked them against the copies in %s."},
		{"d layoutConflict", layoutConflict, "The identity's shell is unavailable. Two different %s files were found, one directly in the identity's folder %s and one in %s. Both were kept. With the identity stopped, keep a copy of each elsewhere, put the settings you want into both files so that their contents are identical, byte for byte, then start the identity again to finish the move."},
		{"e layoutPublishedUnconfirmed", layoutPublishedUnconfirmed, "Moved config.json into %s, but the move could not be confirmed as finished, so files directly in the identity's folder %s may remain; a later start checks the move and retries the cleanup."},
		{"f layoutKept", layoutKept, "These files are still in %s and are no longer read: %s. No separate copy of them in %s could be checked against them, so they were kept. Do not remove them until you have saved a copy elsewhere."},
		{"g layoutShared", layoutShared, "The identity's shell is unavailable. %s is a second name for another file, so the move was not made and nothing was changed. With the identity stopped, make a copy of %s, remove the original, give the copy its name, then start the identity again."},
	} {
		if c.got != c.want {
			t.Errorf("N25 r2 point 5: sentence (%s) is\n%q\nwant docs r16's\n%q", c.name, c.got, c.want)
		}
		if strings.Contains(c.got, "Windows") || strings.Contains(c.got, "beside the program") {
			t.Errorf("N25 r2 point 5: sentence (%s) says Windows or \"beside the program\": %q", c.name, c.got)
		}
	}
}

func TestN25R2TheMovesErrorTextsNameTheIdentitysFolder(t *testing.T) {
	e := errConfigFolderConflict{name: "providers.json", beside: "B", there: "T"}
	if got, want := e.Error(), "T exists and is not the same as B in the identity's folder"; got != want {
		t.Errorf("N25 r2 point 9: the conflict's text is %q, want %q", got, want)
	}

	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, ConfigFileName), []byte("{}\n"), 0o600); err != nil {
		t.Fatalf("FIXTURE: %v", err)
	}
	folder := filepath.Join(home, ConfigDirName)
	if err := fileperm.MkdirOwnerOnlyIfAbsent(folder); err != nil {
		t.Fatalf("FIXTURE: %v", err)
	}
	if err := os.WriteFile(filepath.Join(folder, ProvidersFileName), []byte("{}\n"), 0o600); err != nil {
		t.Fatalf("FIXTURE: %v", err)
	}
	_, err := moveIntoConfigFolder(home)
	if err == nil {
		t.Fatalf("FIXTURE: the move of a home whose config/ holds a providers.json with none to replace it was made")
	}
	want := fmt.Sprintf("%s exists with no %s in the identity's folder to replace it", filepath.Join(folder, ProvidersFileName), ProvidersFileName)
	if err.Error() != want {
		t.Errorf("N25 r2 point 9: the refusal's text is %q, want %q", err.Error(), want)
	}
}
