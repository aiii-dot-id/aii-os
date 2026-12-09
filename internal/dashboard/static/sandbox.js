
import { S } from './state.js';
import { $, esc, fill, h } from './util.js';
import { markClean, morphHTML } from './dom.js';
import { send } from './ws.js';
import { pendingSlot } from './pending.js';
import { sheet } from './shell/sheet.js';
import W from './strings/settings-permissions.js';
import C from './strings/components.js';

const pending = pendingSlot();
let addDraft = '';
let notice = '';
let warning = false;
let warningOpened = false;
let switchRefused = false;
const render = () => { if (S.renderSandbox) S.renderSandbox(); };
function changeRoot(type, root, added = null) {
  if (pending.waiting()) return;
  switchRefused = false;
  const requestID = send({ type, root });
  notice = pending.arm({ added }, requestID) ? 'Waiting for the runtime to confirm…' : 'Not connected — roots were not changed.';
  syncWarning();
  render();
}
function switchSandbox(off) {
  if (pending.waiting()) return;
  warning = false; switchRefused = false;
  const requestID = send({ type: 'sandbox_switch', sandbox_off: off });
  notice = pending.arm({ off }, requestID) ? 'Waiting for the runtime to confirm…' : 'Not connected. The sandbox was not changed.';
  syncWarning();
  render();
}
export function acceptSandbox(requestID, said) {
  const asked = pending.claim(requestID);
  if (!asked) { syncWarning(); return false; }
  if (asked.notes) { notesSaid = said || ''; syncWarning(); return true; }
  if ('off' in asked) {
    notice = S.sandbox && S.sandbox.off ? 'The sandbox is off.' : 'The sandbox is on.';
    syncWarning();
    return true;
  }
  if (asked.added !== null && addDraft === asked.added) {
    addDraft = '';
    const el = $('sbx-add');
    if (el) { el.value = ''; markClean(el); }
  }
  notice = S.sandbox && S.sandbox.held_why === 'SAFE' ? 'Sandbox roots saved. The change applies at the next start that passes.' : 'Sandbox roots saved.';
  syncWarning();
  return true;
}
export function rejectSandbox(requestID, text) {
  const asked = pending.claim(requestID);
  if (!asked) return false;
  if (asked.notes) { notesSaid = text; render(); return true; }
  notice = text;
  switchRefused = 'off' in asked;
  if (switchRefused) send({ type: 'query', query: 'sandbox' });
  syncWarning();
  render(); return true;
}
export function sandboxConnectionLost() {
  const asked = pending.drop();
  if (!asked) return;
  if (asked.notes) { notesSaid = NOTES_LOST; render(); return; }
  notice = 'off' in asked
    ? 'Connection lost. It is not known whether the sandbox was changed. The box shows what the runtime last confirmed and is read again on reconnecting; nothing is retried.'
    : 'Connection lost — completion is unknown. Review the current roots before trying again; nothing is automatically retried.';
  syncWarning();
  render();
}

const nameOf = () => (S.stats && S.stats.name) || '';
const named = (withName, unnamed) => { const n = nameOf(); return n ? fill(withName, { name: n }) : unnamed; };
const WARNING =
  '<b>Turn the sandbox off?</b>' +
  '<p class="permissions__line">With the sandbox off they are no longer kept to their home and the folders listed here. Their tools, the shell included, can read, change and delete any file this computer\'s account can: your own documents, and the keys and sign-ins other programs have saved.</p>' +
  '<p class="permissions__line">Nothing is held back from their own file and shell tools: their own record, keys and database, your saved API keys, other identities\' records and keys on this account, this program\'s own files, and what other programs on this account have open. For those tools, this account\'s permissions are the only limit. ' +
  'Turn it off only for work that needs it, and only for an identity you trust with this account.</p>';
const WARNING_END =
  '<p class="permissions__line">A plugin you granted files still reaches only their home and the folders listed here.</p>' +
  '<p class="permissions__line">It stays off until you untick this box, through restarts too. SAFE turns it back on, whatever this box says.</p>';
