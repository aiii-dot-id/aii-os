package dashboard

import (
	"strings"
	"testing"
)

const pluginRequestButtonPage = `<!doctype html>
<style>__LAYOUT_CSS__</style>
<div class="app"><div class="stack" id="plugins-stack"></div></div>
<script type="module">
import { assert, run } from './__harness.js';
import { S } from './state.js';
import { renderPlugins } from './views/plugins.js';
import { rejectPluginAction } from './views/plugins/catalog.js';
import { sent } from './ws.js';

run(() => {
  window.confirm = () => true;
  const entry = installed => ({ id: 'org.example.memory', title: 'Acme Working Memory', version: '0.5.0', tier: 'T3', category: 'memory',
    summary: 'A bounded working memory.', updated: '2026-09-10', available: true, installed: installed, installed_version: installed ? '0.5.0' : '' });
  const config = installed => ({ plugins: { autoload: 'T1', catalog_url: 'https://plugins.example.test/aiios-plugins.md', catalog_updates: 0,
    catalog: [entry(installed)], installed: [] } });
  S.config = config(false);
  renderPlugins();
  const st = document.getElementById('plugins-stack');
  const btn = act => st.querySelector('[data-plugin="' + act + ':org.example.memory"]');
  const opened = st.querySelector('details[data-catalog]');
  if (opened) opened.open = true;

  // 1. Pressed, it waits for its answer.
  btn('install').click();
  assert(sent.length === 1 && sent[0].plugin.action === 'install', 'Install sent nothing');
  assert(btn('install').disabled && btn('install').textContent.trim() === 'Installing…', 'the pressed Install is not shown waiting');

  // 2. A redraw while it is out keeps it pressed.
  renderPlugins();
  renderPlugins();
  assert(btn('install').disabled, 'A REDRAW GAVE BACK AN INSTALL WHOSE REQUEST IS STILL OUT');
  assert(btn('install').textContent.trim() === 'Installing…', 'a redraw took the busy words from a pressed Install');

  // 3. The host's refusal gives it back, after a redraw replaced nothing.
  assert(rejectPluginAction('req-1') === true, 'the refusal of the Install found no button');
  renderPlugins();
  assert(!btn('install').disabled && btn('install').textContent.trim() === 'Install', 'a refused Install was not given back');

  // 4. Pressed again; a stale answer does not clear it; its own answer does,
  // on the same Install, which is then pressed again and sends again.
  btn('install').click();
  assert(sent.length === 2, 'the second press sent nothing');
  S.pluginActionAnswered?.('req-1');
  renderPlugins();
  assert(btn('install').disabled && btn('install').textContent.trim() === 'Installing…', 'a stale answer cleared the second request');
  S.pluginActionAnswered?.('req-2');
  renderPlugins();
  assert(!btn('install').disabled && btn('install').textContent.trim() === 'Install', 'ITS OWN ANSWER DID NOT GIVE THE INSTALL BACK');
  btn('install').click();
  assert(sent.length === 3 && sent[2].plugin.action === 'install', 'the answered Install, pressed again, sent nothing');
  S.pluginActionAnswered?.('req-3');
  S.config = config(true);
  renderPlugins();
  assert(btn('uninstall') && !btn('uninstall').disabled && btn('uninstall').textContent.trim() === 'Uninstall', 'the installed plugin offers no Uninstall to press');

  // 5. A lost connection gives back what was pressed.
  btn('uninstall').click();
  renderPlugins();
  assert(btn('uninstall').disabled, 'A REDRAW GAVE BACK AN UNINSTALL WHOSE REQUEST IS STILL OUT');
  S.pluginsConnectionLost?.();
  renderPlugins();
  assert(!btn('uninstall').disabled && btn('uninstall').textContent.trim() === 'Uninstall', 'a lost connection left the Uninstall pressed');

  // 6. One plugin drawn in two places shows one press in both, through a
  // redraw, until its answer: an installed plugin's Update (its catalog row
  // and its Manage panel), and the Uninstall and Try again of the pending
  // cards (not started; stopped).
  const every = (act, id) => [...st.querySelectorAll('[data-plugin="' + act + ':' + id + '"]')];
  // Counted while it waits and after its answer: a copy that went missing
  // during the wait fails here, where every() of nothing would pass.
  const pressedAll = (act, id, words, n) => every(act, id).length === n && every(act, id).every(b => b.disabled && b.textContent.trim() === words);
  const givenBack = (act, id, n) => every(act, id).length === n && every(act, id).every(b => !b.disabled);
  const VOICE = 'org.example.voice', ENGINE = 'org.example.engine', STOPPED = 'org.example.stopped';
  S.config = { plugins: { autoload: 'T1', catalog_url: 'https://plugins.example.test/aiios-plugins.md', catalog_updates: 1,
    catalog: [
      { id: VOICE, title: 'Example Voice', version: '2.0.0', tier: 'T2', category: 'voice', summary: 'Talks.', updated: '2026-09-01',
        available: true, installed: true, installed_version: '1.0.0', update_available: true },
      { id: ENGINE, title: 'Example Engine', version: '1.0.0', tier: 'T3', category: 'other', summary: 'Runs.', updated: '2026-09-01',
        available: true, installed: false, pending: 'unstarted', pending_text: 'placed and verified' },
      { id: STOPPED, title: 'Example Stopped', version: '2.0.0', tier: 'T3', category: 'other', summary: 'Waits.', updated: '2026-09-01',
        available: true, installed: false, pending: 'preparing', pending_text: 'stopped' }],
    installed: [{ id: VOICE, version: '1.0.0', tier: 'T2', mode: 'wasm', variant: 'linux-x86_64-wasm', publisher: 'Example Co', publisher_id: 'pub-7',
      family: 'tool', interfaces: ['tools.provider v1'], capabilities: ['net.fetch'], runtime: 'wasm_component',
      package_hash: 'sha256:0123456789abcdef0123456789abcdef', settings: [], grants: { listed: true, read_only: false, auto_confirm: [] } }],
    pending: [
      { id: ENGINE, version: '1.0.0', phase: 'unstarted', summary: 'It runs as this account, signed by Example Co.' },
      { id: STOPPED, version: '2.0.0', phase: 'waiting', summary: 'runtime absent', attempt: 1, last_error: 'the download stopped',
        remedy: 'Try again once the publisher has corrected the release.' }] } };
  renderPlugins();
  assert(every('install', VOICE).length === 2, 'the installed Update is not drawn in two places: ' + every('install', VOICE).length);
  every('install', VOICE)[1].click();
  renderPlugins();
  assert(pressedAll('install', VOICE, 'Installing…', 2), 'AN UPDATE PRESSED IN ONE PLACE IS OFFERED IN THE OTHER, OR GONE: ' + every('install', VOICE).length);
  S.pluginActionAnswered?.('req-' + sent.length);
  renderPlugins();
  assert(every('install', VOICE).length === 2 && every('install', VOICE).every(b => !b.disabled && b.textContent.trim().startsWith('Update')), 'the answered Update was not given back in both places');
  // Each pending plugin's Uninstall is drawn on its catalog row and its
  // card; a stopped download's Try again on its card only.
  for (const [act, id, words, n] of [['uninstall', ENGINE, 'Removing…', 2], ['uninstall', STOPPED, 'Removing…', 2], ['retry', STOPPED, 'Retrying…', 1]]) {
    assert(every(act, id).length === n, act + ' of ' + id + ' is drawn ' + every(act, id).length + ' times, not ' + n);
    every(act, id)[n - 1].click();
    renderPlugins();
    assert(pressedAll(act, id, words, n), 'A PRESSED ' + act.toUpperCase() + ' OF ' + id + ' IS OFFERED AGAIN, OR GONE, AFTER A REDRAW: ' + every(act, id).length);
    assert(rejectPluginAction('req-' + sent.length) === true, 'the refusal of ' + act + ' ' + id + ' found nothing');
    assert(givenBack(act, id, n), 'a refused ' + act + ' of ' + id + ' was not given back in all ' + n + ' places');
  }
});
</script>`

