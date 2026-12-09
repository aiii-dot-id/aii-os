
import { dashboardHTML, dashboardWarnHTML, wirePublicName } from './settings/access.js';
import { NEW_PROVIDER, SPEND_WORDS, chooseEffort, effortAnswered, effortForgotten, forgetSpeechLists, providersHTML, readySpeechService, setAboutOpen, setMoreOpen, setSpendByDayOpen, spendAsked, spendInSpan, spendSectionHTML, submittedEditor, substrateHTML, syncEffort } from './settings/model.js';
import { setRenderSettings, wireProviderSignIn } from './settings/parts.js';
import { contactLine, peopleHTML, wireContacts } from './settings/people.js';
import { HEARD_FIELDS, alike, asking, captureEdits, configFeedbackHTML, controlName, editorFields, fieldKey, finishEditor, focusOf, prov, provBroken, restoreEditors, saveSettings, sendConfigChanges, setConfigResult, speechAdd, wireLimits } from './settings/save.js';
import { modelSays, providerForField } from './settings/modelwords.js';
import { asked, config, draft, edits } from './settings/state.js';
import { BY_ID, heardShown, retentionSaid, speechHTML, wireSpeech } from './settings/voice.js';
import { renderKeeping } from './settings/keep.js';
import { localConnectionLost } from './settings/local.js';
import { holdReloadWhile } from '../overlay.js';
import { spokenAudio } from '../say.js';
import { wireScriptsCard } from '../scripts.js';
import { route } from '../shell/router.js';
import { S } from '../state.js';
import WAPP from '../strings/settings-app.js';
import WVOICE from '../strings/settings-voice.js';
import WBK from '../strings/settings-backups.js';
import WACCESS from '../strings/settings-access.js';
import WPEOPLE from '../strings/settings-people.js';
import { $, esc, fill } from '../util.js';
import WSHELL from '../strings/shell.js';
import WMODEL from '../strings/settings-model.js';
import { query, send } from '../ws.js';
import { backupsHTML, forgetBackupsSecrets, requestBackups, wireBackups } from './backups.js';
import { noticeRouteState, wireNoticeRoute } from './expert.js';
import { mailRepairDisconnected, openUnsent, requestHeldMail, wireMailRepair } from './mail-repair.js';
import { messagesDisconnected, requestMessages, wireMessages } from './messages.js';
import { providerModels } from './model-picker.js';
import { keyDrafts, keyTyping, wireSettingControls } from './plugin-setting.js';
import { appHTML, wireApp } from './settings/app.js';
import { renderPhone } from './settings/phone.js';
export { acceptAccessCode, rejectAccessCode, wirePublicName } from './settings/access.js';
export { renderPhone } from './settings/phone.js';
// More options' thinking level: its effort_set answer is read by the socket.
export { effortAnswered } from './settings/model.js';
export { localPart } from './settings/local.js';
export { limitRowsHTML, wireProviderSignIn } from './settings/parts.js';
export { acceptSettingsConfig, captureForm, configBusy, configFeedbackHTML, configSaidHTML, configWaitingFor, forgetForm, modelSaidHTML, rejectSettingsConfig, restoreForm, saveConfigSection, savebarHTML, savedText, sendConfigChanges, speechDraftSaved } from './settings/save.js';
export { acceptSpeechLists, heardHistoryReadback, rejectSpeechLists, speakersReadback } from './settings/voice.js';
// Each section: id, label (Search lists it by this) and body html (from
// the configuration). A page is reached by its address and the Settings
// list, not by a row of buttons (2b). The folders and the tools are drawn
// on Plugins and permissions (views/plugins.js), and their old addresses
// go there (registry.js).
export const SECTIONS = [
  ['substrate', 'Substrate', c => substrateHTML(c)],
  // Spend follows the providers, in the board's order.
  ['providers', 'Providers', () => providersHTML() + spendHTML()],
  ['speech', WVOICE.title, c => speechHTML(c)],
  ['dashboard', WACCESS.title, c => dashboardHTML(c)],
  ['backups', WBK.title, () => backupsHTML()],
  ['messages', WPEOPLE.title, c => { drawnRoute = noticeRouteState(); return peopleHTML(c); }],
  ['updates', WAPP.title, c => appHTML(c)]];
const MOVED_TO_TECHNICAL = { witness: 'verification', prompt: 'limits', agency: 'helpers', identity: 'reflection', logs: 'logs', storage: 'storage', limits: 'limits' };
export let sec = 'substrate';
export let provOpen = null;
export let provResult = null;
// The speech engines' choices are the third kind (draft, below): their
// selectors are not tracked edits, and a reload erased an unsaved choice.
holdReloadWhile(() => edits.size > 0 || keyDrafts.size > 0 || draft.stt !== null || draft.tts !== null);
function showDraftNotice(root) {
  const note = root.querySelector('[data-settings-draft]');
  if (note) note.hidden = !editorFields(root).some(el => edits.has(fieldKey(el)));
}

