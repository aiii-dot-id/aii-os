import { S } from '../../state.js';
import { esc } from '../../util.js';
import { send } from '../../ws.js';
import { renderPlugins } from '../plugins.js';

export function storedCounts(s) {
  const count = (n, one, many) => (n === 1 ? '1 ' + one : n + ' ' + many);
  const base = count(s.memories || 0, 'memory', 'memories') + (s.replaced ? ' (' + s.replaced + ' of them replaced)' : '') +
    ' and ' + count(s.keys || 0, 'key', 'keys');
  if (!s.set_aside) return base;
  const parts = [];
  if (s.memories || s.keys) parts.push(base);
  if (s.files) parts.push(count(s.files, 'private file', 'private files'));
  if (s.models) parts.push(count(s.models, 'model file', 'model files'));
  if (s.settings) parts.push(count(s.settings, 'saved setting', 'saved settings'));
  return parts.length ? parts.join(', ') : base;
}

function formatDataBytes(n) {
  if (!n || n < 1024) return (n || 0) + ' bytes';
  if (n < 1024 * 1024) return (n / 1024).toFixed(1) + ' KiB';
  return (n / (1024 * 1024)).toFixed(1) + ' MiB';
}

export function storedKeptSummary(s) {
  const count = (n, one, many) => (n === 1 ? '1 ' + one : n + ' ' + many);
  const parts = [];
  if (s.memories || s.keys || (!s.data_files && !s.data_marker_pending && !s.pasted_keys)) parts.push(storedCounts(s));
  if (s.data_files) parts.push(count(s.data_files, 'data file', 'data files') + ' (' + formatDataBytes(s.data_bytes) + ')');
  else if (s.data_marker_pending) parts.push('data owner marker pending cleanup');
  if (s.pasted_keys) parts.push(count(s.pasted_keys, 'pasted key', 'pasted keys'));
  return parts.join(', ');
}

function pastedKeysLabel(s) {
  const count = (n, one, many) => (n === 1 ? '1 ' + one : n + ' ' + many);
  const base = count(s.pasted_keys, 'pasted key', 'pasted keys');
  const names = Array.isArray(s.pasted_key_names) ? s.pasted_key_names.filter(Boolean) : [];
  return names.length ? base + ' (' + names.join(', ') + ')' : base;
}

function storedExtraHTML(s) {
  const count = (n, one, many) => (n === 1 ? '1 ' + one : n + ' ' + many);
  const bits = [];
  if (s.data_files) bits.push(count(s.data_files, 'private data file', 'private data files') + ' (' + formatDataBytes(s.data_bytes) + ')');
  else if (s.data_marker_pending) bits.push('data owner marker pending cleanup');
  if (s.pasted_keys) bits.push(pastedKeysLabel(s));
  if (s.receipts) bits.push(count(s.receipts, 'host receipt kept', 'host receipts kept'));
  if (!bits.length) return '';
  return '<div class="store-hint" data-stored-extra>' + esc(bits.join(' · ')) + '</div>';
}

