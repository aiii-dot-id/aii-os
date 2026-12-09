package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/genesis"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/prompt"
	"github.com/aiii-dot-id/aii-os/internal/ring"
)

// THE OPENING MAKES NO NAME CLAIM THIS BOOT DID NOT VERIFY. Which line is said follows what this boot verified (the published read of
// the birth, birthread.go), never SAFE alone:
//   - a walk that failed, and a copy kept from before that holds a name: the record could not be
//     verified, and the copy holds the name, kept and said as the copy's, never "You are X.";
//   - a copy that cannot be opened (the substituted empty store): whether the record holds a name
//     could not be read, never "Your record holds no name.", and with a name file, the name the
//     operator sees, never "you chose";
//   - a walk that verified, then a stop before the name was read for a cause outside the record
//     (Ring 5 refused): that the boot stopped before it took a name, and the copy's name,
//     without saying the record could not be verified;
//   - and, as the control, a boot that verified a record holding the historical word: its record
//     holds no name.
func TestSAFEMakesNoNameClaimThisBootDidNotVerify(t *testing.T) {
	// opening is the Identity section alone, composed as the host composes a turn: SAFE's turn
	// through ComposeSafeTurn (turnprompt.go), an ordinary one through ComposeTurn. The SAFE
	// section's own words (the reason) are not read here.
	opening := func(t *testing.T, a *App) string {
		t.Helper()
		var p *prompt.Prompt
		var err error
		if _, safe := a.SafeMode(); safe {
			p, err = a.composer.ComposeSafeTurn("", "", "", false, 0, nil)
		} else {
			p, err = a.composer.ComposeTurn("", "", "", 0)
		}
		if err != nil {
			t.Fatalf("compose: %v", err)
		}
		for _, s := range p.Sections {
			if s.Name == "Identity" {
				return s.Content
			}
		}
		t.Fatal("rig: no Identity section")
		return ""
	}
	unreadable := func(t *testing.T, ledgerPath string) {
		t.Helper()
		f, err := os.OpenFile(ledgerPath, os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString(`{"drill":"this line is not a ledger record"}` + "\n"); err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
	start := func(t *testing.T, a *App, safe bool) {
		t.Helper()
		if err := startLiveForTest(a); err != nil {
			t.Fatalf("start: %v", err)
		}
		t.Cleanup(func() { stopApp(t, a) })
		if _, got := a.SafeMode(); got != safe {
			t.Fatalf("rig: SAFE is %v, want %v", got, safe)
		}
	}
	nameFile := func(t *testing.T, a *App, name string) {
		t.Helper()
		file := filepath.Join(a.uiOverlayDir(), uiNameFileName)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(name+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	says := func(t *testing.T, text, first string, never ...string) {
		t.Helper()
		if !strings.HasPrefix(text, first+"\n\n") {
			t.Errorf("the opening does not begin %q: %.220q", first, text)
		}
		for _, w := range never {
			if strings.Contains(text, w) {
				t.Errorf("the opening says %q: %.220q", w, text)
			}
		}
	}

	t.Run("a walk that failed, a copy that holds a name", func(t *testing.T) {
		dir := t.TempDir()
		keyPath, ledgerPath, dbPath := birthFixture(t, dir, "Mira")
		buildPriorProjection(t, ledgerPath, dbPath)
		unreadable(t, ledgerPath)
		a := New(safebootConfig(t, dir, "Mira", keyPath, ledgerPath, dbPath))
		start(t, a, true)
		says(t, opening(t, a), "Your record could not be verified on this boot. The copy kept from before holds the name Mira.", "You are Mira", "holds no name")
	})

	for _, file := range []string{"", "TestIdentity"} {
		how := "a copy that cannot be opened"
		first := "Whether your record holds a name could not be read."
		if file != "" {
			how += ", with a name file"
			first += " The name your operator sees is TestIdentity."
		}
		t.Run(how, func(t *testing.T) {
			dir := t.TempDir()
			keyPath, ledgerPath, dbPath := birthFixture(t, dir, "Mira")
			if err := os.WriteFile(dbPath, []byte("this is not a database\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			unreadable(t, ledgerPath)
			a := New(safebootConfig(t, dir, "Mira", keyPath, ledgerPath, dbPath))
			if file != "" {
				nameFile(t, a, file)
			}
			start(t, a, true)
			says(t, opening(t, a), first, "holds no name", "you chose", "You are Mira", "You are TestIdentity")
		})
	}

	t.Run("a walk that verified, then Ring 5 refused before the name was read", func(t *testing.T) {
		dir := t.TempDir()
		keyPath, ledgerPath, dbPath := birthFixture(t, dir, "Mira")
		buildPriorProjection(t, ledgerPath, dbPath)
		cfg := safebootConfig(t, dir, "Mira", keyPath, ledgerPath, dbPath)
		cfg.Genesis.FirewallURL = ""
		a := New(cfg)
		// startLive itself, as certificate_fault_test.go does: startLiveForTest hands the host
		// a Ring 5, and this start must find none.
		if err := a.startLive(); err != nil {
			t.Fatalf("start: %v", err)
		}
		t.Cleanup(func() { stopApp(t, a) })
		if _, safe := a.SafeMode(); !safe {
			t.Fatal("rig: the boot went on without Ring 5")
		}
		if reason, _ := a.SafeMode(); !strings.Contains(reason, "Ring 5") {
			t.Fatalf("rig: SAFE for another reason than Ring 5: %q", reason)
		}
		says(t, opening(t, a), "This boot stopped before it took a name from your record. The copy kept from before holds the name Mira.", "could not be verified", "You are Mira", "holds no name")
	})

	t.Run("the control: a boot that verified a record holding the historical word", func(t *testing.T) {
		dir := t.TempDir()
		keyPath, ledgerPath, dbPath := birthFixture(t, dir, "Unnamed")
		a := New(safebootConfig(t, dir, "Unnamed", keyPath, ledgerPath, dbPath))
		start(t, a, false)
		says(t, opening(t, a), "Your record holds no name.", "could not be", "copy kept")
	})
}

// A VERIFIED NAME SURVIVES AN EMPTY SAFE VIEW. A boot that verified its record and
// read its birth's name, then could not make a usable database (startLive, safeDatabaseFormat),
// starts SAFE on an empty memory view when the prior database cannot be mounted; that view holds
// no birth. The opening still says the name the boot read, never that the record holds none; and a
// record that holds the historical word, read the same way, still holds no name.
func TestAVerifiedNameSurvivesAnEmptySAFEView(t *testing.T) {
	for _, c := range []struct{ recorded, first string }{
		{"Mira", "You are Mira."},
		{"Unnamed", "Your record holds no name."},
	} {
		t.Run(c.recorded, func(t *testing.T) {
			dir := t.TempDir()
			keyPath, ledgerPath, dbPath := birthFixture(t, dir, c.recorded)
			if err := os.WriteFile(dbPath, []byte("this is not a database\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			a := New(safebootConfig(t, dir, c.recorded, keyPath, ledgerPath, dbPath))
			kp, err := crypto.LoadKeyPair(keyPath)
			if err != nil {
				t.Fatal(err)
			}
			lg, err := ledger.New(ledgerPath)
			if err != nil {
				t.Fatal(err)
			}
			a.keyPair, a.ledger = kp, lg
			rc, err := genesis.LoadRing0(lg)
			if err != nil {
				stopApp(t, a)
				t.Fatal(err)
			}
			a.rings = ring.NewManager()
			if err := a.rings.SealConstitution(rc, kp.PublicKeyBytes()); err != nil {
				stopApp(t, a)
				t.Fatal(err)
			}
			// As startLive leaves the boot at that line: the walk verified, the birth read.
			events, err := ledger.ReadAll(ledgerPath)
			if err != nil || len(events) == 0 {
				stopApp(t, a)
				t.Fatalf("rig: %v", err)
			}
			a.birth, a.walkVerified = birthNameOf(events[0].Payload), true
			if err := a.startSafeBoot(safeDatabaseFormat, "test: the conversion left no usable database"); err != nil {
				stopApp(t, a)
				t.Fatal(err)
			}
			t.Cleanup(func() { stopApp(t, a) })
			if name, ok := a.store.IdentityName(); !ok || name != "" {
				t.Fatalf("rig: SAFE's view is not the empty one: %q %v", name, ok)
			}
			p, err := a.composer.ComposeSafeTurn("", "", "", false, 0, nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, s := range p.Sections {
				if s.Name == "Identity" {
					if !strings.HasPrefix(s.Content, c.first+"\n\n") {
						t.Errorf("the opening does not begin %q: %.160q", c.first, s.Content)
					}
					return
				}
			}
			t.Fatal("rig: no Identity section")
		})
	}
}