// spendSpan: 'month' (the default) or a number of days.
let spendSpan = 'month';
// spendAsking: the spend was asked for and not yet answered, so a redraw
// does not ask again (a lost connection forgets it: ask again).
let spendAsking = false;
// spendMine: the request this page's spend went out as. S.spend is shared
// with Status (its own 32 days, views/settings/status.js) and an answer to
// a span since changed can arrive late, so an answer that names another
// request than this page's own is not drawn here. A send that returned no
// id, or an answer that names none, checks nothing.
let spendMine = '';
const spendNotMine = () => !!(spendMine && S.spendRequest && S.spendRequest !== spendMine);
function spendHTML() {
  const pick = '<label class="f" for="spend-days">' + SPEND_WORDS.days + '</label><select id="spend-days">' +
    SPEND_WORDS.choices.map(([n, label]) => '<option value="' + n + '"' + (n === spendSpan ? ' selected' : '') + '>' + esc(label) + '</option>').join('') + '</select>';
  if (!S.spend || spendNotMine()) {
    // Asked only where the page is shown: a redraw behind another view, or
    // on a lost connection, asks nothing.
    if (!spendAsking && S.view === 'settings') { spendAsking = true; spendMine = query('spend', { days: spendAsked(spendSpan) }) || ''; }
    return spendSectionHTML(null, pick, spendSpan);
  }
  spendAsking = false;
  return spendSectionHTML(spendInSpan(S.spend, spendSpan), pick, spendSpan);
}
function wireSpend(root) {
  const el = root.querySelector('#spend-days');
  if (el) el.onchange = () => { spendSpan = el.value === 'month' ? 'month' : Number(el.value) || 1; S.spend = null; spendAsking = false; renderSettings(); };
  const byDay = root.querySelector('[data-spend-byday]');
  if (byDay) byDay.ontoggle = () => setSpendByDayOpen(byDay.open);
}

function syncUnsetHint(el) {
  if (String(el.value || '').trim()) el.removeAttribute('title');
  else el.title = el.dataset.unsetHint;
}
function wireUnsetHints(root) {
  root.querySelectorAll('[data-unset-hint]').forEach(syncUnsetHint);
}

// pickedValue is what a picker's field sends: the id typed by hand when the
// operator is typing one, and what they chose otherwise.
export function pickedValue(id) {
  const typed = $(id + '-typed'), pick = $(id);
  if (typed && !typed.hidden) return typed.value.trim();
  const chosen = pick ? pick.value : '';
  return chosen === BY_ID ? '' : chosen;
}

// wirePicker lets the last option open a plain text box, so a voice minted
// a minute ago is reachable before any list has heard of it.
export function wirePicker(root, id) {
  const pick = root.querySelector('#' + id), typed = root.querySelector('#' + id + '-typed');
  if (!pick || !typed) return;
  typed.hidden = pick.value !== BY_ID;
  pick.onchange = () => {
    if (pick.value !== BY_ID) { typed.hidden = true; return; }
    typed.hidden = false;
    typed.focus();
  };
}

// playSample lets the operator HEAR the voice they are picking, before
// they decide to keep it: the service is asked with exactly what is on the
// card — engine, model, voice, and a key that may only have been typed.
// A refusal stands beside the button in the service's own words; nothing
// falls back to the browser's voice, which would answer a question about
// this service with a different one.
export function playSample(button, provider) {
  const state = $('sp-sample-state');
  const said = m => { if (state) state.textContent = m; };
  const words = button.textContent;
  const held = document.activeElement === button;
  disableOwing(button);
  button.textContent = 'Playing…';
  said('');
  // This button is enabled again where it stands, with no rebuild to give
  // focus back: if it had focus at the press and focus is still on the
  // page when the sample is done, it has it again.
  const done = () => {
    button.disabled = false; button.textContent = words;
    if (!held) return;
    // The debt recorded at the press is settled here, whichever way: it
    // must not be paid later, by a rebuild, to a button that is enabled.
    if (focusOwed && focusOwed.name === controlName(button)) focusOwed = null;
    if (button.isConnected && document.activeElement === document.body) button.focus({ preventScroll: true });
  };
  spokenAudio({
    sample: true,
    provider: provider,
    model: pickedValue('sp-model-tts'),
    voice: pickedValue('sp-voice-tts'),
    api_key: $('sp-key-tts') ? $('sp-key-tts').value.trim() : '',
  }).then(() => { said('Playing ' + provider + '.'); done(); }, err => { said((err && err.message) || String(err)); done(); });
}

// heardReadSentence says what the identity can read and that the operator
// reads the same, with the retention in force (speech.heard_history).
export function heardReadSentence(h) {
  const secs = (h && h.retention_seconds) || HEARD_FIELDS[1][5];
  return '{name} can read what was heard in the last ' + retentionSaid(secs) + ', withheld words included, when they ask to. You can read the same here.';
}

