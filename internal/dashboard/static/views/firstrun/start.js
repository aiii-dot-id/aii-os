import { startSignIn, signInProgress, credentialInHand, signInUnmetRow, wireSignInCompletion } from '../../signin.js';
import { S } from '../../state.js';
import { $, h, fill } from '../../util.js';
import { morphHTML, patchChildren, morphElement, afterMorph, markClean } from '../../dom.js';
import { renderInto } from '../../announce.js';
import { send, query } from '../../ws.js';
import { renderRestoreDoor } from '../../firstboot-restore.js';
import W from '../../strings/firstrun.js';

let discoverRequestID = '';
let selectedProvider = '';
let userSelected = false;
let connectedSignIn = '';
let askedURL = '';
let verifiedURL = '';
let birthRequest = '', birthProvider = '';
let row = '';
let drawnRows = '';
let modelsOpen = false;
let modelChoice = '', choiceGone = false;
let offeredModels = [], modelProvider = '', modelsPending = false, modelSeq = 0;

function drawScreen() {
  const host = $('firstboot');
  if (!host || $('fb-birth')) return;
  const head = h('div', { class: 'first-run__head' },
    h('h2', { id: 'fb-title', class: 'first-run__title' }, W.title), h('p', { class: 'first-run__pitch' }, W.theyRemember));
  const what = h('section', { class: 'first-run__what', 'aria-labelledby': 'fb-title' },
    h('p', { class: 'first-run__lede' }, W.what),
    h('ul', { class: 'first-run__lines' }, W.lines.map(l => h('li', null, h('strong', null, l.title), h('span', null, l.text)))),
    h('div', { class: 'first-run__restore' },
      h('button', { type: 'button', class: 'first-run__link', id: 'fb-restore-open' }, W.restoreInstead),
      h('div', { id: 'fb-restore-body', hidden: true })));
  const detail = h('div', { class: 'first-run__detail', id: 'fb-detail' },
    h('div', { class: 'first-run__why', id: 'fb-cred-why' }),
    h('div', { class: 'first-run__field', id: 'fb-other-row', hidden: true },
      h('label', { for: 'fb-provider' }, W.whichService), h('select', { id: 'fb-provider' })),
    h('div', { class: 'first-run__field', id: 'fb-url-row', hidden: true },
      h('label', { for: 'fb-url' }, W.serverAddress),
      h('input', { type: 'text', id: 'fb-url', inputmode: 'url', autocomplete: 'off', spellcheck: 'false', placeholder: W.serverHint })),
    h('div', { class: 'first-run__field', id: 'fb-key-row' },
      h('label', { for: 'fb-apikey' }, W.key),
      h('input', { type: 'password', id: 'fb-apikey', autocomplete: 'off', placeholder: W.keyPlaceholder }),
      h('div', { class: 'err', id: 'fb-key-err', 'data-key-refusal': 'fb-apikey', role: 'alert', hidden: true }),
      h('a', { class: 'first-run__sub', id: 'fb-subscribe', target: '_blank', rel: 'noopener', hidden: true })),
    h('div', { class: 'first-run__field', id: 'fb-model-row' },
      h('label', { for: 'fb-model' }, W.model),
      h('div', { class: 'first-run__model', id: 'fb-model-chosen', hidden: true }, h('span', { class: 'first-run__model-name' }),
        h('span', { class: 'first-run__recommended' }, W.recommended),
        h('button', { type: 'button', class: 'first-run__link', id: 'fb-model-more', onclick: () => drawModel(true) }, W.otherModels)),
      h('select', { id: 'fb-model' })),
    h('div', { class: 'first-run__hint', id: 'fb-hint', role: 'status' }));
  const card = h('section', { class: 'first-run__card', 'aria-labelledby': 'fb-model-title' },
    h('h3', { id: 'fb-model-title', class: 'first-run__card-title' }, W.modelCard),
    h('div', { class: 'first-run__result is-bad', id: 'fb-providers-error', 'data-providers-error': '', role: 'alert', hidden: true }),
    h('fieldset', { class: 'first-run__choices', id: 'fb-choices' }, h('legend', { class: 'sr-only' }, W.model)),
    detail,
    h('div', { class: 'first-run__begin' },
      h('h4', null, W.whenBegin),
      h('ol', null, h('li', null, W.step1), h('li', null, W.beginStep3))),
    h('button', { type: 'button', class: 'first-run__go', id: 'fb-birth' }, W.begin),
    h('div', { class: 'first-run__result', id: 'fb-result', role: 'status' }));
  patchChildren(host, h('div', { class: 'first-run' }, head, card, what));
}
drawScreen();

