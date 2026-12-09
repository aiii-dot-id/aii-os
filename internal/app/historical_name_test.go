package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A BIRTH RECORD HOLDING THE HISTORICAL WORD IS BORN WITH NO NAME. Every tagged release's birth wrote "Unnamed" when the founding reply named
// nobody, through genesis.Birth with that word as the name; this birth is made the same way. The
// host shows no name and the opening calls them by none, before and after a restart, and the
// record's birth entry is unchanged.
func TestABirthHoldingTheHistoricalWordIsBornWithNoName(t *testing.T) {
	dir := t.TempDir()
	keyPath, ledgerPath, dbPath := birthFixture(t, dir, "Unnamed")
	cfg := safebootConfig(t, dir, "Unnamed", keyPath, ledgerPath, dbPath)
	cfg.LLM = withTestProvider(t, dir, "test", "https://127.0.0.1:1", "m", "sk-x")
	birth := firstLine(t, ledgerPath)
	for _, start := range []string{"the first start", "a restart"} {
		a := New(cfg)
		if err := startLiveForTest(a); err != nil {
			t.Fatalf("%s: %v", start, err)
		}
		if name, ok := a.store.IdentityName(); !ok || name != "" {
			t.Errorf("%s: the recorded name is %q (read %v), want none", start, name, ok)
		}
		if shown := a.resolveDisplayName(); shown != "" {
			t.Errorf("%s: the display name is %q, want none", start, shown)
		}
		if st, err := a.buildLiveHandler().GetStats(); err != nil {
			t.Errorf("%s: the status: %v", start, err)
		} else if !st.Born || st.Name != "" {
			t.Errorf("%s: the status says born %v, name %q; want born, with no name", start, st.Born, st.Name)
		}
		p, err := a.composer.Compose("", 0)
		if err != nil {
			t.Fatalf("%s: compose: %v", start, err)
		}
		if strings.Contains(p.Text, "Unnamed") || strings.HasPrefix(p.Text, "You are Unnamed") {
			t.Errorf("%s: the prompt calls them by the word: %.200q", start, p.Text)
		}
		stopApp(t, a)
		if got := firstLine(t, ledgerPath); got != birth {
			t.Fatalf("%s changed the birth entry", start)
		}
	}
}

// firstLine is the record's first entry as written: the birth.
func firstLine(t *testing.T, ledgerPath string) string {
	t.Helper()
	raw, err := os.ReadFile(ledgerPath)
	if err != nil {
		t.Fatal(err)
	}
	line, _, _ := strings.Cut(string(raw), "\n")
	if line == "" {
		t.Fatal("the record has no first entry")
	}
	return line
}

// THE STATUS BEFORE BIRTH SAYS SO, with no name: the page tells it from a born identity with no
// name by born alone.
func TestTheStatusBeforeBirthSaysNotBorn(t *testing.T) {
	st, err := New(defaultConfig()).buildFirstbootHandler().GetStats()
	if err != nil {
		t.Fatal(err)
	}
	if st.Born || st.Name != "" {
		t.Fatalf("the status before birth says born %v, name %q; want not born, with no name", st.Born, st.Name)
	}
}

// AN EMPTY NAME SAYS WHETHER THE RECORD WAS READ. A boot that read its birth entry holding the historical word says the record holds no
// name; a name file is shown as a label, and the record's answer beside it is unchanged; and once
// the store is closed the answer is still what this boot read, not what a later read could not
// reach. SAFE's case, a boot that never reached the entry, is the real-host test's
// (TestABornIdentityWithNoNameIsNeverShownFirstRun).
func TestAnEmptyNameSaysWhetherTheRecordWasRead(t *testing.T) {
	dir := t.TempDir()
	keyPath, ledgerPath, dbPath := birthFixture(t, dir, "Unnamed")
	a := New(safebootConfig(t, dir, "Unnamed", keyPath, ledgerPath, dbPath))
	if err := startLiveForTest(a); err != nil {
		t.Fatal(err)
	}
	if a.birth != (birthRead{read: true}) {
		t.Errorf("the boot read %+v of its birth entry, want a known empty name", a.birth)
	}
	if name, unread := a.displayName(); name != "" || unread {
		t.Errorf("read, holding no name: %q, unread %v; want no name, read", name, unread)
	}
	file := filepath.Join(a.uiOverlayDir(), uiNameFileName)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("Mira\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if name, unread := a.displayName(); name != "Mira" || unread {
		t.Errorf("a name file: %q, unread %v; want Mira, read", name, unread)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	stopApp(t, a)
	if name, unread := a.displayName(); name != "" || unread {
		t.Errorf("after the store closed: %q, unread %v; want what the boot read", name, unread)
	}
}

// A BIRTH THAT HOLDS A NAME IS READ AS THAT NAME: the reader's other
// real historical case, beside the placeholder, on a record made by the birth code every tagged
// build writes with. The host shows the name, the status carries it with
// nothing unread, and the opening calls them by it, before and after a restart.
func TestABirthHoldingANameIsReadAsThatName(t *testing.T) {
	dir := t.TempDir()
	keyPath, ledgerPath, dbPath := birthFixture(t, dir, "Mira")
	cfg := safebootConfig(t, dir, "Mira", keyPath, ledgerPath, dbPath)
	for _, start := range []string{"the first start", "a restart"} {
		a := New(cfg)
		if err := startLiveForTest(a); err != nil {
			t.Fatalf("%s: %v", start, err)
		}
		if a.birth != (birthRead{name: "Mira", read: true}) {
			t.Errorf("%s: the boot read %+v of its birth entry, want Mira", start, a.birth)
		}
		if name, ok := a.store.IdentityName(); !ok || name != "Mira" {
			t.Errorf("%s: the recorded name is %q (read %v), want Mira", start, name, ok)
		}
		if st, err := a.buildLiveHandler().GetStats(); err != nil || !st.Born || st.Name != "Mira" || st.NameUnread {
			t.Errorf("%s: the status: %+v %v; want born, Mira, read", start, st, err)
		}
		p, err := a.composer.Compose("", 0)
		if err != nil {
			t.Fatalf("%s: compose: %v", start, err)
		}
		if !strings.HasPrefix(p.Text, "You are Mira.\n\n") {
			t.Errorf("%s: the opening does not call them by their name: %.120q", start, p.Text)
		}
		stopApp(t, a)
	}
}