export function heardListHTML() {
  if (!heardShown) return '';
  if (heardShown.why) return '<div class="muted" data-heard-refused>' + esc(fill(WVOICE.whatHeardUnavailable, { reason: heardShown.why })) + '</div>';
  return heardShown.rows.map(heardRowHTML).join('') +
    (heardShown.none ? '<div class="muted" data-heard-none>' + esc(heardShown.none) + '</div>' : '') +
    (heardShown.next ? '<button type="button" class="btn ghost" id="sp-heard-older" style="margin-top:8px">' + esc(WVOICE.whatHeardOlder) + '</button>' : '');
}

// heardRowHTML is one heard final as the identity's own read returns it:
// when, whether it was delivered or withheld and why, who the engine says
// spoke, where, and the words. The words element holds the words alone; the
// host's note that they were cut is its own line.
function heardRowHTML(r) {
  const held = r.delivery === 'withheld';
  const was = r.initial_attribution && r.initial_attribution !== r.attribution ? ' (at first: ' + r.initial_attribution + ')' : '';
  const where = 'session ' + (r.session || '') + ', final ' + (r.final == null ? '' : r.final) + (r.track ? ', track ' + r.track : '') +
    (r.speaker_uuid ? ', speaker ' + r.speaker_uuid : '');
  return '<div class="heard-row" data-heard-seq="' + esc(String(r.seq)) + '" style="margin-top:8px">' +
    '<div class="muted" style="font-size:12px">' + esc(r.observed_at || '') + ' · ' + esc(r.delivery || '') +
    (r.delivery_reason ? ' (' + esc(r.delivery_reason) + ')' : '') + ' · ' + esc((r.attribution || '') + was) + ' · ' + esc(where) + '</div>' +
    '<div data-heard-text' + (held ? ' data-heard-withheld' : '') + ' style="white-space:pre-wrap">' + esc(r.text || '') + '</div>' +
    (r.text_truncated ? '<div class="muted" data-heard-cut style="font-size:12px">[cut at the host\'s limit for one final]</div>' : '') + '</div>';
}