const subscription = p => !!p && (p.credential === 'claude-code' || p.credential === 'codex');
const unsigned = p => subscription(p) && ['no_credential', 'credential_expired', 'auth_required'].includes(p.status);
const chatProviders = () => (S.providers || []).map((p, i) => ({ p, i })).filter(e => e.p.chat !== false);
const findProviderByName = name => (name ? chatProviders().find(e => e.p.name === name) || null : null);
function selectedProviderEntry() {
  const sel = $('fb-provider');
  if (selectedProvider) return findProviderByName(selectedProvider);
  const opt = sel && sel.selectedOptions && sel.selectedOptions[0];
  if (opt && opt.dataset && opt.dataset.provider) return findProviderByName(opt.dataset.provider);
  const idx = sel && sel.value !== '' ? parseInt(sel.value, 10) : NaN;
  return !Number.isNaN(idx) && S.providers && S.providers[idx] && S.providers[idx].chat !== false
    ? { p: S.providers[idx], i: idx } : null;
}
function clearProviderDrafts() {
  for (const id of ['fb-apikey', 'fb-url']) {
    const el = $(id);
    if (el) { el.value = ''; markClean(el); }
  }
  fbKeyRefusal('');
}
function clearRemovedSelection(sel) {
  selectedProvider = '';
  userSelected = true;
  row = '';
  connectedSignIn = '';
  discoverRequestID = '';
  askedURL = verifiedURL = '';
  freshChoice();
  if (sel) sel.value = '';
  clearProviderDrafts();
  setModelOptions([]);
  fbHint('');
  const sub = $('fb-subscribe');
  if (sub) sub.hidden = true;
  beginReady();
}
function syncSelectToProvider(sel, name) {
  if (!sel) return null;
  const found = findProviderByName(name);
  if (!found) { sel.value = ''; return null; }
  const opt = [...sel.options].find(o => o.dataset && o.dataset.provider === found.p.name);
  sel.value = opt ? opt.value : String(found.i);
  return found.p;
}
function rowsFor(providers) {
  const chat = providers.map((p, i) => ({ p, i })).filter(e => e.p.chat !== false);
  const rec = chat.find(e => e.p.preselect);
  const named = n => chat.find(e => e.p.name === n && e !== rec && !subscription(e.p));
  const subID = n => (['rec', 'other', 'OpenAI', 'Anthropic'].includes(n) ? 'subscription:' + n : n);
  const rows = [];
  if (rec) {
    const p = rec.p;
    rows.push({ id: 'rec', index: rec.i, providerName: p.name, recommended: true,
      label: p.local ? fill(W.onThisComputer, { model: p.preselect_model || p.default_model || (p.models || [])[0] || p.name }) : p.name,
      sub: p.local ? W.foundHere : p.preselect_why || '' });
  }
  for (const e of chat) if (e !== rec && subscription(e.p)) rows.push({ id: subID(e.p.name), index: e.i, providerName: e.p.name, label: e.p.name, line: unsigned(e.p) ? e.p.status_reason || '' : '' });
  for (const [n, sub] of [['OpenAI', null], ['Anthropic', W.pasteKey]]) {
    const e = named(n);
    if (e) rows.push({ id: n, index: e.i, providerName: e.p.name, label: n, sub: sub || (e.p.can_sign_in ? W.signInOrKey : W.pasteKey) });
  }
  rows.push({ id: 'other', index: -1, providerName: '', label: W.providerOther, sub: W.giveAddress });
  return rows;
}

