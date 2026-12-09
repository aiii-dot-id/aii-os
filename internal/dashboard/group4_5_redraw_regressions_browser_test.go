package dashboard

import "testing"

func TestBackupsPreferencesUntouchedFollowsRemoteWhileEditedSurvives(t *testing.T) {
	const page = `<!doctype html><html><body>
<div id="settings-stack"></div>
<div id="announce" role="status" aria-live="polite"></div>
<script type="module" src="/__bk_prefs.js"></script>
</body></html>`

	const driver = `
import { run, assert } from '/__harness.js';
import { S } from '/state.js';
import { __reloadHeld } from '/overlay.js';
import { renderSettings } from '/views/settings.js';

run(async () => {
  S.view = 'settings';
  S.stats = { name: 'Mira' };
  S.providersLoaded = true;
  S.providers = [];
  S.config = { plugins: { installed: [] }, dashboard: { host: '127.0.0.1', port: 8080, tls: false } };
  S.backups = { enabled: true, backup_keep: 4, encrypting: true, secrets_ok: true, snapshots: [] };
  S.openSettings('backups');
  renderSettings();

  const keep = () => document.getElementById('bk-keep');
  const en = () => document.getElementById('bk-enabled');
  const draft = () => document.getElementById('bk-draft');

  assert(keep().value === '4' && en().checked === true, 'initial backup prefs wrong');
  assert(draft().hidden === true && !__reloadHeld(), 'initial state must not show draft or hold reload');

  // 1. Untouched controls follow a remote backup snapshot with no draft notice or reload hold.
  S.backups = { enabled: false, backup_keep: 8, encrypting: true, secrets_ok: true, snapshots: [] };
  renderSettings();
  assert(keep().value === '8' && en().checked === false,
    'untouched prefs did not follow remote snapshot: keep=' + keep().value + ' en=' + en().checked);
  assert(draft().hidden === true, 'untouched remote update showed unsaved draft notice');
  assert(!__reloadHeld(), 'untouched remote update armed reload guard');

  // 2. Locally edited controls survive a subsequent remote snapshot and hold reload + show notice.
  keep().value = '14';
  keep().dispatchEvent(new Event('input', { bubbles: true }));
  en().checked = true;
  en().dispatchEvent(new Event('change', { bubbles: true }));
  assert(draft().hidden === false && __reloadHeld(), 'local edits did not arm draft notice or reload hold');

  S.backups = { enabled: false, backup_keep: 12, encrypting: true, secrets_ok: true, snapshots: [] };
  renderSettings();
  assert(keep().value === '14' && en().checked === true,
    'locally edited prefs were overwritten by remote snapshot: keep=' + keep().value + ' en=' + en().checked);
  assert(draft().hidden === false && __reloadHeld(), 'local edits lost draft notice or reload hold after remote snapshot');
});
`
	runPageInEngines(t, page, map[string][]byte{
		"/__bk_prefs.js":   []byte(driver),
		"/state.js":        []byte(`export const S = { view: 'settings', stats: {}, config: null, backups: null, providers: [], providersLoaded: true };`),
		"/ws.js":           []byte(wsRecordingStub),
		"/shell/sheet.js":  []byte(`export const sheet = () => Promise.resolve();`),
		"/shell/router.js": []byte(`export const route = () => ({ section: 'backups' });`),
		"/say.js":          []byte(`export const spokenAudio = () => ({});`),
		"/overlay.js": []byte(`
const fns = [];
export function holdReloadWhile(fn) { fns.push(fn); }
export function __reloadHeld() { return fns.some(fn => { try { return !!fn(); } catch { return false; } }); }
`),
	})
}