func TestAPluginRequestKeepsItsButtonPressedThroughARedraw(t *testing.T) {
	read := func(name string) []byte {
		t.Helper()
		b, err := staticFS.ReadFile("static/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	page := strings.Replace(pluginRequestButtonPage, "__LAYOUT_CSS__", string(read("layout.css")), 1)
	if page == pluginRequestButtonPage {
		t.Fatal("stylesheet placeholder not substituted")
	}
	runPageInEngines(t, page, map[string][]byte{
		"/views/plugins.js": read("views/plugins.js"),
		"/state.js":         read("state.js"),
		"/util.js":          read("util.js"),
		"/views/settings.js": []byte(`export const saved = [];
export function captureForm(){} export function restoreForm(){} export function forgetForm(){} export function saveConfigSection(section) { saved.push(section); }
export function savebarHTML(section, note) { return '<div class="savebar"><button class="btn" data-save="' + section + '">Save</button><span class="savenote">' + note + '</span></div>'; }
export const sent = [];
export function sendConfigChanges(section, ch) { saved.push(section); sent.push(ch); }
export function configFeedbackHTML() { return ''; }`),
		"/ws.js": []byte(`export const sent = [];
export function send(m) { sent.push(m); return 'req-' + sent.length; }`),
	})
}

func TestAPluginRequestIsAnsweredOnlyByItsOwnFrameOnTheSocket(t *testing.T) {
	page := permissionsPageMarkup + `<script type="module">
import { S } from './state.js';
import { connect } from './ws.js';
import { renderPlugins } from './views/plugins.js';
import { assert, run } from './__harness.js';
` + offerSettingsJS + `run(() => {
 const sockets = [];
 window.setTimeout = () => 1; window.clearTimeout = () => {};
 window.confirm = () => true;
 window.WebSocket = class {
   constructor() { this.readyState = 0; this.frames = []; sockets.push(this); }
   send(bytes) { this.frames.push(JSON.parse(bytes)); }
   recv(frame) { this.onmessage({ data: JSON.stringify(frame) }); }
 };
 const config = () => { const c = ` + permissionsPageConfigJS + `;
   c.plugins.catalog_url = 'https://plugins.example.test/aiios-plugins.md';
   c.plugins.catalog = [{ id: 'org.example.memory', title: 'Acme Working Memory', version: '0.5.0', tier: 'T3', category: 'memory',
     summary: 'A bounded working memory.', updated: '2026-09-10', available: true, installed: false, installed_version: '' }];
   return c; };
 S.view = 'plugins'; S.identityExists = true; S.providersLoaded = true; S.config = config(); S.tools = [];
 connect(); const socket = sockets.at(-1); socket.readyState = 1; socket.onopen();
 renderPlugins();
 const btn = () => document.querySelector('[data-plugin="install:org.example.memory"]');
 const asked = () => socket.frames.filter(f => f.type === 'plugin' && f.plugin && f.plugin.action === 'install');
 const waiting = () => btn() && btn().disabled && btn().textContent.trim() === 'Installing…';
 const offered = () => btn() && !btn().disabled && btn().textContent.trim() === 'Install';
 assert(offered(), 'no Install to press');

 btn().click();
 assert(asked().length === 1 && asked()[0].request_id && waiting(), 'the press did not send one request and wait');
 const own = asked()[0].request_id;

 socket.recv({ type: 'config', request_id: own + '-other', config: config() });
 assert(waiting(), 'A CONFIGURATION ANSWERING ANOTHER REQUEST GAVE BACK THE PRESSED INSTALL');
 socket.recv({ type: 'config', config: config() });
 assert(waiting(), 'A CONFIGURATION ANSWERING NO REQUEST GAVE BACK THE PRESSED INSTALL');

 socket.recv({ type: 'config', request_id: own, config: config() });
 assert(offered(), 'ITS OWN CONFIGURATION FRAME DID NOT GIVE THE INSTALL BACK');

 btn().click();
 assert(asked().length === 2 && waiting(), 'the second press did not send and wait');
 socket.recv({ type: 'error', request_id: asked()[1].request_id + '-other', message: 'fixture: another request' });
 assert(waiting(), 'AN ERROR UNDER ANOTHER REQUEST GAVE BACK THE PRESSED INSTALL');
 socket.recv({ type: 'error', request_id: asked()[1].request_id, message: 'fixture: refused' });
 assert(offered(), 'the host error under its request id did not give the Install back');
});
</script>`
	runPageInEngines(t, page, permissionsPageModules(t))
}
