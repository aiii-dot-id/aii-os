package atomicfile

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestNamesOfCountsEveryNameOfAFileAndChangesNothing(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.json"), filepath.Join(dir, "b.json")
	body := []byte(`{"kept": true}`)
	if err := os.WriteFile(a, body, 0o600); err != nil {
		t.Fatal(err)
	}
	names := func(p string, want uint64) {
		t.Helper()
		if n, err := NamesOf(p); err != nil || n != want {
			t.Fatalf("NamesOf(%s) = %d, %v; want %d", p, n, err, want)
		}
	}
	names(a, 1)
	if err := os.Link(a, b); err != nil {
		t.Skipf("hard links unavailable here: %v", err)
	}
	names(a, 2)
	names(b, 2)
	if err := os.Remove(b); err != nil {
		t.Fatal(err)
	}
	names(a, 1)
	if got, err := os.ReadFile(a); err != nil || string(got) != string(body) {
		t.Fatalf("NamesOf changed the file: %q (%v)", got, err)
	}
	if _, err := NamesOf(filepath.Join(dir, "missing")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a name that is not there answers %v, not not-exist", err)
	}
}
