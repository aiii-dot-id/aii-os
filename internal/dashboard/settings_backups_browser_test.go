package dashboard

import "testing"

func TestSettingsBackupsIsTheBoardAndDoesWhatItSays(t *testing.T) {
	page := `<!doctype html>
<div id="settings-stack"></div>
<script type="module">
import { S } from './state.js';
import { frames } from './ws.js';
import { backupsHTML, wireBackups, applyBackups as receiveBackups, forgetBackupsSecrets } from './views/backups.js';
import { holders } from './overlay.js';
import { assert, run, until } from './__harness.js';
const st = document.getElementById('settings-stack');
S.renderBackups = () => { st.innerHTML = backupsHTML(); wireBackups(st); };
const acts = a => frames.filter(f => f.type === 'backups' && f.backups.action === a);
const applyBackups = reply => receiveBackups(reply, acts(reply.action).at(-1)?.request_id);
const text = sel => (st.querySelector(sel) || { textContent: '' }).textContent;
const daysAgo = n => new Date(Date.now() - n * 86400000).toISOString();
const snaps = Array.from({ length: 14 }, (_, i) => ({ name: 'ledger-' + i, at: daysAgo(i), record: 1400 - i, encrypted: true }));
const view = over => Object.assign({ enabled: true, backup_keep: 14, secrets_ok: true, export_ok: true, encrypting: true, escrow_covers: true,
  escrow_checked_at: daysAgo(0), snapshots: snaps, last_pass: { at: daysAgo(0), outcome: 'ok' } }, over || {});
run(async () => {
  const css = () => document.querySelector('link[href="./views/backups.css"]');
  assert(!css(), 'the stylesheet was fetched before Backups was drawn');
  S.stats = { name: 'Taylor' };
  applyBackups({ action: 'status', view: view() });
  const root = st.querySelector('[data-backups]');
  assert(root.querySelector('h2').textContent === 'Backups' && text('.backups__intro') === 'What is kept of Taylor, each copy proved to restore, and your way back if this computer is lost.', 'the heading and its sentence: ' + text('.backups__intro'));
  assert(text('#bk-way-what') === "Your passphrase seals Taylor's identity and snapshot keys, and a successor key a later release can use if the identity key is stolen. With that file, its passphrase and one snapshot kept elsewhere, Taylor comes back on any computer.", 'what the escrow file holds: ' + text('#bk-way-what'));
  await until(() => css()?.sheet);
  assert(getComputedStyle(root).maxWidth === '820px', 'the stylesheet did not load: ' + getComputedStyle(root).maxWidth);
  const heads = [...root.querySelectorAll('h3')].map(h => h.textContent);
  assert(JSON.stringify(heads) === JSON.stringify(['What is kept', 'Your way back · the escrow file', 'What a restore does']), 'the parts in the board\'s order: ' + JSON.stringify(heads));

  // WHAT IS KEPT: the last pass's two sentences; the newest three; then how many more, and all on a press.
  assert(/^Verified and backed up every day\. Last at .+ today: the record was checked and the copy proved to restore\.$/.test(text('[data-lastpass]')), 'the last pass: ' + text('[data-lastpass]'));
  assert(st.querySelectorAll('[data-snapshot]').length === 3 && /^Today, .+ · through record 1400 · encrypted/.test(text('[data-snapshot]')), 'the newest three: ' + text('[data-snapshot]'));
  assert(/^11 more, back to .+\.All 14$/.test(text('.backups__more')), 'how many more: ' + text('.backups__more'));
  st.querySelector('[data-snaps-all]').click();
  assert(st.querySelectorAll('[data-snapshot]').length === 14 && !st.querySelector('[data-snaps-all]'), 'All 14 lists every snapshot');
  const row = st.querySelector('[data-snapshot]');
  assert(row.querySelector('[data-download]') && row.querySelector('[data-verify]') && row.querySelector('[data-restore]'), 'a row keeps Download, Prove it restores and Restore…');

  // YOUR WAY BACK: the check said for what it proves; no form open; each button opens its own.
  assert(/^Checked today, .+: it holds the key that encrypts snapshots here\.$/.test(text('[data-escrow-line]')), 'the escrow line: ' + text('[data-escrow-line]'));
  assert(!document.getElementById('bk-pass') && !document.getElementById('bk-file'), 'with a file checked here, no form is open');
  const opener = w => st.querySelector('[data-escrow-open="' + w + '"]');
  assert(opener('check').textContent === 'Check the file' && opener('make').textContent === 'Make a new one…', 'the two buttons');
  opener('make').click();
  assert(document.activeElement === document.getElementById('bk-pass') && opener('make').getAttribute('aria-expanded') === 'true', 'Make opens its form, which takes the focus');
  document.getElementById('bk-pass').value = 'typed then left';
  st.querySelector('[data-escrow-close]').click();
  assert(!document.getElementById('bk-pass'), 'Cancel closes the form');
  assert(!holders.some(unsaved => unsaved()), 'A CLOSED FORM STILL HOLDS WHAT WAS TYPED: the page would refuse a reload over it');
  opener('make').click();
  assert(document.getElementById('bk-pass').value === '', 'WHAT WAS TYPED IN A CLOSED FORM CAME BACK');
  opener('check').click();
  assert(!document.getElementById('bk-pass') && document.getElementById('bk-file') && document.getElementById('bk-pass2'), 'Check opens its form in Make\'s place');
  assert(/^Keep a recent snapshot somewhere other than this computer\./.test(text('[data-offsite]')), 'the way back from a lost machine: ' + text('[data-offsite]'));

  // No file checked here: making one is open from the start, and the page says none was checked.
  forgetBackupsSecrets();
  applyBackups({ action: 'status', view: view({ escrow_checked_at: '', escrow_covers: false }) });
  assert(text('[data-escrow-line]') === 'No escrow file has been checked on this computer. Without one, a lost computer means a lost identity.', 'no check: ' + text('[data-escrow-line]'));
  assert(document.getElementById('bk-pass') && opener('make').textContent === 'Make an escrow file…', 'making one is open from the start');
  // A FORM LEFT WHILE ITS ANSWER IS AWAITED TAKES NO ANSWER: the file a late
  // answer carries is not saved, no step 2 follows, and the page asks again
  // what the host holds.
  let saves = 0;
  const click = HTMLAnchorElement.prototype.click;
  HTMLAnchorElement.prototype.click = function () { saves++; };
  document.getElementById('bk-pass').value = 'correct horse battery'; document.getElementById('bk-again').value = 'correct horse battery';
  document.getElementById('bk-create').click();
  assert(acts('escrow_create').length === 1, 'the file was not asked for');
  const statusBefore = acts('status').length;
  st.querySelector('[data-escrow-close]').click();
  assert(acts('status').length === statusBefore + 1, 'leaving the form did not ask again what the host holds');
  receiveBackups({ action: 'escrow_create', view: view({ escrow_checked_at: '', escrow_covers: false }), file_b64: btoa('late'), file_name: 'late.age' }, acts('escrow_create')[0].request_id);
  HTMLAnchorElement.prototype.click = click;
  assert(saves === 0 && !st.querySelector('[data-step="2"]') && acts('escrow_check').length === 0, 'A CANCELLED FORM TOOK ITS LATE ANSWER: saved ' + saves + ', step 2 ' + !!st.querySelector('[data-step="2"]'));

  // A check made for a key this computer no longer holds is said as that, never as covering what is here.
  applyBackups({ action: 'status', view: view({ escrow_covers: false, encrypting: false }) });
  assert(/^Checked today, .+, for a key no longer on this computer\.$/.test(text('[data-escrow-line]')), 'a check for another key: ' + text('[data-escrow-line]'));

  // SAFE IS NOT PROOF: the line says the record verifies only when a pass
  // recorded it; a home with no record, or a pass that failed, says that.
  applyBackups({ action: 'status', view: view({ safe: true, key_absent: true, record_absent: true, last_pass: undefined, snapshots: [] }) });
  assert(!/verif/.test(text('[data-lastpass]')), 'a SAFE start with no record is said to verify: ' + text('[data-lastpass]'));
  applyBackups({ action: 'status', view: view({ safe: true, last_pass: { at: daysAgo(0), outcome: 'failed', detail: 'entry 9 does not verify' } }) });
  assert(/FAILED/.test(text('[data-lastpass]')) && /entry 9 does not verify/.test(text('[data-lastpass]')) && !/walked and verifies/.test(text('[data-lastpass]')), 'a failed pass in SAFE: ' + text('[data-lastpass]'));
  applyBackups({ action: 'status', view: view() });

  // WHAT A RESTORE DOES: folded, as the person leaves it, open on a plan; confirmed by what the page shows.
  const box = () => st.querySelector('details[data-card="restore"]');
  assert(!box().open && text('[data-restore-none]') === 'No restore has been made on this computer.', 'folded, and it says none was made');
  const restoreWhat = text('#bk-restore-what');
  assert(restoreWhat.includes("sets aside this identity's live copy, named before you confirm."), 'what gets set aside: ' + restoreWhat);
  assert(restoreWhat.includes("This machine's settings and installed plugins stay as they are."), 'settings and plugins stay: ' + restoreWhat);
  assert(restoreWhat.includes('Nothing is deleted.'), 'nothing is deleted: ' + restoreWhat);
  assert(restoreWhat.includes('You confirm by typing what the page shows, and AII OS restarts into the restored copy.'), 'confirm and restart: ' + restoreWhat);
  box().querySelector('summary').click();
  applyBackups({ action: 'status', view: view() });
  assert(box().open, 'opened by the person, it stays open through a redraw');
  box().querySelector('summary').click();
  applyBackups({ action: 'status', view: view() });
  assert(!box().open, 'closed by the person, it stays closed');
  st.querySelector('[data-restore]').click();
  applyBackups({ action: 'restore_plan', view: view(), plan: { source: 'snapshot', name: 'ledger-0', at: daysAgo(0), restored_to: 1400, live_through: 1400, set_aside: 0, witnessed: -1, witnessed_set_aside: 0, confirm_text: 'Taylor', aside_under: '/aside' } });
  assert(box().open && text('label[for="bk-confirm"]') === 'To confirm, type: Taylor', 'a plan opens it, and asks for what the host compares: ' + text('label[for="bk-confirm"]'));

  // THE SUCCESSOR KEY AND THE RECORD: the record's line and the set-aside's, each when
  // it has something to say, and a check's own answer above them.
  const succ = () => [...st.querySelectorAll('[data-successor]')].map(p => p.dataset.successor + ': ' + p.textContent);
  const said = (over, want, why) => { applyBackups({ action: 'status', view: view({ successor: over }) });
    assert(JSON.stringify(succ()) === JSON.stringify(want), why + ': ' + JSON.stringify(succ())); };
  said({ record: 'none', set_aside: 'none' }, [], 'nothing recorded and nothing set aside says nothing');
  said({ record: 'witnessed', set_aside: 'waiting' }, [
    "record-witnessed: Taylor's record names a successor key from your escrow file, and the verification server has confirmed the record that names it.",
    "aside-waiting: A successor key from an escrow file you checked is set aside. It goes into Taylor's record with the next record that can carry it and that the verification server confirms. Checking another escrow file whose key is not in the record yet replaces it."],
    'a witnessed key in force and another waiting are both said');
  said({ record: 'witnessed', set_aside: 'unreadable' }, [
    "record-witnessed: Taylor's record names a successor key from your escrow file, and the verification server has confirmed the record that names it.",
    'aside-unreadable: The successor key set aside for the record cannot be read, so it will not go into the record. Check your escrow file again.'],
    'a witnessed key in force and an unreadable one set aside');
  said({ record: 'recorded', set_aside: 'none' }, [
    "record-recorded: Taylor's record names a successor key from your escrow file. The verification server has not yet confirmed the record that names it."],
    'recorded, not yet witnessed');
  said({ record: 'unreadable', set_aside: 'none' }, [
    "record-unreadable: Whether Taylor's record names a successor key could not be read just now."],
    'a record that could not be read is not said to hold none');
  said({ record: 'unreadable', set_aside: 'unknown' }, [
    "record-unreadable: Whether Taylor's record names a successor key could not be read just now.",
    "aside-unknown: A successor key from an escrow file you checked is set aside. Whether Taylor's record already names it could not be read just now."],
    'a file set aside and a record that could not be read: no recording is promised');
  said({ record: 'witnessed', set_aside: 'none', checked: 'recorded_not_in_force' }, [
    "checked-not-in-force: This escrow file's successor key is in Taylor's record from an earlier check, but a later escrow file's key is the one in force, and checking this file again does not change that. If you still hold that later file, nothing needs doing. If you do not, make a new escrow file and check it, and keep this older file until the new one is saved, placed with whoever holds it, and shown here as confirmed by the verification server.",
    "record-witnessed: Taylor's record names a successor key from your escrow file, and the verification server has confirmed the record that names it."],
    'A checked again after B: B stays in force, and the page says so');
  said({ record: 'witnessed', set_aside: 'none', checked: 'in_force' }, [
    "checked-in-force: This escrow file's successor key is the one Taylor's record names.",
    "record-witnessed: Taylor's record names a successor key from your escrow file, and the verification server has confirmed the record that names it."],
    'the checked key is the one in force');
  said({ record: 'witnessed', set_aside: 'waiting', checked: 'not_set_aside' }, [
    "checked-not-set-aside: This check did not set this escrow file's successor key aside. Check the file again.",
    "record-witnessed: Taylor's record names a successor key from your escrow file, and the verification server has confirmed the record that names it.",
    "aside-waiting: A successor key from an escrow file you checked is set aside. It goes into Taylor's record with the next record that can carry it and that the verification server confirms. Checking another escrow file whose key is not in the record yet replaces it."],
    'a check whose key was not set aside says only what this check did, beside what is set aside');
  said({ record: 'none', set_aside: 'none', checked: 'no_successor' }, [
    "checked-no-successor: This escrow file holds no successor key: it was made before escrow files held one. Make a new escrow file to add one, and keep this file until the new one is saved and checked."],
    'an escrow sealed before the successor gives the record none, and the page says what adds one');
  S.stats = {};
  said({ record: 'recorded', set_aside: 'waiting' }, [
    'record-recorded: Their record names a successor key from your escrow file. The verification server has not yet confirmed the record that names it.',
    'aside-waiting: A successor key from an escrow file you checked is set aside. It goes into their record with the next record that can carry it and that the verification server confirms. Checking another escrow file whose key is not in the record yet replaces it.'],
    'the unnamed forms');
  S.stats = { name: 'Taylor' };
  applyBackups({ action: 'status', view: view() });

  // NOT YET NAMED: the sentences that name them say "them".
  S.stats = {};
  forgetBackupsSecrets();
  applyBackups({ action: 'status', view: view() });
  assert(text('.backups__intro').startsWith('What is kept of them,') && text('#bk-way-what') === 'Your passphrase seals their identity and snapshot keys, and a successor key a later release can use if the identity key is stolen. With that file, its passphrase and one snapshot kept elsewhere, they come back on any computer.', 'the unnamed forms: ' + text('#bk-way-what'));
});
</script>`
	modules := map[string][]byte{}
	data, err := staticFS.ReadFile("static/views/backups.js")
	if err != nil {
		t.Fatal(err)
	}
	modules["/views/backups.js"] = data
	modules["/state.js"] = []byte(`export const S = { view: 'settings' };`)
	modules["/util.js"] = utilStub(`export const $ = id => document.getElementById(id); export const esc = v => String(v ?? '').replace(/&/g,'&amp;').replace(/</g,'&lt;').replace(/"/g,'&quot;');`)
	modules["/ws.js"] = []byte(`export const frames = []; export function send(f) { f.request_id=String(frames.length+1); frames.push(f); return f.request_id; }`)

	modules["/overlay.js"] = []byte(`export const holders = []; export function holdReloadWhile(unsaved) { holders.push(unsaved); }`)
	runPageInEngines(t, page, modules)
}