func TestBackupsPassphraseClearReleasesReloadHold(t *testing.T) {
	const page = `<!doctype html><html><body>
<div id="settings-stack"></div>
<div id="announce" role="status" aria-live="polite"></div>
<script type="module" src="/__bk_pass.js"></script>
</body></html>`

	const driver = `
import { run, assert } from '/__harness.js';
import { S } from '/state.js';
import { __reloadHeld } from '/overlay.js';
import { renderSettings } from '/views/settings.js';

run(async () => {
  S.view = 'settings';
  S.stats = { name: 'Mira' };
  S.providersLoaded = true;
  S.providers = [];
  S.config = { plugins: { installed: [] }, dashboard: { host: '127.0.0.1', port: 8080, tls: false } };
  S.backups = { enabled: true, backup_keep: 4, encrypting: true, secrets_ok: true, export_ok: true, snapshots: [] };
  S.openSettings('backups');
  renderSettings();

  const openMake = document.querySelector('[data-escrow-open="make"]');
  assert(openMake, 'missing Make backup key button');
  openMake.click();

  const pass = () => document.getElementById('bk-pass');
  assert(pass() && pass().offsetParent !== null, 'passphrase input missing or hidden');
  assert(!__reloadHeld(), 'empty passphrase form must not hold reload');

  // Typing a passphrase holds reload, including across a background snapshot.
  pass().focus();
  pass().value = 'not-yet-submitted-passphrase';
  pass().dispatchEvent(new Event('input', { bubbles: true }));
  assert(__reloadHeld(), 'non-empty passphrase did not hold reload');

  S.backups = { enabled: true, backup_keep: 4, encrypting: true, secrets_ok: true, export_ok: true, snapshots: [] };
  renderSettings();
  assert(pass().value === 'not-yet-submitted-passphrase' && __reloadHeld(),
    'passphrase draft or reload hold lost across redraw');

  // Erasing the passphrase back to empty must release reload hold.
  pass().value = '';
  pass().dispatchEvent(new Event('input', { bubbles: true }));
  assert(!__reloadHeld(), 'clearing passphrase left reload hold stuck');
});
`
	runPageInEngines(t, page, map[string][]byte{
		"/__bk_pass.js":    []byte(driver),
		"/state.js":        []byte(`export const S = { view: 'settings', stats: {}, config: null, backups: null, providers: [], providersLoaded: true };`),
		"/ws.js":           []byte(wsRecordingStub),
		"/shell/sheet.js":  []byte(`export const sheet = () => Promise.resolve();`),
		"/shell/router.js": []byte(`export const route = () => ({ section: 'backups' });`),
		"/say.js":          []byte(`export const spokenAudio = () => ({});`),
		"/overlay.js": []byte(`
const fns = [];
export function holdReloadWhile(fn) { fns.push(fn); }
export function __reloadHeld() { return fns.some(fn => { try { return !!fn(); } catch { return false; } }); }
`),
	})
}

