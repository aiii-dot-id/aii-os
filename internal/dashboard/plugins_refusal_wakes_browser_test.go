package dashboard

import "testing"

const pluginsRefusalWakesPage = `<!doctype html>
<div class="app"><div class="stack" id="plugins-stack"></div></div>
<script type="module">
import { assert, run } from './__harness.js';
import { S } from './state.js';
import { renderPlugins } from './views/plugins.js';

run(() => {
  const card = (id, refusal) => ({ id: id, version: '0.1.0', phase: 'refused', summary: 'plugin ' + id + ' 0.1.0: refused', refusal: refusal });
  const row = id => ({ id: id, version: '0.1.0', tier: 'T0', summary: 'a plugin', available: true, pending: 'refused', pending_text: 'plugin ' + id + ' 0.1.0: refused' });
  const ids = ['org.example.size', 'org.example.ready', 'org.example.pattern', 'org.example.fault', 'org.example.plain'];
  S.config = { plugins: { autoload: 'T2', skips: [], installed: [], catalog_dir: '/catalog', catalog: ids.map(row), pending: [
    card('org.example.size', { stage: 'register', class: 'permanent', cause: 'the argument schema is 1034 bytes',
      remedy: 'An operation\'s argument schema is 1034 bytes, over the 512 this host takes (plugins.runtime.max_input_schema_bytes): install a release whose schema fits, or raise the setting.',
      wakes_on: ['package', 'config'] }),
    card('org.example.ready', { stage: 'readiness', class: 'permanent', cause: 'the engine was not ready in time',
      remedy: 'It did not become ready in time. Its 5 attempts are spent, and it is not tried again on its own.', wakes_on: ['package', 'config'] }),
    card('org.example.pattern', { stage: 'register', class: 'permanent', cause: 'pattern length 574 exceeds limit of 512 bytes',
      remedy: 'The package\'s own files refuse it the same way on every attempt; install a corrected release.', wakes_on: ['package'], host_limit: true }),
    card('org.example.fault', { stage: 'register', class: 'permanent', cause: 'two declared methods sanitize to the same tool name',
      remedy: 'The package\'s own files refuse it the same way on every attempt; install a corrected release.', wakes_on: ['package'], package_fault: true }),
    card('org.example.plain', { stage: 'register', class: 'permanent', cause: 'refused' }),
  ] } };
  renderPlugins();
  const root = document.getElementById('plugins-stack');
  const pending = id => root.querySelector('.card.prep[data-pending="' + id + '"]');
  const catRow = id => root.querySelector('.store-row[data-entry="' + id + '"]');
  const retry = el => !!(el && el.querySelector('[data-plugin="retry:' + el.getAttribute(el.hasAttribute('data-pending') ? 'data-pending' : 'data-entry') + '"]'));
  for (const id of ids) {
    assert(pending(id), 'a pending card for ' + id + ': ' + root.textContent);
    assert(catRow(id), 'a catalogue row for ' + id + ': ' + root.textContent);
  }
  const text = id => pending(id).textContent;

  // The size refusal: the host looks again when the limits change, the
  // remedy says what to change, and Try again stays on both surfaces.
  assert(text('org.example.size').includes('It is looked at again on its own when the plugin limits change.'), 'the size refusal says what makes the host look again: ' + text('org.example.size'));
  assert(text('org.example.size').includes('raise the setting'), 'the size refusal keeps the host\'s remedy: ' + text('org.example.size'));
  assert(!text('org.example.size').includes('nothing retries on its own'), 'the size refusal is not said to need a hand: ' + text('org.example.size'));
  assert(retry(pending('org.example.size')) && retry(catRow('org.example.size')), 'the size refusal keeps Try again on the card and the row');

  // The readiness budget, the same inputs: the line names no setting it
  // does not have, and the remedy is the host's own.
  assert(text('org.example.ready').includes('It is looked at again on its own when the plugin limits change.'), 'the spent readiness budget says the same trigger: ' + text('org.example.ready'));
  assert(text('org.example.ready').includes('Its 5 attempts are spent'), 'the spent readiness budget keeps its own remedy: ' + text('org.example.ready'));
  assert(!/setting named|named above/.test(text('org.example.ready')), 'no setting is pointed at that the remedy does not name: ' + text('org.example.ready'));
  assert(retry(pending('org.example.ready')) && retry(catRow('org.example.ready')), 'the spent readiness budget keeps Try again on the card and the row');

  // The pattern budget: no Try again on either surface, and the line says
  // what gets past it.
  assert(text('org.example.pattern').includes('This host refuses these same files the same way every time, and nothing retries on its own. A release that fits, or a host with a larger limit, gets past it.'), 'the pattern budget says the same bytes meet it every time: ' + text('org.example.pattern'));
  assert(!retry(pending('org.example.pattern')), 'the pattern budget offers no Try again on its pending card');
  assert(!retry(catRow('org.example.pattern')), 'the pattern budget offers no Try again on its catalogue row');
  assert(pending('org.example.pattern').querySelector('[data-plugin="uninstall:org.example.pattern"]'), 'the pattern budget can still be removed');

  // A fault of the package itself: only a corrected release, no larger
  // limit, and no Try again on either surface.
  assert(text('org.example.fault').includes('These same files are refused the same way every time, and nothing retries on its own. Only a corrected release gets past it.'), 'a fault of the package says only a corrected release gets past: ' + text('org.example.fault'));
  assert(!text('org.example.fault').includes('larger limit'), 'a fault of the package says nothing of a larger limit: ' + text('org.example.fault'));
  assert(!retry(pending('org.example.fault')), 'a fault of the package offers no Try again on its pending card');
  assert(!retry(catRow('org.example.fault')), 'a fault of the package offers no Try again on its catalogue row');
  assert(pending('org.example.fault').querySelector('[data-plugin="uninstall:org.example.fault"]'), 'a fault of the package can still be removed');

  // Neither: the sentence it had, and Try again on both.
  assert(text('org.example.plain').includes('Nothing is downloading and nothing retries on its own. Fix what the reason names and try again, or remove it.'), 'a refusal naming neither keeps its sentence: ' + text('org.example.plain'));
  assert(retry(pending('org.example.plain')) && retry(catRow('org.example.plain')), 'a refusal naming neither keeps Try again on the card and the row');
});
</script>`

func TestARefusedCardSaysWhatTheHostDoesNextInBrowser(t *testing.T) {
	runPageInEngines(t, pluginsRefusalWakesPage, map[string][]byte{
		"/views/settings.js": []byte(`export const saved = []; export function captureForm(){} export function restoreForm(){} export function forgetForm(){} export function saveConfigSection(s) { saved.push(s); }
export function savebarHTML(section, note) { return '<div class="savebar"><button class="btn" data-save="' + section + '">Save</button><span class="savenote">' + note + '</span></div>'; }
export const sent = []; export function sendConfigChanges(s, ch) { saved.push(s); sent.push(ch); }
export function configFeedbackHTML() { return ''; }`),
		"/ws.js": []byte(`export function send() {}`),
	})
}