func TestBackupsAsksForItsStylesheetAgainAfterAFailedFetch(t *testing.T) {
	page := `<!doctype html>
<div id="settings-stack"></div>
<script type="module">
import { S } from './state.js';
import { asks } from './shell/sheet.js';
import { backupsHTML, wireBackups, applyBackups } from './views/backups.js';
import { assert, run, until } from './__harness.js';
const st = document.getElementById('settings-stack');
S.renderBackups = () => { st.innerHTML = backupsHTML(); wireBackups(st); };
const view = { enabled: true, backup_keep: 8, secrets_ok: true, export_ok: true, encrypting: false, escrow_covers: false, snapshots: [] };
run(async () => {
  assert(asks.length === 0, 'the stylesheet was asked for before Backups was drawn');
  applyBackups({ action: 'status', view });
  assert(asks.length === 1 && asks[0].href === 'views/backups.css', 'the first drawing did not ask for the stylesheet: ' + JSON.stringify(asks.map(a => a.href)));
  assert(document.getElementById('bk-take') && document.getElementById('bk-pass'), 'the view waited for its stylesheet');
  applyBackups({ action: 'status', view });
  assert(asks.length === 1, 'a fetch already on its way was asked for again');
  asks[0].fail(new Error('held, then failed'));
  await until(() => asks[0].settled);
  applyBackups({ action: 'status', view });
  assert(asks.length === 2, 'A STYLESHEET THAT FAILED WAS NEVER ASKED FOR AGAIN');
  asks[1].done();
  await until(() => asks[1].settled);
  applyBackups({ action: 'status', view });
  assert(asks.length === 2, 'a stylesheet that loaded was asked for again');
});
</script>`
	modules := map[string][]byte{}
	data, err := staticFS.ReadFile("static/views/backups.js")
	if err != nil {
		t.Fatal(err)
	}
	modules["/views/backups.js"] = data
	modules["/state.js"] = []byte(`export const S = { view: 'settings' };`)
	modules["/util.js"] = utilStub(`export const $ = id => document.getElementById(id); export const esc = v => String(v ?? '').replace(/&/g,'&amp;').replace(/</g,'&lt;').replace(/"/g,'&quot;');`)
	modules["/ws.js"] = []byte(`export const frames = []; export function send(f) { f.request_id=String(frames.length+1); frames.push(f); return f.request_id; }`)

	modules["/shell/sheet.js"] = []byte(`export const asks = []; const pending = new Map();
export const sheet = href => {
  if (!pending.has(href)) pending.set(href, new Promise((done, fail) => {
    const ask = { href };
    ask.done = () => { done(); Promise.resolve().then(() => { ask.settled = true; }); };
    ask.fail = err => { pending.delete(href); fail(err); Promise.resolve().then(() => { ask.settled = true; }); };
    asks.push(ask);
  }));
  return pending.get(href);
};`)
	runPageInEngines(t, page, modules)
}