func TestFirstRunProviderReorderKeepsSelectedFormAndExactRadioOrder(t *testing.T) {
	const page = `<!doctype html><html><body>
<div id="firstboot"></div>
<div id="announce" role="status" aria-live="polite"></div>
<script type="module" src="/__fr_reorder.js"></script>
</body></html>`

	const driver = `
import { run, assert } from '/__harness.js';
import { S } from '/state.js';
import { renderProviderOptions } from '/views/firstrun/start.js';

run(async () => {
  S.identityExists = false;
  S.providers = [
    { name: 'Service A', credential: 'claude-code', status: 'no_credential', status_reason: 'Sign in A', chat: true, models: ['a-1', 'a-2'] },
    { name: 'Service B', credential: 'codex', status: 'no_credential', status_reason: 'Sign in B', chat: true, models: ['b-1', 'b-2'] },
  ];
  renderProviderOptions();

  const radios = () => [...document.querySelectorAll('#fb-choices input[name="fb-model-choice"]')].map(r => r.value);
  assert(JSON.stringify(radios()) === JSON.stringify(['Service A', 'Service B', 'other']),
    'initial radio order wrong: ' + JSON.stringify(radios()));

  // Select Service B so it owns #fb-detail, then choose and focus the visible #fb-model control.
  const bRadio = document.querySelector('#fb-choices input[value="Service B"]');
  bRadio.checked = true;
  bRadio.dispatchEvent(new Event('change', { bubbles: true }));

  const modelSel = document.getElementById('fb-model');
  const detail = document.getElementById('fb-detail');
  assert(modelSel && detail && detail.closest('[data-row]')?.dataset.row === 'Service B', 'Service B did not take #fb-detail');
  modelSel.value = 'b-2';
  modelSel.dispatchEvent(new Event('change', { bubbles: true }));
  modelSel.focus();
  assert(modelSel.offsetParent !== null && !modelSel.hidden, 'selected provider #fb-model is not visible');
  assert(document.activeElement === modelSel && modelSel.value === 'b-2',
    'selected provider #fb-model did not take focus or value before reorder');

  const removals = [];
  const mo = new MutationObserver(rs => {
    for (const r of rs) for (const n of r.removedNodes) {
      if (n === modelSel || n === detail || (n.contains && n.contains(modelSel))) removals.push(n.nodeName);
    }
  });
  mo.observe(document.getElementById('firstboot'), { childList: true, subtree: true });

  // Reorder providers so Service B comes first: [Service B, Service A, other].
  S.providers = [
    { name: 'Service B', credential: 'codex', status: 'no_credential', status_reason: 'Sign in B2', chat: true, models: ['b-1', 'b-2'] },
    { name: 'Service A', credential: 'claude-code', status: 'no_credential', status_reason: 'Sign in A2', chat: true, models: ['a-1', 'a-2'] },
  ];
  renderProviderOptions();
  for (const r of mo.takeRecords()) for (const n of r.removedNodes) {
    if (n === modelSel || n === detail || (n.contains && n.contains(modelSel))) removals.push(n.nodeName);
  }
  assert(JSON.stringify(radios()) === JSON.stringify(['Service B', 'Service A', 'other']),
    'reordered radio order wrong: ' + JSON.stringify(radios()));
  assert(removals.length === 0, 'reordering forward around selected provider detached detail/control: ' + JSON.stringify(removals));
  assert(document.getElementById('fb-model') === modelSel && modelSel.offsetParent !== null && document.activeElement === modelSel && modelSel.value === 'b-2',
    'selected provider control lost identity, visibility, focus, or selection after forward reorder');

  // Reorder back so Service B moves to second: [Service A, Service B, other].
  S.providers = [
    { name: 'Service A', credential: 'claude-code', status: 'no_credential', status_reason: 'Sign in A3', chat: true, models: ['a-1', 'a-2'] },
    { name: 'Service B', credential: 'codex', status: 'no_credential', status_reason: 'Sign in B3', chat: true, models: ['b-1', 'b-2'] },
  ];
  renderProviderOptions();
  for (const r of mo.takeRecords()) for (const n of r.removedNodes) {
    if (n === modelSel || n === detail || (n.contains && n.contains(modelSel))) removals.push(n.nodeName);
  }
  mo.disconnect();

  assert(JSON.stringify(radios()) === JSON.stringify(['Service A', 'Service B', 'other']),
    'reverse reordered radio order wrong: ' + JSON.stringify(radios()));
  assert(removals.length === 0, 'reordering backward around selected provider detached detail/control: ' + JSON.stringify(removals));
  assert(document.getElementById('fb-model') === modelSel && modelSel.offsetParent !== null && document.activeElement === modelSel && modelSel.value === 'b-2',
    'selected provider control lost identity, visibility, focus, or selection after reverse reorder');
});
`
	runPageInEngines(t, page, map[string][]byte{
		"/__fr_reorder.js":      []byte(driver),
		"/state.js":             []byte(`export const S = { identityExists: false, providers: [], config: null };`),
		"/ws.js":                []byte(wsRecordingStub),
		"/overlay.js":           []byte(`export const holdReloadWhile = () => {};`),
		"/firstboot-restore.js": []byte(`export const renderRestoreDoor = () => {};`),
		"/signin.js": []byte(`
export const startSignIn = () => {};
export const signInProgress = () => '';
export const credentialInHand = () => false;
export const signInUnmetRow = () => '';
export const wireSignInCompletion = () => {};
`),
	})
}

