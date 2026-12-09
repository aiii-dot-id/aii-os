package dashboard

import (
	"strings"
	"testing"
)

const settingsFocusedSelectPage = substratePageMarkup + `<script type="module">
import { S } from './state.js';
import { frames } from './ws.js';
import { renderSettings, acceptSettingsConfig } from './views/settings.js';
import { assert, run } from './__harness.js';
run(() => {
  const el = id => document.getElementById(id);
  S.identityExists = true;
  S.view = 'settings';
  S.providersLoaded = true;
  S.providers = [{ name: 'alpha', models: ['a1', 'a2'], chat: true }, { name: 'beta', default: true, models: ['b1'], chat: true }];
  S.config = { llm: { provider: 'alpha', model: 'a1', resolved_provider: 'alpha', resolved_model: 'a1', timeout_seconds: 120, probe_timeout_seconds: 20 },
    prompt: { max_tokens: 1000, recent_turns: 5 }, dashboard: { host: '127.0.0.1', port: 8180, tls: false } };
  renderSettings();

  // W4: the focused provider select, its choices unchanged, through three frames.
  const select = el('cfg-provider');
  const options = [...select.options];
  select.focus();
  const watch = new MutationObserver(() => {});
  watch.observe(select, { childList: true, subtree: true, characterData: true });
  const moved = new MutationObserver(() => {});
  moved.observe(el('settings-stack'), { childList: true, subtree: true });
  for (let i = 0; i < 3; i++) {
    S.config = { ...S.config, llm: { ...S.config.llm, timeout_seconds: 130 + i } };
    renderSettings();
  }
  const written = watch.takeRecords().length;
  const putBack = moved.takeRecords().flatMap(r => [...r.addedNodes, ...r.removedNodes]).filter(n => n === select || (n.contains && n.contains(select)));
  watch.disconnect(); moved.disconnect();
  assert(el('cfg-timeout').value === '132', 'the page did not follow the frames: ' + el('cfg-timeout').value);
  assert(el('cfg-provider') === select && select.isConnected && putBack.length === 0, 'the focused provider select was taken out of the document');
  assert(written === 0, 'frames that left its choices alone wrote the focused select ' + written + ' time(s)');
  assert([...select.options].every((o, i) => o === options[i]) && select.options.length === options.length, 'the focused select\'s options were replaced');
  assert(document.activeElement === select && select.value === 'alpha', 'the focused select lost focus or its value');
  // A newer frame selects another provider from the same choices: the focused,
  // clean select follows it, and its option nodes are still not written
  //.
  const watch2 = new MutationObserver(() => {});
  watch2.observe(select, { childList: true, subtree: true, characterData: true });
  S.config = { ...S.config, llm: { ...S.config.llm, provider: 'beta', resolved_provider: 'beta', timeout_seconds: 135 } };
  renderSettings();
  const written2 = watch2.takeRecords().length;
  watch2.disconnect();
  assert(el('cfg-timeout').value === '135', 'the page did not follow the provider frame');
  assert(el('cfg-provider') === select && written2 === 0 && [...select.options].every((o, i) => o === options[i]), 'a frame that only moved the selection wrote the focused select ' + written2 + ' time(s)');
  assert(select.value === 'beta' && document.activeElement === select, 'the focused clean select did not follow the frame\'s provider: ' + select.value);
  select.blur();

  // W3, compound: a newer edit being typed when the first save's answer arrives.
  const model = el('cfg-model');
  model.focus();
  model.value = 'first'; model.dispatchEvent(new Event('input', { bubbles: true }));
  document.querySelector('[data-save="llm"]').click();
  const sent = frames.filter(f => f.type === 'config_set').at(-1);
  assert(sent && sent.config['llm.model'] === 'first', 'the first edit was not the one saved');
  model.value = 'second-typed'; model.dispatchEvent(new Event('input', { bubbles: true }));
  model.setSelectionRange(2, 7);
  // The answer is the configuration as saved: every value the save sent, so the
  // save is verified and its edits are finished (finishEditor), which is where a
  // newer edit must be told apart from the one sent.
  const answer = JSON.parse(JSON.stringify(S.config));
  for (const [path, v] of Object.entries(sent.config)) {
    if (path === 'overrides_digest') continue;
    const [a, b, more] = path.split('.');
    assert(b && more === undefined, 'rig: a sent path the answer cannot carry: ' + path);
    answer[a] = { ...answer[a], [b]: v };
  }
  answer.llm.resolved_model = 'first';
  S.config = answer;
  assert(acceptSettingsConfig(sent.request_id), 'the save was not acknowledged');
  renderSettings();
  assert(el('cfg-model') === model && model.isConnected, 'the focused model field was replaced');
  assert(model.value === 'second-typed', 'the save\'s answer took the newer edit: ' + model.value);
  // The redraw that carried the answer says the save was verified and that a
  // newer edit remains: the answer reached finishEditor, where the newer edit
  // is told apart from the one sent.
  const said = el('settings-stack').textContent;
  assert(said.includes('Newer edits remain unsaved'), 'the answer was not taken as a verified save with a newer edit: ' + said.slice(0, 400));
  assert(document.activeElement === model && model.selectionStart === 2 && model.selectionEnd === 7, 'the answer took the focus or the selection');
});
</script>`