function drawChoices() {
  const box = $('fb-choices');
  if (!box) return;
  const detail = $('fb-detail');
  const rows = rowsFor(S.providers || []);
  if (!row && !userSelected && rows[0] && rows[0].recommended) row = 'rec';
  const drawn = JSON.stringify(rows);
  const focused = box.contains(document.activeElement) ? document.activeElement : null;
  const focusedRow = focused && focused.name === 'fb-model-choice' ? focused.value : '';
  if (drawn !== drawnRows || !box.querySelector('[data-row]')) {
    drawnRows = drawn;
    const rowSet = new Set(rows.map(r => r.id));
    if (detail && detail.parentElement !== box.parentElement && !rowSet.has(detail.parentElement?.dataset?.row)) {
      box.after(detail);
    }
    const existing = new Map([...box.querySelectorAll(':scope > [data-row]')].map(d => [d.dataset.row, d]));
    for (const [id, d] of existing) if (!rowSet.has(id)) d.remove();
    const anchorDiv = detail && detail.parentElement && detail.parentElement.parentElement === box ? detail.parentElement : null;
    const ordered = rows.map(r => {
      const label = h('label', { class: 'first-run__choice-label' },
        h('input', { type: 'radio', name: 'fb-model-choice', value: r.id, onchange: () => choose(r), onclick: () => { if (!userSelected && row === r.id) choose(r); } }),
        h('span', { class: 'first-run__choice-words' },
          h('span', { class: 'first-run__choice-name' }, r.label, r.recommended ? h('span', { class: 'first-run__recommended' }, ' ' + W.recommended) : null,
            r.recommended || !r.sub ? null : h('span', { class: 'first-run__choice-how' }, ' · ' + r.sub)),
          r.recommended && r.sub ? h('span', { class: 'first-run__choice-sub' }, r.sub) : null,
          r.line ? h('span', { class: 'first-run__choice-sub' }, r.line) : null));
      let div = existing.get(r.id);
      if (div) {
        const oldLabel = div.querySelector(':scope > label');
        if (oldLabel) morphElement(oldLabel, label);
        else div.prepend(label);
        return div;
      }
      return h('div', { class: 'first-run__choice', 'data-row': r.id }, label);
    });
    const place = (start, end, cur) => {
      for (let i = start; i < end; i++) {
        const node = ordered[i];
        if (cur === node) cur = cur.nextSibling;
        else box.insertBefore(node, cur);
      }
    };
    const afterLegend = box.querySelector(':scope > legend')?.nextSibling || null;
    const anchorIdx = anchorDiv ? ordered.indexOf(anchorDiv) : -1;
    if (anchorIdx >= 0) {
      place(0, anchorIdx, afterLegend);
      place(anchorIdx + 1, ordered.length, anchorDiv.nextSibling);
    } else {
      place(0, ordered.length, afterLegend);
    }
  }
  let on = null;
  for (const div of box.querySelectorAll('[data-row]')) {
    const mine = div.dataset.row === row;
    div.classList.toggle('is-on', mine);
    div.querySelector('input').checked = mine;
    if (mine) on = div;
  }
  if (detail) { if (on && detail.parentElement !== on) on.append(detail); detail.hidden = !on; }
  $('fb-other-row').hidden = row !== 'other';
  const again = focusedRow ? box.querySelector('input[value="' + CSS.escape(focusedRow) + '"]') : focused;
  if (again && again.isConnected && again !== document.activeElement) again.focus();
}

