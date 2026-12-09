package app

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/continuity/continuitytest"
)

func TestThePageSaysTheSuccessorAsTheHostReadsIt(t *testing.T) {
	chrome := needChrome(t)
	f := newSealedFixture(t)
	f.bootAndAnchor(t)
	a := New(f.cfg)
	// The test's own anchor calls must be the only anchoring: started as usual, the app's 30-second witness timer
	// can send its own bookmark between them once the test runs past 30 s (2026-12-07, a full-race browser stage, 41 s).
	if err := startLiveSingleAnchorForTest(a); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { stopApp(t, a) })
	key, err := os.ReadFile(f.keyPath)
	if err != nil {
		t.Fatal(err)
	}
	snap, _ := continuitytest.SnapshotKey(t, f.keyPath)
	const pass = "a passphrase for the successor page test"
	escA := continuitytest.SealedWith(t, key, snap, []byte(pass))
	escB := continuitytest.SealedWith(t, key, snap, []byte(pass))
	anchor := func(id string) {
		t.Helper()
		appendFixtureEvent(t, a, f.keyPath, id)
		if err := a.anchorer.CheckAndAnchor(); err != nil {
			t.Fatalf("anchor %s: %v", id, err)
		}
	}

	page := openInChrome(t, chrome, a.dashboard.Origin(), "/#/settings/backups")
	lines := func(why string) []string {
		t.Helper()
		got, err := page.evalRetry(awaitJS(`
    const root = document.querySelector('[data-backups]');
    last = 'backups=' + !!root + ' stale=' + !!window.__h62stale;
    if (window.__h62stale || !root || !root.querySelector('[data-escrow-line]')) return null;
    return JSON.stringify([...root.querySelectorAll('[data-successor]')].map(p => p.dataset.successor));`, 20000), true, 30*time.Second, 5)
		if err != nil {
			t.Fatalf("%s: %v", why, err)
		}
		var out []string
		if err := json.Unmarshal([]byte(got), &out); err != nil {
			t.Fatalf("%s: the page answered %s", why, got)
		}
		return out
	}
	check := func(sealed []byte, why string) []string {
		t.Helper()
		js := `(async () => {
  const before = document.querySelector('[data-escrow-line]')?.textContent;
  document.querySelector('[data-escrow-open="check"]').click();
  await new Promise(r => setTimeout(r, 200));
  const bytes = Uint8Array.from(atob(` + jsString(base64.StdEncoding.EncodeToString(sealed)) + `), c => c.charCodeAt(0));
  const dt = new DataTransfer(); dt.items.add(new File([bytes], 'escrow.age'));
  document.getElementById('bk-file').files = dt.files;
  document.getElementById('bk-pass2').value = ` + jsString(pass) + `;
  document.getElementById('bk-check').click();
  const t0 = Date.now();
  while (Date.now() - t0 < 60000) {
    await new Promise(r => setTimeout(r, 200));
    if (document.querySelector('#bk-check') === null && document.querySelector('[data-escrow-line]')) break;
  }
  return JSON.stringify([...document.querySelectorAll('[data-successor]')].map(p => p.dataset.successor));
})()`
		got, err := page.eval(js, true, 90*time.Second)
		if err != nil {
			t.Fatalf("%s: %v", why, err)
		}
		var out []string
		if err := json.Unmarshal([]byte(got), &out); err != nil {
			t.Fatalf("%s: the page answered %s", why, got)
		}
		return out
	}
	reload := func(why string) []string {
		t.Helper()

		if _, err := page.eval(`window.__h62stale = true; location.reload(); 'reloading'`, false, 10*time.Second); err != nil {
			t.Fatalf("%s: reload: %v", why, err)
		}
		return lines(why)
	}
	want := func(got []string, why string, w ...string) {
		t.Helper()
		if strings.Join(got, ",") != strings.Join(w, ",") {
			t.Fatalf("%s: the page says %v, want %v", why, got, w)
		}
	}

	if got := lines("before any check"); len(got) != 0 {
		t.Fatalf("before any check the page says %v", got)
	}

	escOld := continuitytest.SealedBeforeTheSuccessor(t, key, snap, []byte(pass))
	want(check(escOld, "an escrow sealed before the successor checked"), "an escrow with no successor key", "checked-no-successor")
	check(escA, "A checked")
	anchor("exp_records_a")
	anchor("exp_witnesses_a")
	want(check(escB, "B checked after A was witnessed"), "a witnessed A in force and B waiting", "record-witnessed", "aside-waiting")

	pending := continuitytest.SuccessorPendingPath(f.keyPath)
	raw, err := os.ReadFile(pending)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pending, raw[:len(raw)/2], 0o600); err != nil {
		t.Fatal(err)
	}
	want(reload("the file set aside cut short"), "a witnessed A in force and the file set aside unreadable", "record-witnessed", "aside-unreadable")

	check(escB, "B checked again")
	anchor("exp_records_b")
	anchor("exp_witnesses_b")
	want(check(escA, "A checked again after B"), "A checked again after B: B in force", "checked-not-in-force", "record-witnessed")

	if _, err := page.command("Emulation.setDeviceMetricsOverride", map[string]any{"width": 390, "height": 844, "deviceScaleFactor": 1, "mobile": false}, 10*time.Second); err != nil {
		t.Fatalf("phone width: %v", err)
	}
	want(reload("at a phone's width"), "at a phone's width", "record-witnessed")
	got, err := page.eval(`JSON.stringify((() => {
  const se = document.scrollingElement || document.documentElement;
  const lines = [...document.querySelectorAll('[data-successor]')];
  return { sideways: se.scrollWidth > se.clientWidth, width: innerWidth,
    lines: lines.map(p => { const r = p.getBoundingClientRect(); return { left: Math.round(r.left), right: Math.round(r.right), h: Math.round(r.height) }; }) };
})())`, false, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	var phone struct {
		Sideways bool
		Width    int
		Lines    []struct{ Left, Right, H int }
	}
	if err := json.Unmarshal([]byte(got), &phone); err != nil {
		t.Fatalf("at a phone's width the page answered %s", got)
	}
	if phone.Width != 390 || phone.Sideways || len(phone.Lines) == 0 {
		t.Fatalf("at a phone's width: %s", got)
	}
	for _, l := range phone.Lines {
		if l.Left < 0 || l.Right > phone.Width || l.H == 0 {
			t.Fatalf("A SUCCESSOR LINE STANDS OUTSIDE A PHONE'S WINDOW: %s", got)
		}
	}
}
