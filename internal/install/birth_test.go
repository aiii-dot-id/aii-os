package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/ledger"
)

// atDefault is a slot's birth read at the runtime's default place for its record.
func atDefault(dir string) Birth { return BornAt(dir, ResolveLedgerPath(dir, "")) }

// BORN IS DECIDED FROM THE RECORD ALONE, in one of four answers. These
// are the record's own cases; where the record is kept, read from the slot's config by the
// runtime's own reader, is cmd/aii's to test (born_words_test.go).
func TestBornReadsTheRecordItIsGiven(t *testing.T) {
	slot := func(t *testing.T) string {
		dir, err := Create(t.TempDir(), 0)
		if err != nil {
			t.Fatal(err)
		}
		return dir
	}
	at := func(dir string) string { return filepath.Join(dir, ledgerRelPath) }
	t.Run("a record kept anywhere it is said to be", func(t *testing.T) {
		dir := slot(t)
		kept := filepath.Join(t.TempDir(), "kept", "ledger.jsonl")
		writeAt(t, kept, record(t, 1, ledger.EventRing0Genesis, `{"name":"TestIdentity"}`)+"\n")
		if b := BornAt(dir, kept); b.State != BornNamed || b.Name != "TestIdentity" {
			t.Fatalf("BornAt = %+v", b)
		}
		if b := atDefault(dir); b.State != NotYetBorn {
			t.Fatalf("at the default place, where nothing is: %+v", b)
		}
	})
	t.Run("an empty record, read", func(t *testing.T) {
		dir := slot(t)
		writeAt(t, at(dir), "")
		if b := atDefault(dir); b.State != NotYetBorn || b.Says() != "not yet born" {
			t.Fatalf("Born = %+v, says %q", b, b.Says())
		}
	})
	t.Run("a record that cannot be opened", func(t *testing.T) {
		dir := slot(t)
		if err := os.MkdirAll(at(dir), 0o700); err != nil {
			t.Fatal(err)
		}
		b := atDefault(dir)
		if b.State != CouldNotTell || !strings.HasPrefix(b.Says(), "could not tell whether born: its record could not be read") {
			t.Fatalf("Born = %+v, says %q", b, b.Says())
		}
	})
	t.Run("a link at the record's place whose target is gone", func(t *testing.T) {
		dir := slot(t)
		if err := os.MkdirAll(filepath.Dir(at(dir)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(t.TempDir(), "gone", "ledger.jsonl"), at(dir)); err != nil {
			t.Skipf("no symbolic link here: %v", err)
		}
		if b := atDefault(dir); b.State != CouldNotTell || !strings.Contains(b.Why, "its record could not be opened") {
			t.Fatalf("Born = %+v", b)
		}
	})
	t.Run("a sealed segment listed and not opened", func(t *testing.T) {
		dir := slot(t)
		seg := filepath.Join(filepath.Dir(at(dir)), "segment-1-2.jsonl.gz")
		if err := os.MkdirAll(filepath.Dir(seg), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(t.TempDir(), "gone.gz"), seg); err != nil {
			t.Skipf("no symbolic link here: %v", err)
		}
		if b := atDefault(dir); b.State != CouldNotTell || !strings.Contains(b.Why, "sealed segments could not be read") {
			t.Fatalf("Born = %+v", b)
		}
	})
	t.Run("a birth whose name is blank", func(t *testing.T) {
		dir := slot(t)
		writeAt(t, at(dir), record(t, 1, ledger.EventRing0Genesis, `{"name":"  "}`)+"\n")
		if b := atDefault(dir); b.State != BornNoName || b.Says() != "born, no name" {
			t.Fatalf("Born = %+v, says %q", b, b.Says())
		}
	})
	t.Run("a birth with no name member", func(t *testing.T) {
		dir := slot(t)
		writeAt(t, at(dir), record(t, 1, ledger.EventRing0Genesis, `{"model_id":"m"}`)+"\n")
		if b := atDefault(dir); b.State != BornNoName {
			t.Fatalf("Born = %+v", b)
		}
	})
}

// A BIRTH NOBODY READ IS NEVER AN EMPTY SLOT: the zero value says it could not
// tell.
func TestABirthNobodyReadCouldNotTell(t *testing.T) {
	var b Birth
	if b.State != CouldNotTell || b.Says() != "could not tell whether born" {
		t.Fatalf("the zero Birth is %+v, says %q", b, b.Says())
	}
}

// A NAME A SLOT NO LONGER GOES BY IS NO LONGER LINKED: an earlier listing linked
// by-name/Unnamed to a slot whose record holds the historical word; the next one removes it. A
// slot whose record could not be read keeps its link until it can be.
func TestBirthsRemovesALinkByANameNoLongerWorn(t *testing.T) {
	root := t.TempDir()
	d0, err := Create(root, 0)
	if err != nil {
		t.Fatal(err)
	}
	d1, err := Create(root, 1)
	if err != nil {
		t.Fatal(err)
	}
	writeLedger(t, d0, record(t, 1, ledger.EventRing0Genesis, `{"name":"Unnamed"}`))
	writeAt(t, filepath.Join(d1, ledgerRelPath), "{")
	for name, n := range map[string]int{"Unnamed": 0, "TestIdentity": 1} {
		if err := LinkName(root, name, n); err != nil {
			t.Fatal(err)
		}
	}
	births := Births(root, []int{0, 1}, atDefault)
	if b := births[SlotName(0)]; b.State != BornNoName {
		t.Fatalf("slot 0: %+v", b)
	}
	if _, err := os.Lstat(filepath.Join(root, ByName, "Unnamed")); !os.IsNotExist(err) {
		t.Errorf("by-name/Unnamed is still there (%v)", err)
	}
	if _, err := os.Lstat(filepath.Join(root, ByName, "TestIdentity")); err != nil {
		t.Errorf("the link of a slot whose record could not be read went: %v", err)
	}
}

func writeAt(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}