function choose(r) {
  userSelected = true; freshChoice();
  const sel = $('fb-provider');
  clearProviderDrafts();
  let p = null;
  if (r.providerName) {
    p = syncSelectToProvider(sel, r.providerName);
    if (!p) {
      clearRemovedSelection(sel);
      showWhy(null);
      drawChoices();
      renderSignIn(null);
      beginReady();
      return;
    }
    row = r.id;
    selectedProvider = p.name;
  } else {
    row = r.id;
    const cur = selectedProviderEntry();
    if (cur && rowsFor(S.providers || []).some(x => x.providerName && x.providerName === cur.p.name)) {
      sel.value = '';
      selectedProvider = '';
    } else if (cur) {
      p = syncSelectToProvider(sel, cur.p.name);
      selectedProvider = p ? p.name : '';
    } else {
      sel.value = '';
      selectedProvider = '';
    }
  }
  connectedSignIn = '';
  drawChoices();
  renderSignIn(p);
  onProviderChange();
  beginReady();
}

export function renderProviderOptions() {
  drawScreen();
  renderRestoreDoor();
  const sel = $('fb-provider');
  if (!sel || S.identityExists) return;
  const removed = !!selectedProvider && !findProviderByName(selectedProvider);
  if (removed) clearRemovedSelection(sel);
  patchChildren(sel, h('option', { value: '' }, W.whichService),
    ...S.providers.map((p, i) => p.chat === false ? null :
      h('option', { value: String(i), 'data-provider': p.name, selected: (selectedProvider ? p.name === selectedProvider : (!userSelected && p.preselect)) || null }, p.name)));

  const errBox = $('fb-providers-error');
  if (errBox) {
    errBox.hidden = !S.providersError;
    errBox.textContent = S.providersError ? fill(W.providersUnreadable, { reason: S.providersError }) : '';
  }

  afterMorph(sel, () => {
    if (selectedProvider) {
      if (!syncSelectToProvider(sel, selectedProvider)) {
        clearRemovedSelection(sel);
      }
    } else if (userSelected) {
      sel.value = '';
    }

    const pre = S.providers.find(p => p.preselect);
    const current = selectedProviderEntry()?.p || null;
    showWhy(current);
    drawChoices();
    renderSignIn(current);
    if (!selectedProvider && !userSelected && pre) { selectedProvider = pre.name; syncSelectToProvider(sel, pre.name); onProviderChange(); }
    if (current && userSelected && current.signin && current.signin.status === 'connected' && connectedSignIn !== current.name) {
      connectedSignIn = current.name; onProviderChange();
    }
    beginReady();
  });
  if (removed) {
    showWhy(null);
    drawChoices();
    renderSignIn(null);
    beginReady();
  }
  sel.onchange = () => {
    clearProviderDrafts();
    const opt = sel.selectedOptions && sel.selectedOptions[0];
    const hasName = !!(opt && opt.dataset && opt.dataset.provider);
    let entry = null;
    if (hasName) {
      entry = findProviderByName(opt.dataset.provider);
    } else if (sel.value !== '') {
      const idx = parseInt(sel.value, 10);
      if (!Number.isNaN(idx) && S.providers && S.providers[idx] && S.providers[idx].chat !== false) entry = { p: S.providers[idx], i: idx };
    }
    const p = entry ? entry.p : null;
    if (!p) {
      clearRemovedSelection(sel);
      row = hasName ? '' : 'other';
      showWhy(null);
      drawChoices();
      renderSignIn(null);
      beginReady();
      return;
    }
    selectedProvider = p.name; userSelected = true; connectedSignIn = ''; freshChoice();
    const own = rowsFor(S.providers || []).find(r => r.providerName && r.providerName === p.name);
    row = own ? own.id : 'other';
    drawChoices();
    renderSignIn(p);
    onProviderChange();
    beginReady();
  };
  beginReady();
}
function showWhy(p) {
  const why = $('fb-cred-why');
  if (!why) return;
  if (!$('fb-providers-error') && S.providersError) {
    why.textContent = fill(W.providersUnreadable, { reason: S.providersError });
    return;
  }
  why.textContent = !p ? ''
    : row === 'rec' && p.preselect && $('fb-choices') ? ''
    : p.preselect && p.preselect_why ? p.preselect_why
    : p.status_reason && !p.local && !p.can_sign_in && !subscription(p) ? p.status_reason : '';
}
function onProviderChange() {
  const p = selectedProviderEntry()?.p || null;
  const sub = $('fb-subscribe');
  const url = $('fb-url');
  $('fb-url-row').hidden = !(p && p.local);
  const keyRow = $('fb-key-row');
  if (keyRow) keyRow.hidden = !!(p && (p.credential || (p.has_key && !p.local)));
  askedURL = verifiedURL = '';
  discoverRequestID = '';
  showWhy(p);
  if (!p) { setModelOptions([]); sub.hidden = true; return; }

  if (p.local && !url.value.trim()) url.value = p.endpoint || '';
  offerModels(p.local ? [] : p.models || [], p.default_model);
  if (p.subscribe_url) {
    sub.hidden = false;
    sub.href = p.subscribe_url;
    sub.textContent = fill(W.subscribe, { provider: p.name });
  } else sub.hidden = true;
  renderSignIn(p);
  fbKeyRefusal('');
  const ask = { provider: p.name, api_key: $('fb-apikey').value };
  if (p.local) {
    askedURL = ask.base_url = url.value.trim();
    fbHint(W.localChecking);
  }
  discoverRequestID = query('discover', ask);
  if (!discoverRequestID) fbHint(W.beginOffline);
}

