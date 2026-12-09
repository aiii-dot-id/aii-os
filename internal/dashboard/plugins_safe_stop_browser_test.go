package dashboard

import (
	"strings"
	"testing"
)

// A native plugin SAFE stops is held on the plugins page with the host's
// sentence for how far its stop has got — stopping, stopped (only once its
// child is reaped) or not stopped, with why — and nothing to press: it can
// start again at the next start that passes, which no button on this page
// is. A plugin the hold only keeps from starting keeps its own held card,
// which says it is activated when the hold ends.
const pluginSafeStopPage = `<!doctype html>
<style>__LAYOUT_CSS__</style>
<div class="app"><div class="stack" id="plugins-stack"></div></div>
<script type="module">
import { assert, run } from './__harness.js';
import { S } from './state.js';
import { renderPlugins } from './views/plugins.js';

run(() => {
  const words = {
    stopping: 'Stopping, because SAFE began.',
    stopped: 'Stopped when SAFE began. It can start again at the next start that passes.',
    not_stopped: 'SAFE began, and stopping it did not complete: containment cleanup: the job would not close. Its tools are not offered.',
  };
  const held = 'the identity is in SAFE — nothing new is activated while its integrity is unverified (the chain does not verify)';
  const pending = Object.keys(words).map(state => ({ id: 'org.example.' + state, version: '1.0.0', phase: 'held', safe_stop: state, summary: words[state] }));
  pending.push({ id: 'org.example.module', version: '1.0.0', phase: 'held', summary: held });
  S.config = { plugins: { autoload: 'T1', catalog: pending.map(p => ({ id: p.id, version: '1.0.0', tier: 'T3', available: true, installed: false, pending: 'held', pending_text: p.summary })), pending, installed: [] } };
  renderPlugins();
  const st = document.getElementById('plugins-stack');
  for (const state of Object.keys(words)) {
    const card = st.querySelector('[data-pending="org.example.' + state + '"]');
    assert(card !== null, 'no card for the plugin SAFE is stopping (' + state + ')');
    const said = card.querySelector('[data-safe-stop="' + state + '"]');
    assert(said !== null && said.textContent === words[state], 'the card does not say how far the stop has got (' + state + '): ' + card.textContent);
    assert(!card.textContent.includes('Nothing to click') && !card.textContent.includes('when the hold ends'), 'a plugin SAFE stopped is told it starts when the hold ends: ' + card.textContent);
    assert(card.querySelector('button') === null, 'a plugin SAFE stopped offers something to press: ' + card.innerHTML);
    assert(card.textContent.includes('held'), 'the card is not named held: ' + card.textContent);
  }
  const module = st.querySelector('[data-pending="org.example.module"]');
  assert(module !== null && module.querySelector('[data-safe-stop]') === null && module.textContent.includes(held) &&
    module.textContent.includes('Nothing to click: it is activated on its own when the hold ends.'), 'the hold-only card changed: ' + (module && module.textContent));
  const row = st.querySelector('[data-entry="org.example.stopped"]');
  assert(row !== null && row.textContent.includes('held — ' + words.stopped), 'the catalog row does not carry the stop: ' + (row && row.textContent));
});
</script>`

func TestAPluginSAFEStoppedSaysHowFarItsStopHasGot(t *testing.T) {
	read := func(name string) []byte {
		t.Helper()
		b, err := staticFS.ReadFile("static/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	page := strings.Replace(pluginSafeStopPage, "__LAYOUT_CSS__", string(read("layout.css")), 1)
	if page == pluginSafeStopPage {
		t.Fatal("stylesheet placeholder not substituted")
	}
	runPageInEngines(t, page, map[string][]byte{
		"/views/plugins.js": read("views/plugins.js"),
		"/state.js":         read("state.js"),
		"/util.js":          read("util.js"),
		"/views/settings.js": []byte(`export function captureForm(){} export function restoreForm(){} export function forgetForm(){} export function saveConfigSection() {}
export function savebarHTML(section, note) { return '<div class="savebar"><button class="btn" data-save="' + section + '">Save</button><span class="savenote">' + note + '</span></div>'; }
export function sendConfigChanges() {}
export function configFeedbackHTML() { return ''; }`),
		"/ws.js": []byte(`export const frames = []; export function send(f) { frames.push(f); return 'req'; }`),
	})
}
