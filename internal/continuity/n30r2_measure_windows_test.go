//go:build windows

package continuity

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
)

func TestN30R2RowADataFolderNamedThroughASubstDrive(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(base, "data")
	if err := os.Mkdir(data, 0o700); err != nil {
		t.Fatal(err)
	}
	letter := ""
	for c := 'Z'; c >= 'G'; c-- {
		if _, err := os.Stat(string(c) + `:\`); err != nil {
			letter = string(c) + ":"
			break
		}
	}
	if letter == "" {
		t.Fatal("N30_ROW subst: NOT MEASURED, no free drive letter from Z down to G")
	}
	if out, err := exec.Command("subst", letter, base).CombinedOutput(); err != nil {
		t.Fatalf("N30_ROW subst: NOT MEASURED, subst %s %s was not made: %v: %s", letter, base, err, out)
	}
	t.Cleanup(func() {
		if out, err := exec.Command("subst", letter, "/D").CombinedOutput(); err != nil {
			t.Errorf("subst %s /D: %v: %s", letter, err, out)
		}
	})
	through := letter + `\data`
	if _, err := os.Stat(through); err != nil {
		t.Fatalf("N30_ROW subst: NOT MEASURED, %s does not read after subst: %v", through, err)
	}
	for _, name := range []string{data, through} {
		eval, eerr := filepath.EvalSymlinks(name)
		res, rerr := firewall.ResolveExisting(name)
		ok, why, gerr := DataDirAcceptedForBackups(name)
		t.Logf("N30_ROW subst name=%q EvalSymlinks=%q err=%v ResolveExisting=%q err=%v same_as_name=%v DataDirAcceptedForBackups ok=%v why=%q err=%v",
			name, eval, eerr, res, rerr, rerr == nil && res == name, ok, why, gerr)
	}
}