const OFF_LINES = () => [W.sandboxOffReachLine, W.sandboxOffNoWallLine, W.sandboxOffKeptLine];
const HOME_OFF_LINES = () => [W.accountHomeOffLine];
const HOME_COVERED_LINES = (scope) => {
  if (scope === 'linux') return [W.accountHomeCoveredLine1, W.accountHomeCoveredLinuxLine2];
  if (scope === 'darwin') return [W.accountHomeCoveredMacLine];
  if (scope === 'windows') return [W.accountHomeCoveredWindowsLine];
  return [W.accountHomeCoveredLine1, W.accountHomeCoveredNeutralLine2];
};
const HOME_UNKNOWN_LINES = () => [W.accountHomeUnknownLine];
const RULES_ON = () => [
  W.rulesAddFolderHint,
  W.rulesWallOnHint,
  W.rulesShellScopeHint,
  W.rulesNativePluginsLine,
  W.rulesNativePluginsWinLine,
  W.rulesNativePluginsWinQualLine,
];
const RULES_OFF = () => [
  W.rulesOffFoldersHint,
  W.rulesOffShellHint,
  W.rulesNativePluginsLine,
  W.rulesNativePluginsWinLine,
  W.rulesNativePluginsWinQualLine,
];
const linesHTML = (lines, cls) => lines.map(line => '<p class="' + cls + '">' + esc(line) + '</p>').join('');
const ROOTS_IDLE = 'Not limiting them while the sandbox is off. A plugin you granted files still reaches only their home and these folders.';

let notesSaid = '';
const NOTES_HEADING = 'OTHER AI AGENTS\u2019 NOTES';
const NOTES_BUTTON = 'Copy notes';
const NOTES_COPYING = 'Copying\u2026';
const NOTES_NOT_CONNECTED = 'Not connected. Nothing was copied.';
const NOTES_LOST = 'Connection lost. It is not known whether the notes were copied; this card reads the home again on reconnecting. Nothing is retried.';
const NOTES_COPIED = (folder) => 'A folder stands in their home: ' + folder + '. It is theirs to change; to copy again, delete it first.';
const NOTES_TIP = 'Copies the notes other AI agents keep on this machine into a folder in their home as files they can read with the tools they have; nothing in this release learns from them.';
const NOTES_ASK = 'Copy the notes other AI agents keep on this machine into a folder in their home as files they can read with the tools they have (nothing in this release learns from them): by default Claude Code\u2019s, the Claude desktop app\u2019s and Codex\u2019s, or those of the stores set in genesis.agent_memory in config.json. Only notes of the kinds the copy takes are copied, by default .md and .txt: never credentials, sessions or databases, and a note that holds what looks like a key or a token is left where it is. They read them as another agent\u2019s notes, not as their own memories, and a note they read goes to their model\u2019s provider like anything else they read. It is copied once and does not follow the originals.';
function copyNotes() {
  if (pending.waiting()) return;
  notesSaid = '';
  const requestID = send({ type: 'agent_notes_copy' });
  notesSaid = pending.arm({ notes: true }, requestID) ? NOTES_COPYING : NOTES_NOT_CONNECTED;
  syncWarning();
  render();
}
function notesCardHTML() {
  const n = S.sandbox.agent_notes;
  if (!n) return '';
  let html = '<section class="permissions__part" data-agent-notes aria-labelledby="notes-h" aria-describedby="notes-hint">' +
    '<h3 id="notes-h" class="permissions__h3">' + esc(W.otherNotes) + '</h3>';
  if (n.copied) {
    html += '<p id="notes-hint" class="permissions__line" data-agent-notes-copied>' + NOTES_COPIED('<span class="permissions__code">' + esc(n.folder || '') + '</span>') + '</p>';
  } else {
    html += '<p id="notes-hint" class="permissions__line">' + NOTES_ASK + '</p>' +
      '<div class="permissions__buttons"><button class="c-button" id="notes-copy"' + (pending.waiting() ? ' disabled' : '') + '>' + esc(W.otherNotesCopy) + '</button></div>';
  }
  return html + '<p class="permissions__said" data-announce data-agent-notes-said>' + esc(notesSaid) + '</p></section>';
}

const HELD_FIRM = ['SAFE', 'ACCESS_TOKEN_OFF'];

const warningInnerHTML = () =>
  '<div data-announce>' + WARNING + WARNING_END + '</div>' +
  '<div class="permissions__buttons"><button class="c-button c-button--danger" id="sbx-off-allow">Allow</button>' +
  '<button class="c-button c-button--quiet" id="sbx-off-cancel">Cancel</button></div>';
