import { S } from './state.js';
import { $, esc, b64 } from './util.js';
import { morphHTML, afterMorph } from './dom.js';
import { renderInto } from './announce.js';
import { send } from './ws.js';
import { holdReloadWhile } from './overlay.js';
import { signedFetch } from './pagekey.js';
import { settingName } from './views/settings/technical/setting-names.js';

let step = 'closed';
let back = 'keys';
let busy = false;
let act = '';
let said = null;
let begun = null;
let keys = null;
let snapshot = '';
let progress = '';
let secretsOK = true;
let restoreRequest = '', restoreProvider = '';
holdReloadWhile(() => busy || step === 'snapshot' || step === 'restoring' || !!(document.getElementById('fbr-pass') || {}).value);

const body = () => $('fb-restore-body');
function say(kind, text) { said = { kind, text }; render(); }

export function renderRestoreDoor() {
  const open = $('fb-restore-open');
  if (!open) return;
  open.hidden = step !== 'closed' || !!S.identityExists;
  open.onclick = () => { step = 'keys'; said = null; send({ type: 'restore_new', restore_new: { action: 'hello' } }); render(); };
  render();
}

function render() {
  const el = body();
  if (!el) return;
  const open = $('fb-restore-open');
  if (open) open.hidden = step !== 'closed' || !!S.identityExists;
  el.hidden = step === 'closed' || !!S.identityExists;
  if (el.hidden) { morphHTML(el, ''); return; }
  let html = '<h2 style="margin-top:6px">Restore an identity</h2>' +
    '<p class="lead">Moving an identity here from another computer? You need the backup file and its passphrase.</p>';
  if (!secretsOK) {
    html += '<div class="err" data-nosecrets data-announce>To restore, open this page on the computer where AII OS runs.</div>';
    renderInto(el, html); return;
  }
  html += '<div data-step="keys"><label class="f">1 · THE ESCROW FILE</label>';
  if (keys) {
    html += '<div class="ok" data-keys-ok data-announce>This identity\'s keys are on this computer.</div>';
  } else {
    if (begun) html += '<div class="err" data-begun data-announce>A restore was started here and not finished. To go on with it, open the escrow file again below; to end it, press "Withdraw these keys".</div>';
    html += '<input type="file" id="fbr-escrow" accept=".age">' +
      '<label class="f">ITS PASSPHRASE</label><input type="password" id="fbr-pass" autocomplete="off">' +
      '<div style="margin-top:10px"><button class="btn" id="fbr-keys"' + (busy ? ' disabled' : '') + '>' + (busy && act === 'opening' ? 'Opening…' : 'Open it') + '</button></div>';
  }
  html += '</div>';
  if (keys) {
    html += '<div data-step="snapshot" style="margin-top:16px"><label class="f">2 · THE SNAPSHOT</label>';
    if (snapshot) {
      html += '<div class="ok" data-snapshot-ok data-announce>This backup is already here.</div>';
    } else {
      html += (keys.holds_snapshot_key
        ? '<div class="fb-hint">The encrypted snapshot file, named <span style="font-family:var(--mono)">ledger-&lt;date&gt;-seq&lt;N&gt;.tar.age</span>. Do not rename it.</div><input type="file" id="fbr-snap" accept=".age">'
        : '<div class="fb-hint">This escrow was made before snapshots were encrypted, so pick a plaintext snapshot\'s FOLDER, named <span style="font-family:var(--mono)">ledger-&lt;date&gt;-seq&lt;N&gt;</span>.</div>') +
        '<div class="fb-hint" style="margin-top:8px">Or a plaintext snapshot\'s folder:</div><input type="file" id="fbr-folder" webkitdirectory>' +
        '<div style="margin-top:10px"><button class="btn" id="fbr-send"' + (busy ? ' disabled' : '') + '>' + (busy && act === 'sending' ? esc(progress || 'Sending…') : 'Send it here') + '</button></div>';
    }
    html += '</div>';
  }
  if (keys && snapshot) {
    html += '<div data-step="restore" style="margin-top:16px"><label class="f">3 · RESTORE</label>' +
      '<div class="fb-hint" data-restore-says>The snapshot is proved before anything is put in place, and held to the keys above: another identity\'s snapshot is refused. Anything after this backup was made is not in it. If the witness attested records this snapshot does not hold, the next anchor is refused as a rollback and the identity enters SAFE until you deal with it — see Backups after the restore.</div>' +
      '<div style="margin-top:10px"><button class="btn" id="fbr-restore" style="width:100%"' + (busy ? ' disabled' : '') + '>' + (step === 'restoring' ? 'Proving and restoring…' : 'Restore') + '</button></div></div>';
  }
  if (said) html += '<div class="' + (said.kind === 'ok' ? 'ok' : 'err') + '" data-restore-said data-announce style="margin-top:12px">' + esc(said.text) + '</div>';
  if (keys || begun) html += '<div style="margin-top:14px"><button class="btn ghost" id="fbr-withdraw" type="button"' + (busy ? ' disabled' : '') + '>' + (step === 'withdrawing' ? 'Withdrawing…' : 'Withdraw these keys') + '</button></div>';
  html += '<div style="margin-top:14px"><button class="btn ghost" id="fbr-close" type="button"' + (busy ? ' disabled' : '') + '>Back to Birth</button></div>';
  renderInto(el, html);
  afterMorph(el, wire);
}