func TestExperiencesRefocusKeepsSemanticButtonWhenActionsShift(t *testing.T) {
	const page = `<!doctype html><html><body>
<div id="experiences-stack"></div>
<script type="module" src="/__exp_focus.js"></script>
</body></html>`

	const driver = `
import { run, assert } from '/__harness.js';
import { S } from '/state.js';
import { __copied } from '/views/identity/page.js';
import { renderExperiences } from '/views/identity/experiences.js';

run(async () => {
  S.view = 'experiences';
  S.stats = { name: 'Mira' };
  S.identity = {
    experiences: [
      { id: 'exp-1', category: 'note', provenance: 'self', created_at: '2026-11-28T10:00:00Z', created_seq: 10, content: 'First entry' },
      { id: 'exp-2', category: 'note', provenance: 'self', created_at: '2026-11-28T11:00:00Z', content: 'Second entry verbatim' },
    ],
  };
  renderExperiences();

  const entry = () => document.querySelector('[data-experience-id="exp-2"]');
  const controlsOf = () => [...entry().querySelectorAll('button,a,input,select,textarea')];

  // Open exp-2 while it has no created_seq (so Copy link is absent) and focus Copy entry.
  entry().querySelector('[data-exp-toggle]').click();
  const copyEntry = entry().querySelector('[data-exp-copy="entry"]');
  assert(copyEntry, 'missing Copy entry button on opened exp-2');
  copyEntry.focus();
  const beforeIdx = controlsOf().indexOf(copyEntry);
  assert(document.activeElement === copyEntry && beforeIdx === 1,
    'expected Copy entry focused at within-entry index 1, got idx=' + beforeIdx);

  // Now give exp-2 a created_seq so Copy link is inserted ahead of Copy entry,
  // shifting Copy entry from within-entry control index 1 to index 2.
  S.identity = {
    experiences: [
      { id: 'exp-1', category: 'note', provenance: 'self', created_at: '2026-11-28T10:00:00Z', created_seq: 10, content: 'First entry' },
      { id: 'exp-2', category: 'note', provenance: 'self', created_at: '2026-11-28T11:00:00Z', created_seq: 11, content: 'Second entry verbatim' },
    ],
  };
  renderExperiences();

  const afterIdx = controlsOf().indexOf(document.activeElement);
  assert(afterIdx === 2 && afterIdx !== beforeIdx,
    'expected Copy entry index to shift from 1 to 2 while keeping focus, got afterIdx=' + afterIdx +
    ' active=' + (document.activeElement && document.activeElement.outerHTML));
  assert(document.activeElement === copyEntry && copyEntry.isConnected && copyEntry.dataset.expCopy === 'entry',
    'focused Copy entry shifted or detached when Copy link appeared ahead of it');

  // Activating the focused button must copy the entry's text, never the newly inserted link.
  document.activeElement.click();
  await Promise.resolve();
  assert(__copied.length === 1 && __copied[0] === 'Second entry verbatim',
    'focused button copied wrong text: ' + JSON.stringify(__copied));
});
`
	runPageInEngines(t, page, map[string][]byte{
		"/__exp_focus.js": []byte(driver),
		"/state.js":       []byte(`export const S = { view: 'experiences', stats: {}, identity: null };`),
		"/views/identity/page.js": []byte(`
export const __copied = [];
export const copyText = async t => { __copied.push(t); return true; };
export const linkTo = h => h;
`),
	})
}