const warningHTML = () =>
  '<div class="config-result permissions__warning" data-sandbox-warning>' + warningInnerHTML() + '</div>';

function syncWarning(st) {
  const box = $('sbx-off');
  const off = !!(S.sandbox && S.sandbox.off);
  const firm = !off && HELD_FIRM.includes(S.sandbox?.held_why);
  if (off || firm) warning = false;
  if (box) {
    box.checked = off;
    box.disabled = pending.waiting() || warning || firm;
  }
  const host = (st && st.querySelector && st.querySelector('[data-folders]')) || (box && box.closest('[data-folders]')) || st;
  if (!host) return;
  const existing = host.querySelector('[data-sandbox-warning]');
  if (warning) {
    if (!existing && box && box.closest('label')) {
      const w = h('div', { class: 'config-result permissions__warning', 'data-sandbox-warning': '' });
      morphHTML(w, warningInnerHTML());
      box.closest('label').after(w);
    }
    const allow = $('sbx-off-allow'), cancel = $('sbx-off-cancel');
    if (allow) allow.onclick = () => switchSandbox(true);
    if (cancel) cancel.onclick = () => {
      warning = false;
      syncWarning(st);
      render();
      $('sbx-off')?.focus();
    };
    if (warningOpened && cancel) { cancel.focus(); warningOpened = false; }
  } else if (existing) {
    existing.remove();
  }
}

export function sandboxCardHTML() {
  if ($('sbx-add')) addDraft = $('sbx-add').value;
  if (!S.sandbox) return '';
  sheet('views/settings/permissions.css').catch(() => {});
  const off = !!S.sandbox.off;
  const firm = !off && HELD_FIRM.includes(S.sandbox.held_why);
  const safe = !off && S.sandbox.held_why === 'SAFE';
  const idle = off || safe;
  if (off || firm) warning = false;
  const waiting = pending.waiting() ? ' disabled' : '';
  let html = '<section class="permissions__part" data-folders aria-labelledby="sbx-h" aria-describedby="' + (off ? 'sbx-offline' : safe ? 'sbx-held' : 'sbx-hint') + '">' +
    '<h3 id="sbx-h" class="permissions__h3">' + esc(named(W.folders, W.foldersUnnamed)) + '</h3>' +
    (idle ? '' : '<p id="sbx-hint" class="permissions__hint">' + esc(named(W.foldersHint, W.foldersHintUnnamed)) + '</p>') +
    '<ul class="permissions__rows"><li class="permissions__row"><span class="permissions__words"><span>' + esc(W.home) + '<span class="permissions__soft"> · ' + esc(W.always) + '</span></span>' +
    '<span class="permissions__code">' + esc(S.sandbox.root) + '</span></span></li>' +
    (S.sandbox.extra_roots || []).map(r =>
      '<li class="permissions__row' + (idle ? ' permissions__row--idle' : '') + '" data-key="sbx-root-' + esc(r) + '">' + rootWords(r) +
      '<button class="permissions__act" data-key="sbx-rm-' + esc(r) + '" data-rmroot="' + esc(r) + '"' + waiting + '>' + esc(C.remove) + '</button></li>').join('') + '</ul>';
  if (off) html += '<p class="permissions__hint" data-roots-idle>' + ROOTS_IDLE + '</p>';
  if (off && S.sandbox.account_home_reach === 'covered') {
    html += '<div class="config-result bad" data-sandbox-home-writable="covered">' + linesHTML(HOME_OFF_LINES(), 'permissions__line') + '</div>';
  } else if (S.sandbox.account_home_reach === 'covered') {
    html += '<div class="config-result bad" data-sandbox-home-writable="covered">' + linesHTML(HOME_COVERED_LINES(S.sandbox.account_home_scope), 'permissions__line') + '</div>';
  } else if (S.sandbox.account_home_reach === 'unknown') {
    html += '<div class="config-result" data-sandbox-home-writable="unknown">' + linesHTML(HOME_UNKNOWN_LINES(), 'permissions__line') + '</div>';
  }
  html += '<div class="permissions__add"><label for="sbx-add">' + esc(W.addFolder) + '</label><p class="permissions__hint">' + esc(W.addFolderHint) + '</p>' +
    loginPromiseHTML(safe) +
    '<div class="permissions__inline"><input type="text" id="sbx-add" value="' + esc(addDraft) + '" placeholder="/work/some/project"><button class="c-button" id="sbx-grant"' + waiting + '>' + esc(C.add) + '</button></div></div>';
  if (!off && S.sandbox.held_why) html += '<div class="config-result bad" id="sbx-held" data-sandbox-held>' + esc(S.sandbox.held) + '</div>';
  if (S.sandbox.labelled) html += '<p class="permissions__hint" data-sandbox-labelled>' + esc(S.sandbox.labelled) + '</p>';
  html += '<label class="permissions__switch permissions__switch--row"><span class="permissions__words"><span>' + esc(W.sandboxOff) + '</span><span class="permissions__hint">' + esc(W.limitOffHint) + '</span></span>' +
    '<input type="checkbox" role="switch" class="permissions__sw" id="sbx-off" data-authoritative' + (off ? ' checked' : '') + (pending.waiting() || warning || firm ? ' disabled' : '') + '></label>';
  if (warning) html += warningHTML();
  if (off) html += '<div class="config-result bad" id="sbx-offline" data-sandbox-off>' + linesHTML(OFF_LINES(), 'permissions__line') + '</div>';
  html += '<p class="permissions__said" data-announce>' + esc(notice + (switchRefused ? (off ? ' The sandbox is off.' : ' The sandbox is still on.') : '')) + '</p>' +
    (safe ? '' : '<div class="permissions__rules" data-sandbox-rules>' + linesHTML(off ? RULES_OFF() : RULES_ON(), 'permissions__hint') + '</div>') +
    '</section>';
  return html + notesCardHTML();
}

