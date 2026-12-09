package dashboard

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/sections"
)

const aboutNamedDriverJS = `
const report = text => fetch('/__result', { method: 'POST', body: text, keepalive: true });
const until = async (ok, ms) => { for (let i = 0; i * 50 < (ms || 10000) && !ok(); i++) await new Promise(r => setTimeout(r, 50)); return ok(); };
const frame = () => document.querySelector('iframe.section-frame[title="About"]');
const shown = el => el && el.getClientRects().length > 0 && getComputedStyle(el).visibility !== 'hidden';
let held = '', showing = '', read = null;
window.addEventListener('message', e => {
  if (!e.data || !frame() || frame().contentWindow !== e.source) return;
  if (e.data.type === 'section-holds') { held = e.data.text || ''; showing = e.data.view; }
  if (e.data.type === 'a11y') read = e.data;
});
const p = [], seen = [];
// readAt opens hash, waits for its view and for state(held), then reads the view and wants want as its name.
const readAt = async (hash, view, label, state, ok, want) => {
  location.hash = hash;
  if (!await until(() => shown(frame()) && showing === view, 20000)) { p.push(label + ': About did not show ' + view + ' (it shows ' + (showing || 'nothing') + ')'); return false; }
  if (!await until(() => ok(held), 20000)) { p.push(label + ': the ' + state + ' state was not reached; the view holds ' + JSON.stringify(held.slice(0, 160))); return false; }
  read = null;
  frame().contentWindow.postMessage({ type: 'a11y' }, '*');
  if (!await until(() => read)) { p.push(label + ': the frame did not answer'); return false; }
  const r = read;
  if (r.view !== view) p.push(label + ': the frame answered for ' + r.view);
  else if (r.own !== want) p.push(label + ': in the ' + state + ' state the place is not named ' + want + ': its own name "' + r.own + '", heading "' + r.heading + '", region "' + r.region + '", ' + r.controls + ' controls, and ' + (r.candidates || []).join(' | ') + '; sections ' + JSON.stringify(r.sections || []) + '; the view: ' + r.dom);
  if (r.unnamed.length) p.push(label + ': a control has no name: ' + r.unnamed.join(' | '));
  if (r.dangling.length) p.push(label + ': in the ' + state + ' state a name refers to what is not there: ' + r.dangling.join(' | '));
  seen.push(label + ' (' + state + '): "' + r.own + '"');
  return r;
};
const nothing = t => t.trim() === '';
(async () => {
  await until(() => document.getElementById('send-btn') && (document.getElementById('p-state') || {}).textContent);
  if (SCENE === 'cold') {
    await readAt('#/identity/who', 'view-identity', 'who', 'cold', nothing, 'Who they are');
    await readAt('#/identity/experiences', 'view-experiences', 'experiences', 'cold', nothing, 'Experiences');
    // The host's answer goes only now, after both views were read with nothing drawn.
    await fetch('/__release', { method: 'POST' });
    await readAt('#/identity/experiences', 'view-experiences', 'experiences', 'populated', t => /A long day\./.test(t), 'Experiences');
    await readAt('#/identity/who', 'view-identity', 'who', 'populated', t => /I keep a careful eye on what changes\./.test(t), 'Who they are');
  } else if (SCENE === 'empty') {
    await readAt('#/identity/experiences', 'view-experiences', 'experiences', 'empty', t => /No experiences yet\./.test(t), 'Experiences');
    const r = await readAt('#/identity/between', 'view-between', 'between', 'empty', t => /From your next visit/.test(t), 'Between you');
    if (r && r.labels.some(l => l.startsWith('between__changes->'))) p.push('between: in the empty state the changes section refers to a heading before it has one: ' + r.labels.join(' | '));
  } else if (!sessionStorage.getItem('aii.test.visited')) {
    // A visit three days ago, kept as the page keeps one, set after this page has kept its own (the time at its
    // first drawing, the record place once continuity comes), so its own cannot overwrite it; then the page is
    // opened anew (not reloaded, which would keep this visit's arrival).
    if (!await until(() => localStorage.getItem('aii.lastSeenAt') !== null && localStorage.getItem('aii.lastSeenSeq') !== null, 20000)) {
      report('FAIL: at ' + innerWidth + ': between: this page did not keep its own visit, so the visit of three days ago was not set');
      return;
    }
    localStorage.setItem('aii.lastSeenAt', String(Date.now() - 3 * 86400000));
    localStorage.setItem('aii.lastSeenSeq', '1');
    sessionStorage.setItem('aii.test.visited', '1');
    location.assign('/?visited');
    return;
  } else {
    const r = await readAt('#/identity/between', 'view-between', 'between', 'visited', t => /Since your last visit, 3 days ago/.test(t), 'Between you');
    if (r && !r.labels.includes('between__changes->Since your last visit, 3 days ago')) p.push('between: in the visited state the changes section does not refer to its heading: ' + r.labels.join(' | '));
  }
  report(p.length ? 'FAIL: at ' + innerWidth + ': ' + p.join('\n  - ') : 'OK\n' + SCENE + ' at ' + innerWidth + ': ' + seen.join('; '));
})().catch(e => report('FAIL: the driver stopped: ' + ((e && e.message) || e)));
`

func TestAboutsViewsAreNamedInEachOfTheirStates(t *testing.T) {
	for _, scene := range []string{"cold", "empty", "visited"} {
		for _, size := range []struct{ w, h int }{{1280, 800}, {390, 844}} {
			t.Run(fmt.Sprintf("%s/%dx%d", scene, size.w, size.h), func(t *testing.T) {

				var mu sync.Mutex
				var gate chan struct{}
				release := func() {
					mu.Lock()
					defer mu.Unlock()
					select {
					case <-gate:
					default:
						close(gate)
					}
				}
				routes := map[string]http.HandlerFunc{"/__release": func(w http.ResponseWriter, r *http.Request) {
					release()
					w.WriteHeader(http.StatusNoContent)
				}}
				driver := strings.Replace(aboutNamedDriverJS, "SCENE", "'"+scene+"'", -1)
				runDashboardSized(t, func(t *testing.T) *Server {
					mu.Lock()
					g := make(chan struct{})
					gate = g
					mu.Unlock()
					t.Cleanup(release)
					about, err := builtInAboutTree()
					if err != nil {
						t.Fatal(err)
					}
					reg := sections.NewRegistry()
					built := builtInSection(t, "about")
					built.FS = reportingTree{about}
					if err := reg.Register(built); err != nil {
						t.Fatal(err)
					}
					h := aboutHandler()
					full := h.GetIdentity
					h.GetIdentity = func() (*IdentityState, error) {
						switch scene {
						case "cold":
							<-g
							return full()
						case "visited":
							return full()
						}
						id, err := full()
						if err == nil {
							id.Experiences = []ExperienceItem{}
							id.Relationships = []RelationshipItem{}
						}
						return id, err
					}
					s := New("127.0.0.1", 0, h)
					s.SetSections(reg)
					return s
				}, "/", driver, size.w, size.h, routes)
			})
		}
	}
}