export function storedHTML(pl) {
  const stored = (pl && pl.stored) || [];
  const failed = (pl && pl.stored_error) || '', removed = (pl && pl.stored_removed) || '';
  const syncPending = !!(pl && pl.stored_data_sync_pending);
  if (!stored.length && !failed && !removed && !syncPending) return '';
  const days = (pl && pl.stored_replaced_days) || 0;
  const rows = stored.map(s => {
    const id = esc(s.id);
    const hasDB = s.set_aside ? !!(s.memories || s.keys || s.files || s.models || s.settings) : !!(s.memories || s.keys);
    const active = !!(s.installed || s.pending);
    const removeDB = hasDB ? '<button class="btn sm ghost" data-stored-remove="' + id + '">Remove what it stored</button>' : '';
    const removeData = s.data_files
      ? '<button class="btn sm ghost" data-stored-remove-data="' + id + '"' +
        (active ? ' disabled title="Uninstall this plugin before removing its data files"' : '') + '>Remove data files</button>'
      : (s.data_marker_pending
        ? '<button class="btn sm ghost" data-stored-remove-data-marker="' + id + '"' +
          (active ? ' disabled title="Uninstall this plugin before removing its data marker"' : '') + '>Finish removing data marker</button>'
        : '');
    const removeKeys = s.pasted_keys
      ? '<button class="btn sm ghost" data-stored-remove-keys="' + id + '">Remove pasted keys</button>'
      : '';
    return '<div class="store-row" data-stored="' + id + '"><div class="store-main">' +
      '<div><b>' + id + '</b> <span class="store-hint">' + esc(storedInstalled(s)) + '</span></div>' +
      (hasDB ? '<div class="store-hint">' + esc(storedCounts(s)) + '</div>' : '') +
      storedExtraHTML(s) + storedReadHTML(s) + '</div>' +
      '<div class="store-actions">' + storedReadButtons(s) + removeDB + removeData + removeKeys + '</div></div>';
  }).join('');
  const syncRetry = syncPending
    ? '<div class="savebar"><button class="btn sm ghost" data-stored-sync-data>Retry data directory sync</button></div>'
    : '';
  return '<div class="card" data-stored-card><h3>STORED BY PLUGINS</h3>' +
    '<div class="dim-note">What each plugin has stored in this identity\'s database: its memories and its keys. Uninstalling a plugin removes its package and nothing it stored.' +
    (days ? ' A replaced memory is removed on its own ' + days + ' days after it was replaced (plugins.runtime.replaced_memory_days in the config file); a plugin may hold as many memories as plugins.runtime.max_memories allows.' : '') + '</div>' +
    '<div class="dim-note" data-stored-policy>Private data files under plugins-data and keys pasted on a plugin\'s card also stay after uninstall until you remove them below. Host receipts (plugin_receipts) stay because this identity\'s record may cite them, and machine-shared plugin-store models stay for any other identity on this machine.</div>' +
    (failed ? '<div class="prep-err" data-stored-error>' + esc(failed) + '</div>' : '') + rows +
    (removed ? '<div class="dim-note" data-stored-removed>' + esc(removed) + '</div>' : '') + syncRetry + '</div>';
}
export function wireStored(st) {
  st.querySelectorAll('[data-stored-remove]').forEach(btn => { btn.onclick = () => {
    const id = btn.dataset.storedRemove;
    const s = ((S.config && S.config.plugins && S.config.plugins.stored) || []).find(x => x.id === id);
    if (!s) return;
    const ask = s.set_aside
      ? 'Remove set-aside data ' + id + ' left behind for ' + (s.for_plugin || id) + '? ' + storedCounts(s) + ' will be deleted. Snapshots and exports already made still hold them.' +
        ((s.memories || s.keys) && !(storedRead && storedRead.id === id) ? ' You have not opened them on this page: Cancel, then Read its memories or Read its keys, to read them first.' : '')
      : 'Remove what ' + id + ' stored in this identity\'s database? ' + storedCounts(s) + ' will be deleted from it. Snapshots and exports already made still hold them.' +
        (s.installed || s.pending ? ' The plugin stays installed, with an empty record.' : '') +
        (storedRead && storedRead.id === id ? '' : ' You have not opened them on this page: Cancel, then Read its memories or Read its keys, to read them first.');
    if (window.confirm && !window.confirm(ask)) return;
    btn.disabled = true; btn.textContent = 'Removing…';
    send({ type: 'plugin', plugin: { action: 'remove_stored', id: id } });
  }; });
  st.querySelectorAll('[data-stored-remove-data]').forEach(btn => { btn.onclick = () => {
    const id = btn.dataset.storedRemoveData;
    const s = ((S.config && S.config.plugins && S.config.plugins.stored) || []).find(x => x.id === id);
    if (!s || !s.data_files || s.installed || s.pending) return;
    const count = s.data_files === 1 ? '1 file' : s.data_files + ' files';
    const ask = 'Remove ' + id + '\'s private data files under plugins-data (' + count + ', ' + formatDataBytes(s.data_bytes) + ')? Snapshots and exports already made may still hold copies, and host receipts (plugin_receipts) and machine-shared plugin-store models are kept.';
    if (window.confirm && !window.confirm(ask)) return;
    btn.disabled = true; btn.textContent = 'Removing…';
    send({ type: 'plugin', plugin: { action: 'remove_data', id: id } });
  }; });
  st.querySelectorAll('[data-stored-remove-data-marker]').forEach(btn => { btn.onclick = () => {
    const id = btn.dataset.storedRemoveDataMarker;
    const s = ((S.config && S.config.plugins && S.config.plugins.stored) || []).find(x => x.id === id);
    if (!s || !s.data_marker_pending || s.installed || s.pending) return;
    const ask = 'Finish removing ' + id + '\'s remaining plugin data owner marker under plugins-data? Its private data files are already gone.';
    if (window.confirm && !window.confirm(ask)) return;
    btn.disabled = true; btn.textContent = 'Removing…';
    send({ type: 'plugin', plugin: { action: 'remove_data_marker', id: id } });
  }; });
  st.querySelectorAll('[data-stored-sync-data]').forEach(btn => { btn.onclick = () => {
    btn.disabled = true; btn.textContent = 'Syncing…';
    send({ type: 'plugin', plugin: { action: 'sync_data_dir' } });
  }; });
  st.querySelectorAll('[data-stored-remove-keys]').forEach(btn => { btn.onclick = () => {
    const id = btn.dataset.storedRemoveKeys;
    const s = ((S.config && S.config.plugins && S.config.plugins.stored) || []).find(x => x.id === id);
    if (!s) return;
    const label = pastedKeysLabel(s);
    const pron = s.pasted_keys === 1 ? 'it' : 'them';
    const ask = 'Remove ' + label + ' kept on this machine for ' + id + '? Its key file, profile, and handle grant will be removed, and any setting still pointing at ' + pron + ' will stop working. Pasted keys cannot be recovered here; revoke them at their issuer separately. Unrelated settings and manually configured auth profiles are preserved.';
    if (window.confirm && !window.confirm(ask)) return;
    btn.disabled = true; btn.textContent = 'Removing…';
    send({ type: 'plugin', plugin: { action: 'remove_keys', id: id } });
  }; });
  st.querySelectorAll('[data-stored-read]').forEach(btn => { btn.onclick = () => {
    const spec = btn.dataset.storedRead, i = spec.indexOf(':'), kind = spec.slice(0, i), id = spec.slice(i + 1);
    storedRead = { id: id, kind: kind, rows: [], total: 0, next: 0, error: '', loading: true };
    send({ type: 'plugin_stored', stored: { plugin: id, kind: kind } });
    renderPlugins();
  }; });
  const more = st.querySelector('[data-stored-more]');
  if (more) more.onclick = () => {
    if (!storedRead || !storedRead.next) return;
    storedRead.loading = true;
    send({ type: 'plugin_stored', stored: { plugin: storedRead.id, kind: storedRead.kind, before: storedRead.next } });
    renderPlugins();
  };
  const close = st.querySelector('[data-stored-close]');
  if (close) close.onclick = () => { storedRead = null; renderPlugins(); };
}

