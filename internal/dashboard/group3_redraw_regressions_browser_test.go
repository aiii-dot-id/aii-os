package dashboard

import "testing"

func TestSandboxSwitchTracksAuthoritativeStateThroughPluginsRender(t *testing.T) {
	const page = `<!doctype html><html><body>
<div id="plugins-stack"></div>
<div id="announce" role="status" aria-live="polite"></div>
<script type="module" src="/__sbx_plugins.js"></script>
</body></html>`

	const driver = `
import { run, assert } from '/__harness.js';
import { S } from '/state.js';
import { __sent } from '/ws.js';
import { acceptSandbox, rejectSandbox } from '/sandbox.js';
import { renderPlugins } from '/views/plugins.js';

run(async () => {
  S.view = 'plugins';
  S.stats = { name: 'Mira' };
  S.config = { plugins: { installed: [], catalog: [], pending: [] } };
  S.tools = [];
  S.sandbox = { root: '/home/mira', extra_roots: ['/proj'], off: false };
  renderPlugins();

  const box = () => document.getElementById('sbx-off');
  const asks = () => __sent.filter(m => m.type === 'sandbox_switch');
  const clickSwitch = () => {
    const b = box();
    b.focus();
    b.checked = !b.checked;
    b.dispatchEvent(new Event('change', { bubbles: true }));
  };

  assert(box() && !box().checked && !box().disabled, 'initial switch must be unchecked and enabled');

  // Tick off: opens warning, sends nothing, and switch stays unchecked (authoritative).
  clickSwitch();
  assert(asks().length === 0, 'ticking must open warning without sending a switch');
  assert(document.querySelector('[data-sandbox-warning]'), 'warning did not open');
  assert(!box().checked, 'switch showed off before Allow');

  // Cancel: closes warning, sends nothing, switch remains unchecked.
  document.getElementById('sbx-off-cancel').click();
  assert(asks().length === 0 && !document.querySelector('[data-sandbox-warning]') && !box().checked && !box().disabled,
    'Cancel left switch checked or warning open: checked=' + box().checked);

  // Tick -> Allow: sends one switch(off:true); while pending switch remains unchecked (host still off:false).
  clickSwitch();
  document.getElementById('sbx-off-allow').click();
  assert(asks().length === 1 && asks()[0].sandbox_off === true, 'Allow must send sandbox_switch true');
  assert(!box().checked && box().disabled, 'pending off switch must stay unchecked and disabled');

  // Host confirms off:true.
  S.sandbox = { root: '/home/mira', extra_roots: ['/proj'], off: true };
  assert(acceptSandbox('req-1'), 'acceptSandbox did not claim req-1');
  renderPlugins();
  assert(box().checked && !box().disabled, 'confirmed off must check switch');

  // Untick (turn back on): sends sandbox_switch false; while pending switch stays checked (host still off:true).
  clickSwitch();
  assert(asks().length === 2 && asks()[1].sandbox_off === false, 'unticking must send sandbox_switch false');
  assert(box().checked && box().disabled, 'pending on switch must stay checked while host still reports off');

  // Host refuses: switch stays checked (authoritative off:true) and enabled.
  assert(rejectSandbox('req-2', 'fixture refused'), 'rejectSandbox did not claim req-2');
  assert(box().checked && !box().disabled, 'refused on switch left box unchecked: checked=' + box().checked);

  // Untick again and host confirms off:false.
  clickSwitch();
  assert(asks().length === 3 && asks()[2].sandbox_off === false, 'second untick must send sandbox_switch false');
  assert(box().checked && box().disabled, 'second pending on switch showed on early');
  S.sandbox = { root: '/home/mira', extra_roots: ['/proj'], off: false };
  assert(acceptSandbox('req-4'), 'acceptSandbox did not claim req-4');
  renderPlugins();
  assert(!box().checked && !box().disabled, 'confirmed on did not uncheck switch');
});
`
	runPageInEngines(t, page, map[string][]byte{
		"/__sbx_plugins.js": []byte(driver),
		"/state.js":         []byte(`export const S = { view: 'plugins', stats: {}, config: null, sandbox: null, tools: [], providers: [], providersLoaded: true };`),
		"/ws.js":            []byte(wsRecordingStub),
		"/shell/sheet.js":   []byte(`export const sheet = () => Promise.resolve();`),
		"/overlay.js":       []byte(`export const holdReloadWhile = () => {};`),
	})
}

