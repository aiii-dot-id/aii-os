//go:build windows

package agentmemory

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
)

func n30Under(p, dir string) bool {
	if len(p) < len(dir) || !strings.EqualFold(p[:len(dir)], dir) {
		return false
	}
	return len(p) == len(dir) || p[len(dir)] == filepath.Separator
}

func TestN30ANotesFolderThatIsAJunctionIntoAKeptFolderIsNotRead(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	keptDir := filepath.Join(base, "kept")
	keptNotes := filepath.Join(keptDir, "notes")
	openNotes := filepath.Join(base, "open", "notes")
	tools := filepath.Join(base, "tools")
	for _, d := range []string{keptNotes, openNotes, tools} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{keptNotes, openNotes} {
		if err := os.WriteFile(filepath.Join(d, "decoy.md"), []byte("N30 decoy note\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	intoKept := filepath.Join(tools, "into-kept")
	intoOpen := filepath.Join(tools, "into-open")
	for alias, target := range map[string]string{intoKept: keptNotes, intoOpen: openNotes} {
		if err := atomicfile.LinkDir(target, alias); err != nil {
			t.Fatalf("the junction %s to %s was not made, so nothing below is a test of N30 a: %v", alias, target, err)
		}
	}

	copyFrom := func(t *testing.T, dir string) (Found, []string, []string) {
		t.Helper()
		var asked, decoys []string
		kept := func(p string) bool {
			asked = append(asked, p)
			return n30Under(p, keptDir)
		}
		dst := filepath.Join(t.TempDir(), Folder)
		report, err := CopyAsked(context.Background(), []Store{{Name: "n30", Dir: dir, Take: []string{"."}}}, dst, Limits{}, kept, time.Now())
		if err != nil {
			t.Fatalf("CopyAsked: %v", err)
		}
		if len(report.Stores) != 1 {
			t.Fatalf("one store was named and the report holds %d", len(report.Stores))
		}
		_ = filepath.WalkDir(dst, func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() && d.Name() == "decoy.md" {
				decoys = append(decoys, p)
			}
			return nil
		})
		return report.Stores[0], asked, decoys
	}

	t.Run("control_the_kept_folder_by_its_own_name_is_refused", func(t *testing.T) {
		got, asked, decoys := copyFrom(t, keptNotes)
		if got.Refused != refusedKept || got.Files != 0 || len(decoys) != 0 {
			t.Fatalf("CONTROL: the kept folder named directly was not refused as kept (refused %q, files %d, decoys %q; kept was asked of %q): the case below would prove nothing", got.Refused, got.Files, decoys, asked)
		}
	})
	t.Run("control_a_junction_into_a_folder_not_kept_is_read", func(t *testing.T) {
		got, asked, decoys := copyFrom(t, intoOpen)
		if got.Refused != "" || got.Files != 1 || len(decoys) != 1 {
			t.Fatalf("CONTROL: a notes folder that is a junction into a folder the host does not keep was not copied (refused %q, files %d, left %v, decoys %q; kept was asked of %q): a refusal below could be the junction and not the kept folder", got.Refused, got.Files, got.Left, decoys, asked)
		}
	})
	t.Run("a_junction_into_a_kept_folder_is_not_read", func(t *testing.T) {
		got, asked, decoys := copyFrom(t, intoKept)
		t.Logf("the kept question was asked of %q; the store was reported as %+v", asked, got)
		if got.Refused != refusedKept || got.Files != 0 || len(decoys) != 0 {
			t.Fatalf("N30 a: A NOTES FOLDER THAT IS A JUNCTION INTO A KEPT FOLDER WAS READ: refused %q (want %q), files copied %d, decoys in the copies' folder %q; the kept question was asked of %q and the kept folder is %q", got.Refused, refusedKept, got.Files, decoys, asked, keptDir)
		}
	})
}
