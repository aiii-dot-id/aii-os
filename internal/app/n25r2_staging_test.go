package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/fileperm"
)

func TestN25R2TheWritersOwnStagingNameIsUnderThePolicysStem(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"config.json", ProvidersFileName} {
		path := filepath.Join(dir, name)
		f, err := fileperm.CreateTempForReplacement(path)
		if err != nil {
			t.Fatalf("FIXTURE: staging %s: %v", name, err)
		}
		staged := f.Name()
		f.Close()
		os.Remove(staged)
		stem := stagingStem(path)
		t.Logf("N25_STAGING file=%s staged_as=%s policy_stem=%s", name, filepath.Base(staged), filepath.Base(stem))
		if !strings.HasPrefix(staged, stem) || staged == stem {
			t.Errorf("N25 point 2: the writer stages %s as %s, which the policy's stem %s does not cover", name, staged, stem)
		}
	}
}