function renderSignIn(p) {
  let line = $('fb-signin');
  if (!line) { line = document.createElement('div'); line.id = 'fb-signin'; line.className = 'first-run__signin'; $('fb-hint').after(line); }
  if (!p) { morphHTML(line, ''); return; }
  const pending = !!(p.signin && p.signin.status === 'pending');
  const hasValid = p.can_sign_in && credentialInHand(p);
  if (!userSelected && !hasValid) { morphHTML(line, ''); return; }
  if (!p.can_sign_in) { renderInto(line, signInUnmetRow(p)); return; }
  const hidePending = !userSelected && hasValid && pending;
  const showPending = pending && !hidePending;
  const skip = S.skipSignInWithValidToken !== false;
  const showStart = showPending || !hasValid || (userSelected && !skip);
  renderInto(line, (hidePending ? '' : signInProgress(p.signin, 'provider', p.name)) +
    (showStart
      ? '<button type="button" class="btn" id="fb-signin-start"' + (hasValid && !showPending ? ' data-prov-signin-other' : '') + '></button>'
      : '<button type="button" class="btn ghost" id="fb-signin-other" data-prov-signin-other></button>') +
    (showPending ? '<button type="button" class="btn ghost" id="fb-signin-cancel"></button>' : ''));
  afterMorph(line, () => {
    const start = $('fb-signin-start'), alt = $('fb-signin-other'), cancel = $('fb-signin-cancel');
    if (start) start.textContent = hasValid && !showPending ? W.signInOtherAccount : fill(W.signIn, { provider: p.name });
    if (alt) alt.textContent = W.signInOtherAccount;
    if (cancel) cancel.textContent = W.signInCancel;
    wireSignInCompletion(line);
    if (cancel) cancel.onclick = () => send({ type: 'provider_signin_cancel', provider: p.name });
    if (start) start.onclick = () => { userSelected = true; connectedSignIn = ''; startSignIn({ type: 'provider_signin', provider: p.name }); };
    if (alt) alt.onclick = () => {
      userSelected = true;
      if (pending) { renderSignIn(p); return; }
      connectedSignIn = '';
      startSignIn({ type: 'provider_signin', provider: p.name });
    };
  });
}

