package dashboard

import "testing"

func TestThePageOffersBothWaysOnFromAMissingSnapshotKey(t *testing.T) {
	page := `<!doctype html>
<div id="settings-stack"></div>
<script type="module">
import { S } from './state.js';
import { frames } from './ws.js';
import { backupsHTML, wireBackups, applyBackups as receiveBackups, forgetBackupsSecrets } from './views/backups.js';
import { assert, run } from './__harness.js';
const st = document.getElementById('settings-stack');
S.renderBackups = () => { st.innerHTML = backupsHTML(); wireBackups(st); };
const last = () => frames[frames.length - 1];
const acts = a => frames.filter(f => f.type === 'backups' && f.backups.action === a);
const applyBackups = reply => receiveBackups(reply, acts(reply.action).at(-1)?.request_id);
const until = async (cond, what) => { for (let i = 0; i < 400; i++) { if (cond()) return; await new Promise(r => setTimeout(r, 25)); } throw new Error('never happened: ' + what); };
const text = sel => (st.querySelector(sel) || { textContent: '' }).textContent;
const pick = (id, bytes) => { const dt = new DataTransfer(); dt.items.add(new File([bytes], 'escrow.age')); document.getElementById(id).files = dt.files; };
const view = over => Object.assign({ enabled: true, backup_keep: 8, secrets_ok: true, export_ok: true, safe: false, encrypting: false, escrow_covers: false, snapshots: [],
  unencrypted: 'original_snapshot_key_missing', new_key_open: true,
  unencrypted_text: 'The original snapshot key is missing. If you have the escrow file that holds it, check it below and it is put back. Otherwise start a new key below. Snapshots made with the original key open only with that key.' }, over || {});
run(async () => {
  applyBackups({ action: 'status', view: view() });
  const card = text('[data-missing-key]');
  assert(st.querySelector('[data-missing-key]') && /puts that key back/.test(card) && document.getElementById('bk-missback').textContent === 'Check it and put the key back',
    'THE PAGE DOES NOT SAY BEFORE THE ACT THAT A CHECK PUTS THE KEY BACK: ' + card);
  assert(!/\baii\s/.test(st.textContent) && !/command/i.test(st.textContent), 'the page tells somebody to use a terminal: ' + st.textContent);

  // The way back: the file and its passphrase, and what the check did, said.
  document.getElementById('bk-misspass').value = 'correct horse battery';
  pick('bk-missfile', new Uint8Array([7, 8]));
  document.getElementById('bk-missback').click();
  await until(() => acts('snapshot_key_put_back').length === 1, 'the put-back is sent');
  assert(last().backups.passphrase === 'correct horse battery' && last().backups.file_b64 === btoa(String.fromCharCode(7, 8)), 'the check carries the file and the passphrase');
  applyBackups({ action: 'snapshot_key_put_back', view: view({ unencrypted: '', encrypting: true, escrow_covers: true, new_key_open: false,
    escrow_check_said: 'That escrow file holds the snapshot key this machine last had checked. It is put back, and the escrow is checked.' }) });
  assert(/It is put back/.test(text('[data-card="escrow"] [data-said]')), 'what the check did is not said: ' + text('[data-card="escrow"]'));

  // The new key: asked for twice, the second time with what it means.
  applyBackups({ action: 'status', view: view() });
  assert(!st.querySelector('[data-newkey-confirm]'), 'the confirmation is shown before it is asked for');
  assert(/Keep any escrow file of the original key/.test(text('[data-missing-key]')), 'THE INVITATION TO A NEW KEY DOES NOT SAY TO KEEP THE ORIGINAL ESCROW FILE: ' + text('[data-missing-key]'));
  document.getElementById('bk-newkey').click();
  assert(/open only with that key/.test(text('[data-newkey-confirm]')) && /Keep any escrow file of the original key/.test(text('[data-newkey-confirm]')) && acts('snapshot_key_new').length === 0, 'THE FIRST PRESS ACTS, or does not say what it means: ' + text('[data-missing-key]'));
  document.getElementById('bk-newkey-no').click();
  assert(!st.querySelector('[data-newkey-confirm]') && acts('snapshot_key_new').length === 0, 'cancelling acts');
  document.getElementById('bk-newkey').click();
  document.getElementById('bk-newkey-yes').click();
  await until(() => acts('snapshot_key_new').length === 1, 'the new key act is sent');
  applyBackups({ action: 'snapshot_key_new', view: view({ unencrypted: 'escrow_receipt_mismatch', new_key_open: false }),
    said: 'A new snapshot key is in place. Make an escrow file below and check it; no snapshot is taken until then. Snapshots made with the original key open only with that key.' });
  assert(/A new snapshot key is in place/.test(text('[data-card="escrow"] [data-said]')) && !st.querySelector('[data-missing-key]'), 'what was done is not said, or the form stays: ' + text('[data-card="escrow"]'));

  // A record of the check that does not read: the new key, and no put-back.
  applyBackups({ action: 'status', view: view({ unencrypted: 'snapshot_key_history_unknown', new_key_open: true }) });
  assert(document.getElementById('bk-newkey') && !document.getElementById('bk-missback') && /does not read/.test(text('[data-missing-key]')), 'a record that does not read is not offered the new key alone: ' + text('[data-card="escrow"]'));
  // No other state, and no SAFE start, is offered a new key.
  for (const u of ['snapshot_key_history_unknown', 'no_escrow_checked', 'escrow_receipt_mismatch', '']) {
    applyBackups({ action: 'status', view: view({ unencrypted: u, new_key_open: false }) });
    assert(!st.querySelector('[data-missing-key]') && !document.getElementById('bk-newkey'), 'a new key is offered in the state "' + u + '"');
  }
  applyBackups({ action: 'status', view: view({ safe: true }) });
  assert(!document.getElementById('bk-newkey') && !document.getElementById('bk-missback'), 'a SAFE start is offered the missing key\'s form');
  forgetBackupsSecrets();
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
	runPageInEngines(t, page, modules)
}