function readB64(file, then) {
  const r = new FileReader();
  r.onload = () => then(b64(r.result));
  r.onerror = () => { busy = false; say('err', 'That file could not be read.'); };
  r.readAsArrayBuffer(file);
}

async function put(name, member, file) {
  const q = '/restore/upload?snapshot=' + encodeURIComponent(name) + (member ? '&member=' + encodeURIComponent(member) : '');
  const res = await signedFetch(q, { method: 'POST', body: file, credentials: 'same-origin' });
  if (!res.ok) throw new Error((await res.text()).trim() || 'the upload was refused');
}

function wire() {
  const k = $('fbr-keys');
  if (k) k.onclick = () => {
    const f = $('fbr-escrow').files[0], pass = $('fbr-pass').value;
    if (!f) return say('err', 'Pick the escrow file first.');
    if (f.size > 65536) return say('err', 'That file is larger than any escrow file.');
    if (!pass) return say('err', 'Type the escrow file\'s passphrase.');
    busy = true; act = 'opening'; said = null; render();
    readB64(f, b64 => { if (!send({ type: 'restore_new', restore_new: { action: 'keys', file_b64: b64, passphrase: pass } })) { busy = false; say('err', 'Not connected — nothing was sent.'); } });
  };
  const s = $('fbr-send');
  if (s) s.onclick = async () => {
    const one = $('fbr-snap') && $('fbr-snap').files[0];
    const many = $('fbr-folder') ? Array.from($('fbr-folder').files) : [];
    if (!one && !many.length) return say('err', 'Pick the snapshot first.');
    busy = true; act = 'sending'; said = null; progress = 'Sending…'; render();
    try {
      let name;
      if (one) {
        name = one.name;
        await put(name, '', one);
      } else {
        name = (many[0].webkitRelativePath || '').split('/')[0];
        let n = 0;
        for (const f of many) {
          const rel = (f.webkitRelativePath || f.name).split('/').slice(1).join('/');
          if (!rel) continue;
          await put(name, rel, f);
          progress = 'Sent ' + (++n) + ' of ' + many.length + '…'; render();
        }
      }
      snapshot = name; busy = false; progress = ''; render();
    } catch (e) { busy = false; progress = ''; say('err', String(e.message || e)); }
  };
  const r = $('fbr-restore');
  if (r) r.onclick = () => {
    const p = S.providers[parseInt(($('fb-provider') || {}).value, 10)];
    if (!p) return say('err', 'Choose the provider and model above first: a restored identity needs a mind to run on.');
    S.fbKeyRefusal?.('');
    busy = true; act = 'restoring'; step = 'restoring'; said = null; render();
    const provider = { provider: p.name, model: $('fb-model').value, api_key: $('fb-apikey').value, endpoint: p.local ? $('fb-url').value.trim() : p.endpoint };
    restoreProvider = p.name;
    restoreRequest = send({ type: 'restore_new', restore_new: { action: 'restore', snapshot, provider } }) || '';
    if (!restoreRequest) { restoreProvider = ''; busy = false; step = 'snapshot'; say('err', 'Not connected — nothing was sent.'); }
  };
  const w = $('fbr-withdraw');
  if (w) w.onclick = () => {
    const got = received();
    const only = got.length === 1 ? 'Only the keys this page put here from your escrow file are removed, with the snapshot this page received (' + got[0] + '); your own copy of it is not touched.'
      : got.length ? 'Only the keys this page put here from your escrow file are removed, with the snapshots this page received (' + got.join(', ') + '); your own copies of them are not touched.'
      : 'Only the keys this page put here from your escrow file are removed.';
    if (!window.confirm('Remove this identity\'s keys from this computer? ' + only + ' You can\'t restore it here until you add them again.')) return;
    back = step;
    busy = true; act = 'withdrawing'; step = 'withdrawing'; said = null; render();
    if (!send({ type: 'restore_new', restore_new: { action: 'withdraw' } })) { busy = false; step = back; say('err', 'Not connected — nothing was sent.'); }
  };
  const c = $('fbr-close');
  if (c) c.onclick = () => { step = 'closed'; said = null; render(); };
}

