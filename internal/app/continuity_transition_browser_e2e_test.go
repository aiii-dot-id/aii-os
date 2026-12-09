package app

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/tlsfault"
)

// The real Verification panel and presence strip on two already-open pages.
// Count any continuity request the pages make after their first read. A page
// reloading or polling its way out of stale information cannot pass this.
func TestMountedVerificationPagesFollowTheLivePosture(t *testing.T) {
	chrome := needChrome(t)
	dir := t.TempDir()
	key, record, db := birthFixture(t, dir, "MountedFixture")
	cfg := safebootConfig(t, dir, "MountedFixture", key, record, db)
	t.Chdir(dir)
	a := New(cfg)
	if err := startLiveForTest(a); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stopApp(t, a) })

	var pages []*cdp
	const rig = `
	    const rows = [...document.querySelectorAll('[data-record-state] .kv')];
	    const row = rows.find(el => el.querySelector('span')?.textContent === 'mode');
	    const mode = row?.querySelector('b')?.textContent || '';
	    const strip = document.querySelector('#p-state')?.textContent || '';
	    const cleared = document.querySelector('[data-safe-cleared]')?.textContent || '';
	    last = JSON.stringify({mode,strip,cleared,reads:window.h11ContinuityReads});`
	for i := 0; i < 2; i++ {
		page := openInChrome(t, chrome, a.dashboard.Origin(), "/#/settings/technical/verification")
		got, err := page.evalRetry(awaitJS(rig+`return mode === 'normal' && strip.includes('present') ? 'ready' : null;`, 10000), true, 15*time.Second, 2)
		if err != nil || got != "ready" {
			t.Fatalf("initial page %d: %s (%v)", i, got, err)
		}
		_, err = page.eval(`(()=>{window.h11ContinuityReads=0; const orig=WebSocket.prototype.send;
		WebSocket.prototype.send=function(data){if(typeof data==='string'){const m=JSON.parse(data);
		if(m.type==='query' && m.query==='continuity') window.h11ContinuityReads++;} return orig.call(this,data)};return 'armed'})()`, false, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		pages = append(pages, page)
	}
	check := func(mode, strip, reason, cleared string) {
		t.Helper()
		for i, page := range pages {
			test := fmt.Sprintf(`return (mode === %q || mode.startsWith(%q + ' — ')) && strip.includes(%q) &&
			mode.includes(%q) && cleared === %q && window.h11ContinuityReads === 0 ? 'shown' : null;`, mode, mode, strip, reason, cleared)
			got, err := page.evalRetry(awaitJS(rig+test, 4500), true, 7*time.Second, 1)
			if err != nil || got != "shown" {
				t.Fatalf("page %d: want %q on the already-mounted strip, got %s (%v)", i, mode, got, err)
			}
		}
	}
	for i := 0; i < 3; i++ {
		a.witnessAttempt(errors.New("fixture witness dark"))
	}
	check("degraded_witness", "degraded", "", "")
	a.witnessAttempt(&tlsfault.Fault{Host: "fixture.invalid", Reason: tlsfault.KeyNotPinned})
	check("degraded_witness", "degraded", "fixture.invalid", "")
	a.witnessAttempt(nil)
	check("normal", "present", "", "")
	a.enterSafe("fixture record integrity failed")
	check("safe", "SAFE", "fixture record integrity failed", "")
	a.sayHeldCauseCleared("fixture cause cleared")
	check("safe", "SAFE", "fixture record integrity failed", "fixture cause cleared")
}