export function acceptDiscoveryResponse(requestID, provider) {
  const current = selectedProviderEntry()?.p || null;
  if (!requestID || requestID !== discoverRequestID || !current || current.name !== provider) return false;
  discoverRequestID = '';
  return true;
}
export function discoveryAnswered(models) {
  fbKeyRefusal('');
  offerModels(models, recommended(), true);
  verifiedURL = models.length ? askedURL : '';
  fbHint('');
}
export function discoveryFailed(text) {
  const p = selectedProviderEntry()?.p || null;
  if (!p || !p.local) return false;
  fbHint(fill(W.modelWaits, { url: askedURL }) + ' (' + text + ')');
  return true;
}
function freshChoice() { modelsOpen = false; modelChoice = ''; choiceGone = false; }
function recommended() { const p = selectedProviderEntry()?.p || null; return p && (p.preselect_model || p.default_model); }
function selectedModel(p) {
  if (!p || modelsPending || modelProvider !== p.name || !offeredModels.length) return '';
  const sel = $('fb-model');
  const val = sel ? sel.value : '';
  return val && offeredModels.includes(val) ? val : '';
}
export function setModelOptions(models) {
  const sel = $('fb-model'), rec = recommended();
  const list = models || [];
  const seq = ++modelSeq;
  offeredModels = list.slice();
  modelProvider = selectedProviderEntry()?.p?.name || '';
  modelsPending = true;
  patchChildren(sel, ...(list.length ? list.map(m => h('option', { value: m }, m === rec ? m + ' · ' + W.recommended : m)) : [h('option', { value: '' }, '—')]));
  afterMorph(sel, () => {
    if (seq === modelSeq) modelsPending = false;
    drawModel();
    beginReady();
  });
  beginReady();
}
function offerModels(models, rec, answered) {
  const sel = $('fb-model'), before = modelChoice && !answered && !models.includes(modelChoice);
  setModelOptions(before ? [modelChoice, ...models] : models);
  afterMorph(sel, () => {
    if (modelChoice && (before || models.includes(modelChoice))) sel.value = modelChoice;
    else if (modelChoice && models.length) { modelChoice = ''; choiceGone = true; }
    else if (!choiceGone && !modelChoice && rec && models.includes(rec)) sel.value = rec;
    if (choiceGone) sel.selectedIndex = -1;
    drawModel();
    beginReady();
  });
}
function drawModel(open) {
  const sel = $('fb-model'), chosen = $('fb-model-chosen');
  if (!sel || !chosen) return;
  if (open) modelsOpen = true;
  const rec = recommended();
  const behind = !modelsOpen && sel.options.length > 1 && !!rec && sel.value === rec;
  sel.hidden = behind; chosen.hidden = !behind;
  chosen.firstChild.textContent = behind ? rec : '';
  if (open) sel.focus();
}
function beginReady() {
  const b = $('fb-birth');
  if (!b || !$('fb-choices') || b.textContent === W.beginning) return;
  const entry = selectedProviderEntry();
  const service = !!entry;
  const model = service ? selectedModel(entry.p) : '';
  b.disabled = !(service && model) || choiceGone || unsigned(entry.p);
  if (!service || choiceGone) fbResult('ok', W.chooseModel);
  else if ($('fb-result').textContent === W.chooseModel) fbResult('ok', '');
}
export function fbHint(t) { $('fb-hint').textContent = t || ''; }
export function fbKeyRefusal(text) {
  let el = $('fb-key-err');
  if (!text) {
    if (el) { el.textContent = ''; el.hidden = true; }
    return false;
  }
  if (!el) {
    const input = $('fb-apikey');
    if (!input) return false;
    el = h('div', { class: 'err', id: 'fb-key-err', 'data-key-refusal': 'fb-apikey', role: 'alert', hidden: true });
    input.after(el);
  }
  el.textContent = text;
  el.hidden = false;
  if ($('fb-key-row')) $('fb-key-row').hidden = false;
  return true;
}
S.fbKeyRefusal = fbKeyRefusal;
S.birthKeyRefused = (text, requestID) => {
  if (!birthRequest || !requestID || requestID !== birthRequest) return true;
  const ownerProvider = birthProvider;
  const current = S.providers[parseInt(($('fb-provider') || {}).value, 10)];
  const sameProvider = !!(current && current.name === ownerProvider);
  birthRequest = '';
  birthProvider = '';
  const b = $('fb-birth');
  if (b) { b.textContent = W.begin; b.disabled = false; beginReady(); }
  if ($('fb-result') && $('fb-result').textContent === W.beginning) fbResult('ok', '');
  if (!sameProvider) return true;
  const shown = fbKeyRefusal(text);
  if (!shown && text) fbResult('err', text);
  return true;
};
export function fbResult(kind, text) {
  const out = $('fb-result');
  out.className = 'first-run__result' + (kind === 'ok' ? '' : ' is-bad');
  out.textContent = text || '';
}