export function limitSection(key) {
  const set = ((S.config && S.config.cognition && S.config.cognition.settings) || []).find(s => s.key === key);
  return !set || !set.card ? 'cognition' : set.card === 'substrate' ? 'llm' : set.card;
}
S.renderPublicName = (p) => {
  if (S.config) S.config.public_name = p;
  if ((S.view === 'settings' && shown('dashboard')) || S.view === 'phone') renderSettings();
  if (p && p.status === 'claiming' && !S.publicNamePoll) {
    S.publicNamePoll = setTimeout(() => { S.publicNamePoll = null; send({ type: 'public_name_state' }); }, 3000);
  }
};
// The way into a section from elsewhere on the page: the microphone opens
// Speech with its service field focused.
S.openSettings = (section, focusID) => {
  answered = location.hash; // this move is newer than any address still to be answered
  enter(section);
  // To the section's own address (#/settings/<section>): the Settings link
  // opens Status, so pressing it would land there instead.
  const nav = document.querySelector('.nav-item[data-view="settings"]');
  if (S.view !== 'settings' && S.go) S.go('settings');
  else if (nav && S.view !== 'settings') nav.click();
  else S.requestSettingsSection();
  renderSettings();
  const el = focusID ? $(focusID) : null;
  if (el) el.focus();
};
S.renderUpdate = () => { if (S.view === 'settings' && shown('updates')) renderSettings(); };
S.renderBackups = () => { if (S.view === 'settings' && shown('backups')) renderSettings(); };
// The notice route's switch stands on the Messages card (drawnRoute is
// what it said when that section was last drawn). It is drawn again when
// what it says has changed: a save, the host's answer, a refusal, a
// status that moves the route or its lines.
let drawnRoute = null;
S.renderNoticeRoute = () => { if (S.view === 'settings' && shown('messages') && drawnRoute !== noticeRouteState()) renderSettings(); };
S.renderMailRepair = () => { if (S.view === 'settings' && shown('messages')) renderSettings(); };
S.renderMessages = () => { if (S.view === 'settings' && shown('messages')) renderSettings(); };
// The Identity page's link, and anything else that means "take me there".
export function openBackups() { sec = 'backups'; }
// THE SETTINGS LIST'S GROUPS (spec 3, the board SettingsList): the sections
// each draws, in order. A group's address is its name, and a section after
// its first adds its own (#/settings/model/providers). The Technical forms
// land on their panels.
const GROUPS = { model: ['substrate', 'providers'], voice: ['speech'], people: ['messages'], access: ['dashboard'], backups: ['backups'], app: ['updates'] };
const groupOf = id => Object.keys(GROUPS).find(g => GROUPS[g].includes(id));
// A page shows its group whole, or a Technical form alone. It is named
// by its first section, so a draft keeps its key while the address moves
// within the page.
const pageOf = id => (GROUPS[groupOf(id)] || [id])[0];
const shown = id => (GROUPS[groupOf(sec)] || [sec]).includes(id);
// A page says where you are by its group's name, as the Settings list
// names it (the list is not drawn at a phone's width), unless its own
// sections open with their page's title (Access, App, People).
function pageNameHTML(body) {
  const name = WSHELL[S.settingsGroup()];
  return !name || /<h2[\s>]/.test(body) ? '' : '<h2 class="settings-access__title" data-settings-page-name>' + esc(name) + '</h2>';
}
// Opening a section closes any provider left open; arriving at Model's
// page from another asks its spend afresh.
function enter(id) {
  if (pageOf(id) === 'substrate' && pageOf(sec) !== 'substrate') { S.spend = null; spendAsking = false; }
  sec = id; provOpen = null;
}
// The address this page last answered. Moved since, its hashchange is still to
// come, and a render landing first must leave it for that (addressSection).
let answered = null;
// The section named by the address: a group (#/settings/voice), a section
// of one (#/settings/model/providers), a section by its old name
// (#/settings/speech), which then shows its new address, or All settings'
// (#/settings/all), now Model. True when it moved, or when only the
// address must (an old name for the section shown); a name that is none
// of these changes nothing.
S.settingsSection = name => {
  answered = location.hash;
  // Technical's forms are its panels now: their old addresses land there.
  if (MOVED_TO_TECHNICAL[name]) { location.replace('#/settings/technical/' + MOVED_TO_TECHNICAL[name]); return false; }
  // Held mail is the disclosure at the end of People and messages.
  if (name === 'held-mail') { openUnsent(); name = 'messages'; }
  const [g, id] = name === 'all' ? ['model'] : name.split('/');
  const want = GROUPS[g] ? (GROUPS[g].includes(id) ? id : GROUPS[g][0]) : name;
  if (!SECTIONS.some(([s]) => s === want)) return false;
  if (sec === want) return '#/settings/' + name !== S.settingsAddress();
  enter(want);
  return true;
};
// The group the list marks: a Technical form's is Technical.
S.settingsGroup = () => groupOf(sec) || 'technical';
// Selection may precede connection. The frame requests the selected section
// on entry and reconnect; restoring an address itself performs no I/O.
S.requestSettingsSection = () => {
  if (!S.connected) return;
  if (shown('backups')) requestBackups();
  if (shown('messages')) { requestMessages(); requestHeldMail(); }
};
S.settingsAddress = () => {
  const g = groupOf(sec);
  return '#/settings/' + (!g ? sec : GROUPS[g][0] === sec ? g : g + '/' + sec);
};
// The address follows the section shown, in place: a reload returns to it,
// and switching sections adds no history entries. Only while the address
// still asks for Settings: a link the operator just followed has already
// moved it (to Plugins and permissions, or another place) before its
// hashchange runs, and a render landing in between must not put Settings'
// own address back over theirs; replaceState fires no hashchange, and the
// move was lost.
function addressSection() {
  if (S.view !== 'settings') return;
  const asked = route(location.hash);
  if (location.hash && !(asked && asked.view === 'settings')) return;
  if (answered !== null && location.hash !== answered) return;
  const want = S.settingsAddress();
  if (location.hash !== want) { try { history.replaceState(null, '', want); answered = location.hash; } catch (err) {} }
  // The list marks the group shown.
  S.renderNavBadges?.();
}
S.openUpdates = () => { answered = location.hash; sec = 'updates'; provOpen = null; renderSettings(); };