func TestTheBackupsSuccessorLinesWithNoWitness(t *testing.T) {
	for _, c := range []struct{ name, stats, over, want string }{
		{"the record and the set-aside, named", `{ name: 'Taylor' }`, `{ record: 'recorded_no_witness', set_aside: 'no_witness' }`, `[
    "record-recorded-no-witness: Taylor's record names a successor key from your escrow file. No verification server is set, so none will confirm it.",
    "aside-no-witness: A successor key from an escrow file you checked is set aside. Taylor's record does not name it, and no verification server is set. Your escrow file holds it either way."]`},
		{"the record and the set-aside, unnamed", `{}`, `{ record: 'recorded_no_witness', set_aside: 'no_witness' }`, `[
    'record-recorded-no-witness: Their record names a successor key from your escrow file. No verification server is set, so none will confirm it.',
    'aside-no-witness: A successor key from an escrow file you checked is set aside. Their record does not name it, and no verification server is set. Your escrow file holds it either way.']`},
		{"an older file checked again", `{ name: 'Taylor' }`, `{ record: 'witnessed', set_aside: 'none', checked: 'not_in_force_no_witness' }`, `[
    "checked-not-in-force-no-witness: This escrow file's successor key is in Taylor's record from an earlier check, but a later escrow file's key is the one in force, and checking this file again does not change that. If you still hold that later file, nothing needs doing. If you do not, know that no verification server is set, and without one a new escrow file's key cannot replace the one in force. Keep this file.",
    "record-witnessed: Taylor's record names a successor key from your escrow file, and the verification server has confirmed the record that names it."]`},
	} {
		t.Run(c.name, func(t *testing.T) {
			page := `<!doctype html>
<div id="settings-stack"></div>
<script type="module">
import { S } from './state.js';
import { frames } from './ws.js';
import { backupsHTML, wireBackups, applyBackups as receiveBackups } from './views/backups.js';
import { assert, run } from './__harness.js';
const st = document.getElementById('settings-stack');
S.renderBackups = () => { st.innerHTML = backupsHTML(); wireBackups(st); };
const acts = a => frames.filter(f => f.type === 'backups' && f.backups.action === a);
const applyBackups = reply => receiveBackups(reply, acts(reply.action).at(-1)?.request_id);
const view = over => Object.assign({ enabled: true, backup_keep: 14, secrets_ok: true, export_ok: true, encrypting: true, escrow_covers: true,
  escrow_checked_at: new Date().toISOString(), snapshots: [], last_pass: { at: new Date().toISOString(), outcome: 'ok' } }, over || {});
run(async () => {
  S.stats = ` + c.stats + `;
  applyBackups({ action: 'status', view: view({ successor: ` + c.over + ` }) });
  const got = [...st.querySelectorAll('[data-successor]')].map(p => p.dataset.successor + ': ' + p.textContent);
  const want = ` + c.want + `;
  assert(JSON.stringify(got) === JSON.stringify(want), 'the lines: ' + JSON.stringify(got));
});
</script>`
			runPageInEngines(t, page, backupsModules(t))
		})
	}
}

func backupsModules(t *testing.T) map[string][]byte {
	t.Helper()
	data, err := staticFS.ReadFile("static/views/backups.js")
	if err != nil {
		t.Fatal(err)
	}
	return map[string][]byte{
		"/views/backups.js": data,
		"/state.js":         []byte(`export const S = { view: 'settings' };`),
		"/util.js":          utilStub(`export const $ = id => document.getElementById(id); export const esc = v => String(v ?? '').replace(/&/g,'&amp;').replace(/</g,'&lt;').replace(/"/g,'&quot;');`),
		"/ws.js":            []byte(`export const frames = []; export function send(f) { f.request_id=String(frames.length+1); frames.push(f); return f.request_id; }`),
		"/overlay.js":       []byte(`export const holders = []; export function holdReloadWhile(unsaved) { holders.push(unsaved); }`),
	}
}