function loginPromiseHTML(safe) {
  const p = S.sandbox.login_promise || '';
  if (p === 'none') return '';
  const now = p === 'off' ? W.loginPromiseOff : p === 'root' ? W.loginPromiseRoot : '';
  const words = safe ? [W.addFolderLogin, W.addFolderLoginLimits] : [W.addFolderLogin, W.addFolderReach, W.addFolderLoginLimits];
  return '<p class="permissions__hint" data-login-places>' + esc(words.join(' ')) +
    (now ? ' <strong data-login-promise-now>' + esc(now) + '</strong>' : '') + '</p>';
}

function rootWords(r) {
  const why = (S.sandbox.held_roots || {})[r];
  if (!why) return '<span class="permissions__code">' + esc(r) + '</span>';
  return '<span class="permissions__words"><span class="permissions__code">' + esc(r) + '</span>' +
    '<span class="permissions__hint" data-root-held>' + esc(W.rootHeld.replace('{why}', why)) + '</span></span>';
}

export function wireSandboxCard(st) {
  const notes = $('notes-copy');
  if (notes) notes.onclick = copyNotes;
  const addEl = $('sbx-add');
  if (addEl) addEl.oninput = () => { addDraft = addEl.value; };
  const grantBtn = $('sbx-grant');
  if (grantBtn) grantBtn.onclick = () => {
    const v = ($('sbx-add').value || '').trim();
    if (!v) return;
    addDraft = $('sbx-add').value;
    changeRoot('sandbox_add', v, $('sbx-add').value);
  };
  st.querySelectorAll('[data-rmroot]').forEach(btn => {
    btn.onclick = () => changeRoot('sandbox_remove', btn.dataset.rmroot);
  });
  const box = $('sbx-off');
  if (box) box.onchange = () => {
    box.checked = !!(S.sandbox && S.sandbox.off);
    if (!S.sandbox) return;
    if (S.sandbox.off) { switchSandbox(false); return; }
    warning = true; warningOpened = true; switchRefused = false; notice = '';
    syncWarning(st);
    render();
  };
  const allow = $('sbx-off-allow'), cancel = $('sbx-off-cancel');
  if (allow) allow.onclick = () => switchSandbox(true);
  if (cancel) cancel.onclick = () => { warning = false; syncWarning(st); render(); $('sbx-off')?.focus(); };
  if (warningOpened && cancel) cancel.focus();
  warningOpened = false;
}