function brokenProviderAction(type, position, sha256) {
  const b = (S.brokenProviders || []).find(x => x.position === position && x.sha256 === sha256);
  const label = b && b.name ? b.name : 'entry ' + (position + 1);
  provResult = null;
  const requestID = send({ type, position, entry_sha256: sha256 });
  if (!provBroken.arm({ type, label, sha256 }, requestID)) provResult = { kind: 'bad', text: 'Not connected — ' + label + ' was not changed.' };
  renderSettings();
}
function commitProvider(tag) {
  const base = (tag !== 'new' && S.providers[parseInt(tag, 10)]) || {};
  const editor = submittedEditor('', $('pv-key-' + tag).closest('[data-provider-editor]'));

  const fnum = (id) => {
    const raw = $(id).value.trim();
    if (raw === '') return undefined;
    const n = parseFloat(raw);
    return isNaN(n) ? undefined : n;
  };
  const keepKey = $('pv-keepkey-' + tag);
  const entry = {
    name: $('pv-name-' + tag).value.trim(),
    api_type: $('pv-type-' + tag).value,
    endpoint: $('pv-url-' + tag).value.trim(),
    default_model: $('pv-model-' + tag).value.trim(),
    api_key: $('pv-key-' + tag).value.trim(),
    has_key: !!(keepKey && keepKey.checked),
    api_key_env: base.api_key_env || '',
    credential: $('pv-cred-' + tag).value,
    subscribe_url: base.subscribe_url || '',
    configured_models: $('pv-models-' + tag).value.split(',').map(s => s.trim()).filter(Boolean),
    // Always sent, empty included: the field shows what is stored, so
    // sending it back keeps it and emptying it clears it.
    embeddings_model: $('pv-embed-' + tag).value.trim(),
    context_length: parseInt($('pv-ctx-' + tag).value, 10) || 0,
    max_output_tokens: parseInt($('pv-maxout-' + tag).value, 10) || 0,
    reasoning_effort: $('pv-effort-' + tag).value.trim(),
    thinking_budget: parseInt($('pv-think-' + tag).value, 10) || 0,
    thinking_mode: $('pv-tmode-' + tag).value.trim(),
    thinking_display: $('pv-tdisp-' + tag).value.trim(),
    extra: base.extra,
    cache: {
      mode: $('pv-cache-mode-' + tag)?.value || '',
      ttl: $('pv-cache-ttl-' + tag)?.value || '',
      tail_ttl: $('pv-cache-tail-' + tag)?.value || '',
      key: $('pv-cache-key-' + tag)?.value || '',
      diagnostics: !!$('pv-cache-diag-' + tag)?.checked,
    },
    default: $('pv-def-' + tag).checked,
    // This card edits chat providers; a save here declares the entry chats.
    chat: true,
  };
  const temp = fnum('pv-temp-' + tag);
  if (temp !== undefined) entry.temperature = temp;
  const topp = fnum('pv-topp-' + tag);
  if (topp !== undefined) entry.top_p = topp;
  // The local mark beside the address. Sent only when the box is
  // on the page, so unchecking it clears the mark and nothing else can: a
  // save without the box says nothing, and the server keeps the stored one.
  const localMark = $('pv-local-' + tag);
  if (localMark) entry.local = localMark.checked;

  provResult = null;
  const requestID = send({ type: 'provider_set', entry });
  if (!prov.arm({ name: entry.name, sentKey: entry.api_key !== '', entry: entry, editor }, requestID)) {
    provResult = { kind: 'bad', text: 'Not connected — provider was not sent.' };
  }
  renderSettings();
}

export function acceptProviderSave(requestID) {
  const acted = provBroken.claim(requestID);
  if (acted) {
    const still = (S.brokenProviders || []).some(b => b.sha256 === acted.sha256);
    provResult = still
      ? { kind: 'bad', text: 'Acknowledged, but ' + acted.label + ' is still listed as broken.' }
      : { kind: 'good', text: (acted.type === 'provider_repair' ? 'Repaired — ' : 'Removed — ') + acted.label + '.' };
    return true;
  }
  const added = speechAdd.claim(requestID);
  if (added) {
    const got = S.providers.find(p => p.name === added.name);
    if (got && (!added.sentKey || got.has_key)) {
      if (added.sentKey) forgetSpeechLists(added.name); // its lists are asked again with the key
      if (added.remaining.length) {
        const [next, ...remaining] = added.remaining;
        readySpeechService(added.section, next.provider, next.key, next.baseURL, added.changes, added.editor, remaining, added.echo);
      } else {
        finishEditor(added.editor, true);
        sendConfigChanges(added.section, added.changes, added.editor, added.echo);
      }
    }
    else setConfigResult({ kind: 'bad', section: added.section, text: 'Acknowledged, but ' + added.name + (got ? ' came back with no key stored' : ' is not in the registry that came back') + ' — the settings were not sent.' });
    return true;
  }

  const pending = prov.claim(requestID);
  if (!pending) return false;
  const got = S.providers.find(p => p.name === pending.name);
  const expectedKey = pending.sentKey || pending.entry.has_key;
  if (!got || !!got.has_key !== expectedKey) {
    provResult = { kind: 'bad', text: 'Acknowledged, but ' + pending.name +
      (got ? ' came back with a different stored-key state' : ' is not in the registry that came back') +
      ' — the save did not take.' };
    return true;
  }
  provResult = { kind: 'good', text: 'Saved — ' + pending.name +
    (pending.sentKey ? ', key stored.' : (expectedKey ? '.' : ', no stored key.')) };
  const newer = finishEditor(pending.editor);
  if (!newer && pending.editor && provOpen === pending.editor.owner) provOpen = null;
  if (newer) provResult.text += ' Newer edits remain unsaved.';
  return true;
}