function received() {
  const got = ((begun && begun.received) || []).slice();
  if (snapshot && !got.includes(snapshot)) got.push(snapshot);
  return got;
}

export function applyRestoreNew(reply, requestID) {
  if (!reply) return;
  secretsOK = reply.secrets_ok !== false;
  if (reply.action === 'hello') {
    if (secretsOK) {
      begun = reply.begun || null;
      if (keys && (!begun || begun.identity !== keys.identity)) { keys = null; if (step === 'snapshot') step = 'keys'; }
    }
    render(); return;
  }
  if (reply.action === 'restore') {
    if (requestID && (!restoreRequest || requestID !== restoreRequest)) return;
    if (reply.key_refused && (!restoreRequest || !requestID || requestID !== restoreRequest)) return;
    const ownerProvider = restoreProvider;
    restoreRequest = '';
    restoreProvider = '';
    const wasRestoring = step === 'restoring';
    busy = false;
    if (reply.error) {
      if (wasRestoring) step = 'snapshot';
      const cur = S.providers[parseInt(($('fb-provider') || {}).value, 10)];
      const sameProvider = !!(cur && cur.name === ownerProvider);
      if (reply.key_refused && wasRestoring && sameProvider && S.fbKeyRefusal?.(reply.error)) {
        said = null; render(); return;
      }
      if (sameProvider) S.fbKeyRefusal?.('');
      say('err', reply.error);
      return;
    }
    S.fbKeyRefusal?.('');
    if (reply.done) {
      step = 'done';
      const carried = reply.done.portable;
      if (!carried) {
        say('ok', 'Restored through record ' + reply.done.restored_to + '. Opening the identity\'s page…');
        setTimeout(() => location.reload(), 1200);
        return;
      }
      say('ok', 'Restored through record ' + reply.done.restored_to + '.');
      const el = $('fb-result');
      if (el) {
        morphHTML(el, portableSummary(carried) + '<p><button class="btn" data-open-identity>Open the identity\'s page</button></p>');
        afterMorph(el, () => {
          const openBtn = el.querySelector('[data-open-identity]');
          if (openBtn) openBtn.onclick = () => location.reload();
          wireInstallOffered(el);
        });
      }
    }
    return;
  }
  busy = false;
  if (reply.error) {
    if (step === 'withdrawing') step = back;
    say('err', reply.error);
    return;
  }
  if (reply.action === 'withdraw' && reply.withdrawn) {
    begun = null; keys = null; snapshot = ''; progress = ''; said = null; step = 'closed';
    restoreRequest = ''; restoreProvider = '';
    render();
    const el = $('fb-result');
    if (el) morphHTML(el, '<div class="ok" data-withdrawn>' + esc('This identity\'s keys were removed from this computer. Your escrow file still holds them. You can birth a new identity here now, or restore one.') + '</div>');
    return;
  }
  if (reply.action === 'keys' && reply.keys) { keys = reply.keys; begun = { identity: keys.identity, received: (begun && begun.received) || [] }; step = 'snapshot'; said = null; render(); return; }
}