func TestPeopleContactLineReorderPreservesDirtyDraftIdentity(t *testing.T) {
	const page = `<!doctype html><html><body>
<div id="settings-stack"></div>
<div id="announce" role="status" aria-live="polite"></div>
<script type="module" src="/__people_reorder.js"></script>
</body></html>`

	const driver = `
import { run, assert } from '/__harness.js';
import { S } from '/state.js';
import { __sent } from '/ws.js';
import { renderSettings } from '/views/settings.js';

run(async () => {
  S.view = 'settings';
  S.stats = { name: 'Mira' };
  S.providersLoaded = true;
  S.providers = [];
  S.config = {
    contacts: [
      { name: 'Alex', channel: 'email', address: 'a@example.com', wake: true, operator: true },
      { name: 'Alex', channel: 'email', address: 'b@example.com', wake: true, operator: true },
    ],
    plugins: { installed: [] },
    dashboard: { host: '127.0.0.1', port: 8080, tls: false },
  };
  S.openSettings('messages');
  renderSettings();

  const editBtn = document.querySelector('#settings-stack [data-contact-edit="0"]');
  assert(editBtn, 'missing Edit button');
  editBtn.click();

  const addrAt = n => document.querySelector('[data-contact-line="' + n + '"] [data-contact-field="address"]');
  assert(addrAt(0)?.value === 'a@example.com' && addrAt(1)?.value === 'b@example.com', 'initial line addresses wrong');

  // Edit line B (index 1) so its input is dirty, then move B above A.
  const bInput = addrAt(1);
  bInput.focus();
  bInput.value = 'b-edited@example.com';
  bInput.dispatchEvent(new Event('input', { bubbles: true }));

  const upBtn = document.querySelector('[data-contact-up="1"]');
  assert(upBtn, 'missing Move up button on line 1');
  upBtn.click();

  assert(addrAt(0)?.value === 'b-edited@example.com', 'row 0 after Move up should hold B edited, got: ' + addrAt(0)?.value);
  assert(addrAt(1)?.value === 'a@example.com', 'row 1 after Move up should hold A, got: ' + addrAt(1)?.value);

  // Edit visual row 0 (now B) again and save.
  const topInput = addrAt(0);
  topInput.focus();
  topInput.value = 'b-final@example.com';
  topInput.dispatchEvent(new Event('input', { bubbles: true }));

  const saveBtn = document.querySelector('[data-save="contacts"]');
  assert(saveBtn, 'missing Save contacts button');
  saveBtn.click();

  const sent = __sent.filter(m => m.type === 'config_set');
  assert(sent.length === 1, 'expected 1 config_set, got ' + sent.length);
  const contacts = sent[0].config.contacts;
  assert(Array.isArray(contacts) && contacts.length === 2, 'wrong contact count: ' + JSON.stringify(contacts));
  assert(contacts[0].address === 'b-final@example.com' && contacts[1].address === 'a@example.com',
    'submitted contact order/values wrong: ' + JSON.stringify(contacts.map(c => c.address)));
});
`
	runPageInEngines(t, page, map[string][]byte{
		"/__people_reorder.js": []byte(driver),
		"/state.js":            []byte(`export const S = { view: 'settings', stats: {}, config: null, providers: [], providersLoaded: true };`),
		"/ws.js":               []byte(wsRecordingStub),
		"/shell/sheet.js":      []byte(`export const sheet = () => Promise.resolve();`),
		"/shell/router.js":     []byte(`export const route = () => ({ section: 'messages' });`),
		"/overlay.js":          []byte(`export const holdReloadWhile = () => {};`),
		"/say.js":              []byte(`export const spokenAudio = () => ({});`),
	})
}

func TestAccessHTTPSWarningSingleSlotTracksLiveInput(t *testing.T) {
	const page = `<!doctype html><html><body>
<div id="settings-stack"></div>
<div id="announce" role="status" aria-live="polite"></div>
<script type="module" src="/__access_warn.js"></script>
</body></html>`

	const driver = `
import { run, assert } from '/__harness.js';
import { S } from '/state.js';
import { renderSettings } from '/views/settings.js';

run(async () => {
  S.view = 'settings';
  S.stats = { name: 'Mira' };
  S.providersLoaded = true;
  S.providers = [];
  S.config = {
    dashboard: { host: '0.0.0.0', port: 8080, tls: false },
    public_name: { route_mode: 'direct' },
    plugins: { installed: [] },
  };
  S.openSettings('dashboard');
  renderSettings();

  const count = () => document.querySelectorAll('#cfg-dwarn').length;
  assert(count() === 1, 'initial unsafe host/tls must render exactly 1 #cfg-dwarn, got ' + count());

  const tls = document.getElementById('cfg-dtls');
  const host = document.getElementById('cfg-dhost');
  assert(tls && host, 'missing #cfg-dtls or #cfg-dhost');

  tls.checked = true;
  tls.dispatchEvent(new Event('change', { bubbles: true }));
  assert(count() === 0, 'enabling TLS must clear #cfg-dwarn to 0, got ' + count());

  tls.checked = false;
  tls.dispatchEvent(new Event('change', { bubbles: true }));
  assert(count() === 1, 'disabling TLS must show exactly 1 #cfg-dwarn, got ' + count());

  host.value = '127.0.0.1';
  host.dispatchEvent(new Event('input', { bubbles: true }));
  assert(count() === 0, 'switching host to loopback must clear #cfg-dwarn to 0, got ' + count());

  host.value = '0.0.0.0';
  host.dispatchEvent(new Event('input', { bubbles: true }));
  assert(count() === 1, 'switching host back to 0.0.0.0 must show exactly 1 #cfg-dwarn, got ' + count());
});
`
	runPageInEngines(t, page, map[string][]byte{
		"/__access_warn.js": []byte(driver),
		"/state.js":         []byte(`export const S = { view: 'settings', stats: {}, config: null, providers: [], providersLoaded: true };`),
		"/ws.js":            []byte(wsRecordingStub),
		"/shell/sheet.js":   []byte(`export const sheet = () => Promise.resolve();`),
		"/shell/router.js":  []byte(`export const route = () => ({ section: 'dashboard' });`),
		"/overlay.js":       []byte(`export const holdReloadWhile = () => {};`),
		"/say.js":           []byte(`export const spokenAudio = () => ({});`),
	})
}