export function rejectProviderSave(message, requestID) {
  const adding = speechAdd.waiting();
  if (speechAdd.claim(requestID)) { setConfigResult({ kind: 'bad', section: adding && adding.section, text: message }); renderSettings(); return true; }
  if (provBroken.claim(requestID)) { provResult = { kind: 'bad', text: message }; renderSettings(); return true; }
  const pending = prov.claim(requestID);
  if (!pending) return false;
  provResult = { kind: 'bad', text: message };
  renderSettings();
  return true;
}

// FOCUS OUTLIVES A REBUILD. Every answer rebuilds this page, and the control
// that had focus went with the old one, leaving focus on the page itself: the
// next key started again from the top. The control is found again by what
// names it (its tag and id, or its tag and data attributes, and which of those
// alike it was) and given focus back with its text selection. A control that
// is disabled until its answer comes cannot hold focus, whether a rebuild or
// its own press disabled it: focus that falls from it to nothing is owed to
// it, and the rebuild that enables it again gives it back, unless focus has
// gone somewhere else meanwhile.
let focusOwed = null;
document.addEventListener('focusout', e => { if (!e.relatedTarget) focusOwed = focusOf($('settings-stack'), e.target); });
// A control this page disables where it stands owes its focus by the page's
// own record, made at the press. An engine may take focus from a disabled
// control and send no focusout for it, and a window that does not have
// focus sends no focus events at all: the listener above then never
// learns of the debt, and the answer's rebuild gave focus back to nothing.
export function disableOwing(el) {
  if (document.activeElement === el) focusOwed = focusOf($('settings-stack'), el);
  el.disabled = true;
}
function focusAfter(st, had) {
  focusOwed = null;
  if (!had || st.contains(document.activeElement)) return;
  const el = alike(st, had.tag, had.name)[had.nth];
  if (!el) return;
  el.focus({ preventScroll: true });
  if (document.activeElement !== el) focusOwed = had;
  else if (had.start !== null) el.setSelectionRange(had.start, had.end, had.direction);
}

