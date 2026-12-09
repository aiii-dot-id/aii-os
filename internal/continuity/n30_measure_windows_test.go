//go:build windows

package continuity

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestN30RowEvalSymlinksAtAJunctionAndBelowIt(t *testing.T) {
	base := n30Base(t)
	target := filepath.Join(base, "target")
	if err := os.MkdirAll(filepath.Join(target, "child"), 0o700); err != nil {
		t.Fatal(err)
	}
	junction := filepath.Join(base, "junction")
	n30Junction(t, target, junction)
	if fi, err := os.Lstat(junction); err != nil {
		t.Logf("N30_NOTE %s os.Lstat(junction): error: %v", runtime.Version(), err)
	} else {
		t.Logf("N30_NOTE %s os.Lstat(junction): mode %v IsDir %v; the target is %q", runtime.Version(), fi.Mode(), fi.IsDir(), target)
	}
	for _, row := range []struct{ what, path string }{
		{"<junction>", junction},
		{`<junction>\child`, filepath.Join(junction, "child")},
	} {
		got, err := filepath.EvalSymlinks(row.path)
		if err != nil {
			t.Logf("N30_ROW filepath.EvalSymlinks on %s (%q): ERROR: %v", row.what, row.path, err)
			continue
		}
		t.Logf("N30_ROW filepath.EvalSymlinks on %s (%q): no error, PATH %q", row.what, row.path, got)
	}
}
