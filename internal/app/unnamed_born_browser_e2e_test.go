package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A BORN IDENTITY WITH NO NAME IS NEVER SHOWN FIRST RUN, in a real Chrome on the
// real host. Its record's birth holds the historical word "Unnamed", made as every tagged
// release's birth made it (birthFixture, through genesis.Birth). The host sends that identity no
// name, the same as the status before birth, so the page must take first run from the status's
// own word for it (born, the host's boot decision), never from the name. Each page shows no first
// run and no "Unnamed".
// COVERAGE LIMIT, NAMED: Blink only, as the other journeys.
func TestABornIdentityWithNoNameIsNeverShownFirstRun(t *testing.T) {
	chrome := needChrome(t)
	const none, unread = "Their record holds no name.", "Whether their record holds a name could not be read."
	for _, c := range []struct {
		how      string
		safe     bool
		file     string
		wantName string
		says     string
	}{
		{"started as usual", false, "", "", none},
		{"started as usual, with a name file", false, "Mira", "Mira", ""},
		{"started SAFE on a record that cannot be read", true, "", "", unread},
		{"started SAFE on a record that cannot be read, with a name file", true, "Mira", "", unread},
	} {
		t.Run(strings.ReplaceAll(c.how, " ", "_"), func(t *testing.T) {
			dir := t.TempDir()
			keyPath, ledgerPath, dbPath := birthFixture(t, dir, "Unnamed")
			if c.safe {
				buildPriorProjection(t, ledgerPath, dbPath)
				f, err := os.OpenFile(ledgerPath, os.O_APPEND|os.O_WRONLY, 0o600)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := f.WriteString(`{"drill":"this line is not a ledger record"}` + "\n"); err != nil {
					t.Fatal(err)
				}
				f.Close()
			}
			a := New(safebootConfig(t, dir, "Unnamed", keyPath, ledgerPath, dbPath))
			if c.file != "" {
				file := filepath.Join(a.uiOverlayDir(), uiNameFileName)
				if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, []byte(c.file+"\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if err := startLiveForTest(a); err != nil {
				t.Fatalf("start: %v", err)
			}
			t.Cleanup(func() { stopApp(t, a) })
			if _, safe := a.SafeMode(); safe != c.safe {
				t.Fatalf("rig: SAFE is %v, want %v", safe, c.safe)
			}
			st, err := a.buildLiveHandler().GetStats()
			if err != nil {
				t.Fatalf("the status the host sends: %v", err)
			}
			if !st.Born || st.Name != c.wantName || st.NameUnread != c.safe {
				t.Fatalf("the status the host sends says born %v, name %q, name unread %v; want born, name %q, unread %v", st.Born, st.Name, st.NameUnread, c.wantName, c.safe)
			}
			bar := c.wantName
			if bar == "" {
				bar = "Your AI identity"
			}

			page := openInChrome(t, chrome, a.dashboard.Origin(), "/")
			got, err := page.evalRetry(awaitJS(`
    const st = document.getElementById('p-state');
    const bar = document.querySelector('.c-top-bar__name');
    last = 'presence=' + (st && st.textContent.trim()) + ' bar=' + (bar && bar.textContent);
    if (!st || st.textContent.trim() === 'connecting' || !bar || bar.textContent !== `+jsString(bar)+`) return null;
    if (/awaiting birth/.test(st.textContent)) return 'FAIL the presence line says ' + st.textContent.trim();
    if (document.body.classList.contains('first-run')) return 'FAIL the page is first run';
    const first = document.getElementById('firstboot');
    if (first && first.classList.contains('on')) return 'FAIL the first-run screen is on';
    if (/Unnamed/.test(document.body.innerText + document.title)) return 'FAIL the page says Unnamed';
    return 'ok';`, 20000), true, 30*time.Second, 5)
			if err != nil {
				t.Fatalf("%s: %v", c.how, err)
			}
			if got != "ok" {
				t.Fatalf("%s: %s", c.how, got)
			}
			// About them is a built-in section: its words are in its own sandboxed frame.
			if _, err := page.eval(`location.hash = '#/identity/who'; 'nav'`, false, 10*time.Second); err != nil {
				t.Fatalf("%s: to About them: %v", c.how, err)
			}
			got, err = page.evalInFrame("/built-in-sections/about/", awaitJS(`
    if (!document.querySelector('#identity-stack .who')) { last = 'About them is not drawn'; return null; }
    const line = document.querySelector('[data-name-said]'), text = document.body.innerText;
    last = 'line=' + (line && line.textContent);
    const says = `+jsString(c.says)+`;
    if (says && !line) return null;
    if (says && line.textContent !== says) return 'FAIL About them says ' + JSON.stringify(line.textContent);
    if (!says && line) return 'FAIL with a name shown, About them says of the record ' + JSON.stringify(line.textContent);
    for (const other of [`+jsString(none)+`, `+jsString(unread)+`]) if (other !== says && text.includes(other)) return 'FAIL the page says ' + JSON.stringify(other);
    return 'ok';`, 20000), 30*time.Second)
			if err != nil {
				t.Fatalf("%s, About them: %v", c.how, err)
			}
			if got != "ok" {
				t.Fatalf("%s, About them: %s", c.how, got)
			}
		})
	}
}