export function renderSettings() {
  // While its sheets are on their way nothing is drawn (views.js): what the page
  // then holds is drawn when they are in. Phone and other devices is Settings'
  // too, and drawn on its own page.
  if (S.settingsHeld?.()) return;
  if (S.view === 'phone') return renderPhone();
  const st = $('settings-stack');
  if (st.settingsComposing) { st.settingsRefreshDue = true; return; }
  if (st.dataset.section === 'backups' && !shown('backups')) forgetBackupsSecrets();
  captureEdits(st);
  const expanded = new Set([...st.querySelectorAll('[data-provider-editor] details[open]')]
    .map(el => el.closest('[data-edit-scope]').dataset.editScope));
  const focused = document.activeElement;
  const active = focused && st.contains(focused) && editorFields(st).includes(focused) ? { el: focused, key: fieldKey(focused) } : null;
  const had = focused === document.body ? focusOwed : focusOf(st, focused);
  const typing = keyTyping();
  if (!S.providersLoaded) query('providers');
  const c = S.config;
  let body = '';
  body += '<div class="muted" data-settings-draft hidden>Unsaved edits — not yet the running configuration.</div>';
  body += configFeedbackHTML();
  // The page shows its group whole, each section in its own block.
  SECTIONS.forEach(([id, , draw]) => { if (shown(id)) body += '<div data-section="' + id + '">' + draw(c) + '</div>'; });
  const html = pageNameHTML(body) + body;
  // A rebuild that changes what a status line says is news; opening another
  // page is not (announce.js). A field with a native suggestion list stays
  // where it stands, with its list, so a model being picked is not cancelled
  // by an answer that lands before Enter (keep.js).
  // A control that acts when it changes (data-immediate: the Model page's
  // thinking menu) is kept too while it has focus, so an answer landing while
  // a level is being chosen does not take the menu from under the keyboard.
  // Save does not count it a field, so active never holds it.
  const immediate = focused && st.contains(focused) && focused.hasAttribute('data-immediate') ? focused : null;
  const keep = active && active.el.list ? [active.el, active.el.list] : immediate ? [immediate] : [];
  const twins = renderKeeping(st, html, st.dataset.section !== pageOf(sec), keep);
  st.dataset.section = pageOf(sec);
  restoreEditors(st, active, twins);
  // More options says open through a redraw (model.js draws it from this).
  const more = st.querySelector('[data-more]');
  if (more) more.ontoggle = () => setMoreOpen(more.open);
  const about = st.querySelector('[data-more-about]');
  if (about) about.ontoggle = () => setAboutOpen(about.open);
  const effort = st.querySelector('#model-effort');
  if (effort) effort.onchange = () => chooseEffort(effort, st);
  // A menu kept through the redraw keeps its old value; it shows the level
  // answered (a refused one goes back to the level in force).
  syncEffort(st);
  st.querySelectorAll('[data-provider-editor] details').forEach(el => {
    if (expanded.has(el.closest('[data-edit-scope]').dataset.editScope)) el.open = true;
  });
  st.oninput = st.onchange = e => {
    if (e.target.hasAttribute('data-unset-hint')) syncUnsetHint(e.target);
    captureEdits(st, e.target);
    showDraftNotice(st);
    syncEffort(st);
  };
  // Do not interrupt an IME composition; one redraw after it ends uses the
  // latest host state. No timer, network operation or replayed save is added.
  // By listeners: the engines fire no oncomposition* property.
  if (!st.settingsListening) {
    st.settingsListening = true;
    st.addEventListener('compositionstart', () => { st.settingsComposing = true; });
    st.addEventListener('compositionend', () => {
      st.settingsComposing = false;
      if (st.settingsRefreshDue) {
        st.settingsRefreshDue = false;
        queueMicrotask(() => { if (S.view === 'settings') renderSettings(); });
      }
    });
  }

  st.querySelectorAll('[data-save]').forEach(btn => { btn.onclick = () => { saveSettings(btn.dataset.save); renderSettings(); }; });
  wireLimits(st);
  if (shown('messages')) { wireMessages(st); wireNoticeRoute(st); wireContacts(st); wireMailRepair(st); }
  wirePublicName(st);
  wireScriptsCard(st, () => { if (S.view === 'settings' && shown('dashboard')) renderSettings(); });
  wireUnsetHints(st);
  wireSpeech(st);
  // An engine's settings drawn on the Speech cards are its plugin card's
  // controls, wired the same way; Connect a … account lands on Plugins,
  // where the New profile form is.
  wireSettingControls(st, { send, rerender: renderSettings, typing, connect: () => { if (S.go) S.go('plugins'); } });

  const dHost = $('cfg-dhost'), dTLS = $('cfg-dtls');
  if (dHost && dTLS) {
    const sync = () => {
      const old = $('cfg-dwarn');
      if (old) old.remove();
      const html = dashboardWarnHTML(dHost.value, dTLS.checked);
      if (html) dTLS.closest('label').insertAdjacentHTML('afterend', html);
    };
    dHost.oninput = sync;
    dTLS.onchange = sync;
    sync();
  }
  st.querySelectorAll('[data-open-section]').forEach(a => { a.onclick = e => { e.preventDefault(); S.openSettings(a.dataset.openSection); }; });
  // A provider opens from its row (a pointer, anywhere on it) or from its
  // Manage button (any input); Manage keeps focus across the redraw.
  const toggleProvider = i => {
    const name = S.providers[i].name;
    provOpen = provOpen === name ? null : name;
    renderSettings();
  };
  st.querySelectorAll('[data-prov-row]').forEach(row => {
    row.onclick = (e) => {
      if (e.target.closest('input,button,label')) return;
      toggleProvider(parseInt(row.dataset.provRow, 10));
    };
  });
  st.querySelectorAll('[data-prov-manage]').forEach(btn => { btn.onclick = () => {
    const i = btn.dataset.provManage;
    toggleProvider(parseInt(i, 10));
    document.querySelector('[data-prov-manage="' + i + '"]')?.focus();
  }; });
  st.querySelectorAll('[data-prov-commit]').forEach(btn => { btn.onclick = () => commitProvider(btn.dataset.provCommit); });
  st.querySelectorAll('[data-prov-repair]').forEach(btn => { btn.onclick = () => brokenProviderAction('provider_repair', parseInt(btn.dataset.provRepair, 10), btn.dataset.provSha); });
  st.querySelectorAll('[data-prov-remove-broken]').forEach(btn => { btn.onclick = () => brokenProviderAction('provider_remove_broken', parseInt(btn.dataset.provRemoveBroken, 10), btn.dataset.provSha); });
  st.querySelectorAll('[data-prov-del]').forEach(btn => { btn.onclick = () => { provOpen = null; send({ type: 'provider_delete', provider: btn.dataset.provDel }); }; });
  wireProviderSignIn(st);
  st.querySelectorAll('[data-prov-cancel]').forEach(btn => { btn.onclick = () => {
    const editor = btn.closest('[data-provider-editor]');
    editorFields(editor).forEach(el => edits.delete(fieldKey(el)));
    editor.remove(); // do not recapture discarded or invalid input on redraw
    provOpen = null; renderSettings();
  }; });
  wireApp(st);
  wireSpend(st);
  const openNew = $('pv-open-new');
  if (openNew) openNew.onclick = () => { provOpen = NEW_PROVIDER; renderSettings(); };

  const provEl = $('cfg-provider');
  if (provEl) {
    const syncModel = clear => {
      const p = providerForField(S.providers, provEl.value);
      const model = $('cfg-model'), list = $('cfg-model-list');
      if (!model || !list) return;
      if (clear) model.value = '';
      const hint = p && p.default_model ? 'Default: ' + p.default_model : 'Search or enter a model';
      if (model.placeholder !== hint) model.placeholder = hint;
      // Written only when it changes: options rewritten under an open native
      // suggestion list disturb the model being picked (keep.js).
      const options = providerModels(p).map(m => '<option value="' + esc(m) + '"></option>').join('');
      if (list.innerHTML !== options) list.innerHTML = options;
      // Refresh asks the provider shown, from the moment it is chosen; with
      // none resolved (no entry flagged default and the blank choice) it is
      // not offered and has nothing to ask.
      const refresh = model.parentNode.querySelector('[data-refresh-models]');
      if (refresh) {
        const target = p ? p.name : '';
        if (refresh.dataset.refreshModels !== target) refresh.dataset.refreshModels = target;
        if (refresh.hidden !== !p) refresh.hidden = !p;
        const said = $('cfg-model-refresh-hint');
        if (said && said.hidden !== !p) said.hidden = !p;
        // Its pressed state is the shown provider's own: a question still
        // out for another provider leaves this one free to be asked, and
        // one out for this provider keeps it from being asked twice.
        const asked = !!target && refreshing.has(target);
        if (asked && !refresh.disabled) disableOwing(refresh);
        else if (!asked && refresh.disabled) refresh.disabled = false;
        const words = asked ? 'Asking…' : WMODEL.modelRefresh;
        if (refresh.textContent !== words) refresh.textContent = words;
      }
    };
    provEl.onchange = () => syncModel(true);
    syncModel(false);
  }
  if (shown('backups')) wireBackups(st);
  showDraftNotice(st);
  focusAfter(st, had);
  addressSection();
}
export const cleanContacts = lines => lines.map(c => ({ ...contactLine(c), name: c.name.trim(), channel: c.channel.trim().toLowerCase(), address: c.address.trim() }));
export function settingsConnectionLost() {
  mailRepairDisconnected();
  messagesDisconnected();
  let changed = false;
  // A question asked on the lost connection is never answered: ask again.
  Object.keys(asking).forEach(k => delete asking[k]);
  refreshing.clear();
  effortForgotten();
  spendAsking = false;
  // The local-model part's Look and Add: released, an add settled by the reconnect's providers answer.
  if (localConnectionLost()) changed = true;
  const lostProv = prov.drop();
  if (lostProv) {
    provResult = { kind: 'bad', text: 'Connection lost before provider confirmation — check its current state after reconnect.' };
    changed = true;
  }
  const lostBroken = provBroken.drop();
  if (lostBroken) {
    provResult = { kind: 'bad', text: 'Connection lost before ' + lostBroken.label + ' was confirmed ' + (lostBroken.type === 'provider_repair' ? 'repaired' : 'removed') + ' — check Providers after reconnect.' };
    changed = true;
  }
  if (speechAdd.drop()) {
    setConfigResult({ kind: 'bad', text: 'Connection lost before the speech service was confirmed — check Providers after reconnect.' });
    changed = true;
  }
  const lostConfig = config.drop();
  if (lostConfig) {
    setConfigResult({ kind: 'bad', section: lostConfig.section, text: lostConfig.section === 'llm' ? modelSays('connectionLost') : 'Connection lost before configuration confirmation — keys may already be saved. Check current settings after reconnect; unsent edits are kept.' });
    changed = true;
  }
  if (changed) renderSettings();
  return changed;
}

