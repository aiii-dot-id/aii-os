package app

import (
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"
	"time"
)

// A SAFE START WITH NOTHING TO MOUNT IS NOT FIRST RUN, AND SAYS WHY IT HOLDS, in a real Chrome on the real host. The key is gone, the record is there, and there is no
// database to mount read-only, so the start serves the empty in-memory view (safeboot.go): no name, no counts.
// The page must still take the identity as born (the status's born, never its name), so it is not
// first run, and the continuity frame, which a born status asks for, must arrive and say the
// mode is SAFE, and the presence line on the screen must say so: "SAFE — record frozen".
func TestASafeStartWithNothingToMountIsNotFirstRunAndSaysWhy(t *testing.T) {
	chrome := needChrome(t)
	dir := t.TempDir()
	keyPath, ledgerPath, dbPath := birthFixture(t, dir, "Unnamed")
	for _, p := range []string{dbPath, dbPath + "-wal", dbPath + "-shm"} {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
	}
	// The key gone and the record here: SAFE before anything is opened (boot.go, the key's page), the start
	// that serves the empty view.
	if err := os.Remove(keyPath); err != nil {
		t.Fatal(err)
	}

	a := New(safebootConfig(t, dir, "Unnamed", keyPath, ledgerPath, dbPath))
	if err := startLiveUnseededForTest(a); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { stopApp(t, a) })
	if _, safe := a.SafeMode(); !safe {
		t.Fatal("rig: the start is not SAFE")
	}
	if _, err := os.Stat(dbPath); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("rig: a database is there to mount (%v); this start must serve the empty view", err)
	}
	st, err := a.buildLiveHandler().GetStats()
	if err != nil {
		t.Fatalf("the status the host sends: %v", err)
	}
	if !st.Born || st.Name != "" || st.BeliefCount != 0 {
		t.Fatalf("the status the host sends says born %v, name %q, %d beliefs; want born, no name, none", st.Born, st.Name, st.BeliefCount)
	}

	page := openInChrome(t, chrome, a.dashboard.Origin(), "/")
	if _, err := page.eval(`(async () => { window.__s = (await import('/state.js')).S; return 'bound'; })()`, true, 10*time.Second); err != nil {
		t.Fatalf("bind the page's state: %v", err)
	}
	got, err := page.evalRetry(awaitJS(`
    const S = window.__s, st = document.getElementById('p-state');
    last = 'presence=' + (st && st.textContent.trim()) + ' frames=' + JSON.stringify(S && S.pageFrames) + ' cont=' + JSON.stringify(S && S.cont);
    if (!S || !st || st.textContent.trim() === 'connecting') return null;
    if (document.body.classList.contains('first-run')) return 'FAIL the page is first run';
    const first = document.getElementById('firstboot');
    if (first && first.classList.contains('on')) return 'FAIL the first-run screen is on';
    if (!(S.pageFrames && S.pageFrames.continuity) || !S.cont) return null;
    if (String(S.cont.mode).toLowerCase() !== 'safe') return 'FAIL the continuity frame says mode ' + JSON.stringify(S.cont.mode);
    // The words on the screen, not the frame alone: the presence line says SAFE.
    const said = st.textContent.replace(/\s+/g, ' ').trim(), r = st.getClientRects();
    if (!r.length || getComputedStyle(st).visibility === 'hidden') return 'FAIL the presence line is not on the screen: ' + JSON.stringify(said);
    if (said !== 'SAFE — record frozen') return 'FAIL the presence line says ' + JSON.stringify(said);
    return 'ok';`, 20000), true, 30*time.Second, 5)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got, "ok") {
		t.Fatalf("a SAFE start with nothing to mount: %s", got)
	}
}