let storedRead = null;
export function applyPluginStored(reply) {
  if (!reply || !storedRead || reply.plugin !== storedRead.id || reply.kind !== storedRead.kind) return;
  storedRead.loading = false;
  storedRead.error = reply.error || '';
  if (storedRead.error) return;
  const page = (reply.kind === 'keys' ? reply.keys : reply.memories) || [];
  storedRead.rows = reply.before ? storedRead.rows.concat(page) : page;
  storedRead.total = reply.total || 0;
  storedRead.next = reply.next || 0;
}
function storedInstalled(s) {
  if (s.set_aside) {
    const who = s.prior_publisher ? 'publisher ' + s.prior_publisher : 'an earlier package';
    const base = 'set aside from ' + who + (s.for_plugin ? ' for ' + s.for_plugin : '');
    return s.reason ? base + ' — ' + s.reason : base;
  }
  if (s.installed) return 'installed';
  if (s.pending) return 'installed, ' + (s.pending === 'refused' ? 'refused' : s.pending === 'starting' ? 'starting' : s.pending === 'retiring' ? 'stopping' : s.pending === 'held' ? 'held' : 'preparing');
  return 'not installed; what it stored is still here';
}
function storedReadButtons(s) {
  const id = esc(s.id);
  return (s.memories ? '<button class="btn sm ghost" data-stored-read="memories:' + id + '">Read its memories</button>' : '') +
    (s.keys ? '<button class="btn sm ghost" data-stored-read="keys:' + id + '">Read its keys</button>' : '');
}
function storedReadHTML(s) {
  const r = storedRead;
  if (!r || r.id !== s.id) return '';
  const what = r.kind === 'keys' ? 'keys' : 'memories';
  const when = t => (t ? esc(String(t).replace('T', ' ').replace('Z', ' UTC')) : 'at a time that was not recorded');
  const rows = r.rows.map(x => {
    const about = r.kind === 'keys'
      ? '<b>' + esc(x.key) + '</b> · ' + (x.deletion_marker ? 'a running activation\'s mark that it deleted this key for itself; no value' : 'last written ' + when(x.stored_at)) + (x.temporary ? ' · temporary, ends with its activation' : '')
      : 'stored ' + when(x.stored_at) + ' · ' + (x.replaced_by ? 'replaced ' + when(x.replaced_at) + ' by ' + esc(x.replaced_by) : 'current') + (x.temporary ? ' · temporary, ends with its activation' : '') + ' · ' + esc(x.id);
    const body = r.kind === 'keys' ? (x.deletion_marker ? '' : x.value) : x.text;
    return '<div class="record-detail" data-stored-item><div class="store-hint">' + about + '</div>' + (r.kind === 'keys' && x.deletion_marker ? '' : '<pre>' + esc(body) + '</pre>') + '</div>';
  }).join('');
  const count = r.error ? '' : r.loading && !r.rows.length ? 'reading…'
    : 'showing ' + r.rows.length + ' of ' + r.total + ', newest first' + (r.next ? '' : (r.rows.length < r.total ? '; the rest changed while this was read: read again' : '; that is all of them'));
  return '<div class="store-detail" data-stored-reader="' + esc(r.kind) + '"><div class="dim-note">The ' + what + ' ' + esc(s.id) + ' stored, each whole. ' + count + '</div>' +
    (r.error ? '<div class="prep-err" data-stored-read-error>' + esc(r.error) + '</div>' : '') + rows +
    '<div class="savebar">' + (r.next ? '<button class="btn sm" data-stored-more' + (r.loading ? ' disabled' : '') + '>' + (r.loading ? 'Reading…' : 'Next ' + what) + '</button> ' : '') +
    '<button class="btn sm ghost" data-stored-close>Close</button></div></div>';
}