func TestAFocusedChoiceAndANewerEditSurviveTheAnswers(t *testing.T) {
	runPageInEngines(t, settingsFocusedSelectPage, settingsDraftModules(t))
}

const settingsFocusedRoutePage = `<!doctype html><html><body><div id="settings-stack"></div>
<script type="module">
import { S } from '/state.js';
import { renderSettings } from '/views/settings.js';
import { run } from '/__harness.js';
run(async (assert) => {
  const config = movesWith => ({ llm: {}, speech: {}, prompt: {}, witness: {}, logs: {}, agency: {}, plugins: {}, updates: {}, restart_required: [],
    dashboard: { host: '127.0.0.1', port: 8181, tls: true, require_token: true }, secrets_ok: true,
    public_name: { status: 'issued', name: 'ui.abc.id.example.test', origin: 'https://ui.abc.id.example.test', direct_origin: 'https://ui.abc.id.example.test', route_mode: 'direct',
      moves_with: movesWith, relays: [{ name: 'relay.example.test', port: 443, origin: 'https://ui.abc.id.example.test' }, { name: 'far.example.test', port: 9443, origin: 'https://ui.abc.id.example.test:9443' }] } });
  S.view = 'settings'; S.providersLoaded = true; S.providers = []; S.connected = true;
  S.config = config([]);
  renderSettings();
  S.settingsSection('dashboard'); S.requestSettingsSection(); renderSettings();
  // The route stands in a disclosure that starts folded: open it as the
  // operator does, and wait for its toggle to be recorded, so it stays open
  // across the redraw.
  const more = document.querySelector('[data-route-more]');
  const toggled = new Promise(resolve => more.addEventListener('toggle', resolve, { once: true }));
  more.open = true;
  await toggled;
  const route = document.getElementById('cfg-route');
  route.focus();
  assert(document.activeElement === route, 'rig: the route select has focus before the frame');
  route.value = 'relay:far.example.test:9443';
  route.dispatchEvent(new Event('change', { bubbles: true }));
  const said = () => document.querySelector('[data-route-move]').textContent;
  assert(said().includes(':9443') && !said().includes('webhooks of plug.example'), 'the move to the far relay was not said as it stands: ' + said());
  S.config = config(['webhooks of plug.example']);
  renderSettings();
  const now = document.getElementById('cfg-route');
  assert(now.value === 'relay:far.example.test:9443' && document.activeElement === now, 'the focused draft route was lost');
  assert(said().includes('webhooks of plug.example'), 'the warning under the focused route did not follow the frame: ' + said());
});
</script></body></html>`

func TestAFocusedRouteChoiceSaysWhatItsOptionsNowCarry(t *testing.T) {
	runPageInEngines(t, settingsFocusedRoutePage, focusedRouteModules(t))
}

func focusedRouteModules(t *testing.T) map[string][]byte {
	t.Helper()
	modules := map[string][]byte{}
	for _, path := range []string{"static/views/settings.js", "static/views/model-picker.js", "static/util.js"} {
		data, err := staticFS.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		modules["/"+strings.TrimPrefix(path, "static/")] = data
	}
	modules["/state.js"] = []byte(`export const S = { providers: [], config: null, providersLoaded: false };`)
	modules["/ws.js"] = []byte(`export const sent = []; let n = 0; export function send(m) { m.request_id = 'r' + (++n); sent.push(m); return m.request_id; } export function query() { return 'req-1'; }`)
	modules["/sandbox.js"] = []byte(`export function sandboxCardHTML() { return ''; } export function wireSandboxCard() {}`)
	return modules
}