const PLUGINS_PAGE = 'Settings → Plugins and permissions';
const notCarriedGroups = [
  { keys: ['plugins.grants'], thing: 'Plugin permissions', page: PLUGINS_PAGE },
  { keys: ['plugins.settings'], thing: 'Plugin settings', page: PLUGINS_PAGE },
  { keys: ['plugins.auth_profiles'], thing: 'Plugin sign-ins', page: PLUGINS_PAGE },
  { keys: ['tools.extra_roots', 'projects.root'], thing: 'The folders the tools could reach', page: PLUGINS_PAGE },
  { keys: ['speech.stt.api_key_env', 'speech.tts.api_key_env'], thing: 'The keys for listening and speaking', page: 'Settings → Voice' },
  { keys: ['speech.speakers', 'speech.operator_speakers'], thing: 'The people known by their voice', page: 'Settings → Voice' },
  { keys: ['llm.api_key_env'], thing: 'The name of the model key\'s variable', page: 'Settings → Model' },
  { keys: ['dashboard.'], thing: 'How this page is reached and signed in to', page: 'Settings → Access' },
  { keys: ['updates.'], thing: 'Where updates come from and how often they are looked for', page: 'Settings → App' },
];
const settingPage = k => k.startsWith('llm.') ? 'Settings → Model' : k.startsWith('speech.') ? 'Settings → Voice'
  : k.startsWith('maintenance.') ? 'Settings → Backups' : (k === 'timezone' || k.startsWith('updates.')) ? 'Settings → App' : 'Settings → Technical';
const matches = (key, prefix) => prefix.endsWith('.') ? key.startsWith(prefix) : (key === prefix || key.startsWith(prefix + '.'));

export function portableSummary(p) {
  const lines = [];
  const readErrors = Object.entries(p.read_errors || {});
  if (readErrors.length) {
    lines.push(esc('What the snapshot carried could not be read, so nothing carried was applied yet; it is kept on disk to retry on the next start:') +
      '<ul>' + readErrors.map(([k, why]) => '<li>' + esc(k + ': ' + why) + '</li>').join('') + '</ul>');
  }
  const applied = (p.settings_applied || []).length;
  if (applied) lines.push(esc(applied === 1 ? '1 setting came back.' : applied + ' settings came back. Some take effect the next time the identity starts.'));
  if (p.settings_durability_warning) lines.push(esc(p.settings_durability_warning));
  const refused = Object.entries(p.settings_refused || {});
  if (refused.length) {
    lines.push(esc('These settings did not come back:') + '<ul>' + refused.map(([k, why]) => {
      const n = settingName(k);
      return '<li>' + esc((n.words || k) + ': ' + why + '. Set it again in ' + (n.page || settingPage(k)) + '.') + (n.words ? ' <small>' + esc(k) + '</small>' : '') + '</li>';
    }).join('') + '</ul>');
  }
  const plugins = p.plugins || [];
  const installed = plugins.filter(x => x.outcome === 'installed');
  if (installed.length) {
    lines.push(esc('Plugins installed again:') + '<ul>' + installed.map(x => '<li>' + esc(x.id + ' ' + x.version + (x.waits_for_start ? ': it waits for you to press Start in ' + PLUGINS_PAGE + '.' : '.')) + '</li>').join('') + '</ul>');
  }
  const differs = plugins.filter(x => x.outcome === 'differs');
  if (differs.length) {
    lines.push(esc('Plugins not installed, because another version is available now:') + '<ul>' + differs.map(x => '<li>' + esc(x.same_version_diff
      ? x.id + ' ' + x.version + ': The package offered now is not the one you had installed, though its version is the same. Install it in ' + PLUGINS_PAGE + '.'
      : x.id + ': you had ' + x.version + '; ' + x.offered_version + ' available. Install it in ' + PLUGINS_PAGE + '.') +
      ' <button class="btn sm" data-install-offered="' + esc(x.id) + '" data-version="' + esc(x.offered_version) + '" data-sha256="' + esc(x.offered_sha256 || '') + '">Install ' + esc(x.offered_version) + '</button></li>').join('') + '</ul>');
  }
  const missing = plugins.filter(x => x.outcome === 'not_restored');
  if (missing.length) {
    lines.push(esc('Plugins that did not come back:') + '<ul>' + missing.map(x => '<li>' + esc(x.id + (x.version ? ' ' + x.version : '') + ': ' + (x.why || 'not offered') + '. Install it again in ' + PLUGINS_PAGE + '.') + '</li>').join('') + '</ul>');
  }
  const notCarried = p.not_carried || [];
  const named = notCarriedGroups.filter(g => notCarried.some(k => g.keys.some(prefix => matches(k, prefix))));
  if (named.length) {
    lines.push(esc('Set on the old computer and not carried:') + '<ul>' + named.map(g => '<li>' + esc(g.thing + ': give it again in ' + g.page + '.') + '</li>').join('') + '</ul>');
  }
  lines.push(esc('The model\'s keys are never carried in a snapshot: give them in Settings → Model.'));
  if (notCarried.length) {
    lines.push('<details><summary>' + esc('Everything the old computer had set that was not carried') + '</summary><ul>' + notCarried.map(k => '<li>' + esc(k) + '</li>').join('') + '</ul></details>');
  }
  return '<div class="ok" data-portable>' + lines.map(l => '<p>' + l + '</p>').join('') + '</div>';
}