// refreshing: each provider whose model list Refresh asked for and that has
// not answered, with the request it was asked under. The server answers off
// its read loop, by request id and provider, so the provider
// shown can change before the answer comes.
const refreshing = new Map();
// refreshAnswered takes an answer, a list or a refusal, for the provider it
// names, and only for the question that provider was asked.
export function refreshAnswered(requestID, provider) {
  if (!provider || !requestID || refreshing.get(provider) !== requestID) return false;
  refreshing.delete(provider);
  return true;
}

// settingsSettled takes the socket's answer or refusal to a question Settings
// asked: Refresh's list for a provider, or More options' level. A refusal is
// said, and the page drawn again with that question no longer out. It says
// whether the question was Settings', so the socket looks no further. The
// socket passes toast in: a view importing the page's root makes a cycle.
export function settingsSettled(requestID, provider, refusal, toast) {
  if (!requestID || !(refreshAnswered(requestID, provider) || effortAnswered(requestID))) return false;
  if (refusal !== undefined) { toast(refusal); if (S.view === 'settings' || S.view === 'phone') renderSettings(); }
  return true;
}

document.addEventListener('click', (e) => {
  const btn = e.target && e.target.closest ? e.target.closest('[data-refresh-models]') : null;
  const target = btn && btn.dataset.refreshModels;
  if (!target) return; // no provider resolves: nothing to ask
  if (refreshing.has(target)) return; // already asked, not yet answered
  const id = query('discover', { provider: target });
  if (!id) return; // not connected: nothing was asked, so nothing is awaited
  refreshing.set(target, id);
  disableOwing(btn); btn.textContent = 'Asking…';
});

setRenderSettings(renderSettings);