function wire() {
  if (!$('fb-apikey') || !$('fb-birth')) return;
  $('fb-apikey').addEventListener('change', onProviderChange);
  $('fb-url').addEventListener('change', onProviderChange);
  $('fb-model').addEventListener('change', () => {
    if (modelsPending) { beginReady(); return; }
    const p = selectedProviderEntry()?.p || null;
    const v = $('fb-model').value;
    if (!p || modelProvider !== p.name || !offeredModels.includes(v)) { beginReady(); return; }
    modelChoice = v; choiceGone = false; beginReady();
  });
  $('fb-birth').onclick = begin;
  beginReady();
}
wire();

function begin() {
  fbKeyRefusal('');
  const p = selectedProviderEntry()?.p || null;
  const model = selectedModel(p);
  if (!p || ($('fb-choices') ? !model : (modelsPending || ($('fb-model').value && !model)))) { beginReady(); return; }
  const url = $('fb-url').value.trim();
  if (p && p.local && (!url || url !== verifiedURL)) {
    fbResult('err', fill(W.modelWaits, { url }));
    return;
  }
  const g = {
    provider: p ? p.name : '',
    model,
    api_key: $('fb-apikey').value,
    endpoint: p ? (p.local ? url : p.endpoint) : '',
  };
  $('fb-birth').disabled = true;
  askForBirth(g);
}
function askForBirth(g) {
  fbResult('ok', W.beginning);
  $('fb-birth').textContent = W.beginning;
  birthProvider = g.provider || '';
  birthRequest = send({ type: 'genesis', genesis: g });
  if (!birthRequest) { birthProvider = ''; beginAgain(W.beginOffline); }
}
function birthFailureNote(failure, provider) {
  const name = (provider || '').trim();
  if (!name) return '';
  const entry = (S.providers || []).find(p => p.name === name);
  const selectedEntry = selectedProvider ? (S.providers || []).find(p => p.name === selectedProvider) : null;
  if (failure === 'provider_quota_limited') {
    const pendingShown = !!(selectedEntry && selectedEntry.signin && selectedEntry.signin.status === 'pending' && userSelected);
    if (entry && entry.can_sign_in && selectedEntry && selectedEntry.name === entry.name && credentialInHand(selectedEntry) && !pendingShown) {
      return fill(W.birthQuotaHint, { provider: entry.name });
    }
    return '';
  }
  if (failure === 'provider_rate_limited') return fill(W.birthRateLimitHint, { provider: name });
  return '';
}
export function beginAgain(why, requestID, failure, provider) {
  if (birthRequest && requestID && requestID !== birthRequest) return;
  const b = $('fb-birth');
  birthRequest = '';
  birthProvider = '';
  if (!b) return;
  b.textContent = W.begin; b.disabled = false;
  beginReady();
  const note = why ? birthFailureNote(failure, provider) : '';
  if (why) fbResult('err', note ? why + '\n' + note : why);
}
export function firstbootConnectionLost() {
  const birth = $('fb-birth');
  if (!birth) return false;
  if (S.identityExists || !birthRequest) { beginReady(); return false; }
  beginAgain(W.beginLost);
  return true;
}