export function wireInstallOffered(root) {
  root.querySelectorAll('[data-install-offered]').forEach(btn => {
    const label = btn.dataset.installLabel || btn.textContent;
    btn.onclick = () => {
      const plugin = { action: 'install', id: btn.dataset.installOffered, target_version: btn.dataset.version, target_sha256: btn.dataset.sha256 };
      const said = btn.parentElement.querySelector('[data-install-said]');
      if (said) said.remove();
      const requestID = send({ type: 'plugin', plugin });
      if (!requestID) {
        sayBeside(btn, 'Not connected — nothing was sent. Press again once connected.');
        return;
      }
      btn.disabled = true;
      btn.textContent = 'Installing…';
      btn.dataset.installRequest = requestID;
      btn.dataset.installLabel = label;
    };
  });
}

function pressFor(requestID) {
  if (!requestID) return null;
  return [...document.querySelectorAll('[data-install-request]')].find(b => b.dataset.installRequest === requestID) || null;
}

function sayBeside(btn, words) {
  const el = document.createElement('span');
  el.setAttribute('data-install-said', '');
  el.textContent = ' ' + words;
  btn.after(el);
}

S.restoreInstallDone = requestID => {
  const btn = pressFor(requestID);
  if (!btn) return false;
  delete btn.dataset.installRequest;
  btn.textContent = 'Installed';
  return true;
};
S.restoreInstallLost = () => {
  document.querySelectorAll('[data-install-request]').forEach(btn => {
    delete btn.dataset.installRequest;
    btn.disabled = false;
    btn.textContent = btn.dataset.installLabel || btn.textContent;
    sayBeside(btn, 'The connection dropped before the answer, so whether it installed is not known. Pressing again asks for exactly this release.');
  });
};
S.restoreInstallRefused = (requestID, text) => {
  const btn = pressFor(requestID);
  if (!btn) return false;
  delete btn.dataset.installRequest;
  btn.disabled = false;
  btn.textContent = btn.dataset.installLabel || btn.textContent;
  sayBeside(btn, 'Not installed: ' + text);
  return true;
};

export function restoreDoorState() { return { step, busy, begun, keys, snapshot, secretsOK }; }