const settingsRouteHandlerPage = `<!doctype html><html><body><div id="settings-stack"></div>
<script type="module">
import { S } from '/state.js';
import { renderSettings } from '/views/settings.js';
import { run } from '/__harness.js';
run(async (assert) => {
  const config = movesWith => ({ llm: {}, speech: {}, prompt: {}, witness: {}, logs: {}, agency: {}, plugins: {}, updates: {}, restart_required: [],
    dashboard: { host: '127.0.0.1', port: 8181, tls: true, require_token: true }, secrets_ok: true,
    public_name: { status: 'issued', name: 'ui.abc.id.example.test', origin: 'https://ui.abc.id.example.test', direct_origin: 'https://ui.abc.id.example.test', route_mode: 'direct',
      moves_with: movesWith, relays: [{ name: 'relay.example.test', port: 443, origin: 'https://ui.abc.id.example.test' }, { name: 'far.example.test', port: 9443, origin: 'https://ui.abc.id.example.test:9443' }] } });
  S.view = 'settings'; S.providersLoaded = true; S.providers = []; S.connected = true;
  S.config = config([]);
  renderSettings();
  S.settingsSection('dashboard'); S.requestSettingsSection(); renderSettings();
  const more = document.querySelector('[data-route-more]');
  const toggled = new Promise(resolve => more.addEventListener('toggle', resolve, { once: true }));
  more.open = true;
  await toggled;
  const route = document.getElementById('cfg-route');
  route.focus();
  assert(document.activeElement === route, 'rig: the route select has focus before the redraws');
  // One handler's writes for one change, measured before any redraw, then put back.
  // Each handler run sets the line's text once, one childList record, whatever
  // the text; its hidden mark is not counted, since a redraw can change it.
  const writesOfOneChange = (target, value) => {
    const mo = new MutationObserver(() => {});
    mo.observe(target, { childList: true });
    route.value = value;
    route.dispatchEvent(new Event('change', { bubbles: true }));
    const n = mo.takeRecords().length;
    mo.disconnect();
    return n;
  };
  const first = route.value;
  const one = writesOfOneChange(document.querySelector('[data-route-move]'), 'relay:far.example.test:9443');
  writesOfOneChange(document.querySelector('[data-route-move]'), first);
  assert(one === 1, 'one change before any redraw wrote the warning line ' + one + ' time(s): more than one handler from the first draw');
  const old = [];
  for (let i = 0; i < 3; i++) {
    old.push(document.querySelector('[data-route-move]'));
    S.config = config(['webhooks of plug' + i + '.example']);
    renderSettings();
  }
  assert(document.getElementById('cfg-route') === route, 'rig: the focused route select stayed in place through the redraws');
  const current = document.querySelector('[data-route-move]');
  assert(old.every(p => p), 'rig: a redraw left no warning line to watch');
  const replaced = old.filter(p => !p.isConnected), kept = old.filter(p => p === current);
  assert(replaced.length + kept.length === old.length, 'rig: an earlier warning line is on the page but is not the current one');
  const watch = new MutationObserver(() => {});
  replaced.forEach(p => watch.observe(p, { childList: true, characterData: true, subtree: true, attributes: true }));
  const onPage = writesOfOneChange(current, 'relay:far.example.test:9443');
  const written = watch.takeRecords().length;
  watch.disconnect();
  const now = document.querySelector('[data-route-move]').textContent;
  assert(now.includes(':9443'), 'the warning on the page did not follow the change: ' + now);
  assert(written === 0, 'one change wrote ' + written + ' time(s) into warning lines no longer on the page: an earlier redraw\'s handler is still on the select');
  // A control on the count: a second listener on the kept select must show as a
  // duplicate write, or the count could not tell two handlers from one.
  const extra = () => { current.textContent = current.textContent; };
  route.addEventListener('change', extra);
  const twice = writesOfOneChange(current, 'relay:relay.example.test:443');
  route.removeEventListener('change', extra);
  assert(twice === 2, 'control: a second handler on the kept select wrote the line ' + twice + ' time(s), not 2: the count does not tell two handlers from one');
  assert(onPage === one, 'one change wrote the line on the page ' + onPage + ' time(s), where one handler writes it ' + one + ': an earlier redraw\'s handler is still on the select (lines kept ' + kept.length + ', replaced ' + replaced.length + ')');
});
</script></body></html>`

func TestTheRouteWarningHasOneHandlerThroughRedraws(t *testing.T) {
	runPageInEngines(t, settingsRouteHandlerPage, focusedRouteModules(t))
}
