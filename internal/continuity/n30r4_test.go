package continuity

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

type n30r4Seam interface {
	ownPathWith(resolve func(string) (string, error)) (string, error)
}

const n30r4DriveSentence = "no private snapshot workspace: the identity's data folder Z:\\data is named through a drive letter that stands for C:\\x\\data. Backups are written only into a data folder named by its own path, so none is written while the identity is started under that drive letter."

func n30r4Resolver(answers map[string]string) func(string) (string, error) {
	return func(name string) (string, error) {
		if at, ok := answers[name]; ok {
			return at, nil
		}
		return "", fmt.Errorf("the test's resolver has no answer for %q", name)
	}
}

func TestN30R4ADataFolderNamedThroughADriveLetterIsRefusedInItsOwnWords(t *testing.T) {
	seam, ok := any(Settings{PrivateDataDir: `Z:\data`}).(n30r4Seam)
	if !ok {
		t.Fatalf("this tree's layout decision cannot be handed a resolver (no ownPathWith): it has no class of its own for a name that differs from the folder's own path only by a drive name, so Z:\\data is refused there only as redirected, in S1's link-or-junction words")
	}
	t.Run("the_drive_name_alone_is_its_own_class_and_words", func(t *testing.T) {
		_, err := seam.ownPathWith(n30r4Resolver(map[string]string{`Z:\data`: `C:\x\data`, `Z:\`: `C:\x`}))
		t.Logf("the decision said: %v", err)
		var link *redirectedDataDir
		if errors.As(err, &link) {
			t.Errorf("a name that differs only by its drive name was refused as a link or junction: %v", err)
		}
		if err == nil || err.Error() != n30r4DriveSentence {
			t.Errorf("the refusal is not the drive-letter sentence whole:\n got: %v\nwant: %s", err, n30r4DriveSentence)
		}
		if !errors.Is(err, ErrDataDirRedirected) {
			t.Errorf("the refusal does not answer ErrDataDirRedirected, so S3, S4 and the notice would not say it: %v", err)
		}
		s4 := (&snapshotRefusedAsRedirected{refusal: err}).Error()
		want := "the snapshot was not kept, and nothing was published, because " + strings.TrimPrefix(n30r4DriveSentence, "no private snapshot workspace: ") + " What you had before stands."
		if s4 != want {
			t.Errorf("S4 does not carry the drive-letter form after \"because\":\n got: %s\nwant: %s", s4, want)
		}
	})
	t.Run("control_a_link_under_the_drive_is_still_s1", func(t *testing.T) {
		_, err := seam.ownPathWith(n30r4Resolver(map[string]string{`Z:\data`: `C:\y\data`, `Z:\`: `C:\x`}))
		t.Logf("the decision said: %v", err)
		var link *redirectedDataDir
		if !errors.As(err, &link) || !strings.Contains(err.Error(), "itself a real folder instead of a link or junction") {
			t.Errorf("a name that leads elsewhere than its drive's path is not S1: %v", err)
		}
	})
	t.Run("control_a_name_by_its_own_path_is_accepted", func(t *testing.T) {
		own, err := seam.ownPathWith(n30r4Resolver(map[string]string{`Z:\data`: `Z:\data`}))
		if err != nil || own != `Z:\data` {
			t.Errorf("a name the resolver gives back unchanged was not accepted: %q %v", own, err)
		}
	})
}
