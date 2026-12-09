const SVG_NS = 'http://www.w3.org/2000/svg';
const KEY_ATTRS = [
  'data-key', 'data-held-key', 'data-experience-id', 'data-force-row', 'data-force-more',
  'data-plugin-row', 'data-manage-of', 'data-act-card', 'data-plugin', 'data-relationship',
  'data-card', 'data-block', 'data-row', 'data-work', 'data-grade-session', 'data-contact-row',
  'data-contact-line', 'data-choice-filter-for', 'data-mark-look', 'data-notify-card',
  'data-notify-asks', 'data-open-how', 'data-open-own', 'data-unsent', 'data-settings-read',
  'data-tool', 'data-route-addr', 'data-level', 'data-mail-route', 'data-mail-repair',
  'data-logfile', 'data-delivered-group', 'data-belief-id', 'data-edit-scope',
];
const SKIP_INPUT = new Set(['value', 'checked']);
const SKIP_OPTION = new Set(['selected']);
const SKIP_DETAILS = new Set(['open']);
const SKIP_BTN_KEY = new Set(['data-state', 'data-checked', 'data-open']);

let state = {
  dirty: new WeakMap(),
  composing: new WeakSet(),
  baseOpen: new WeakMap(),
  activeRange: null,
  fellBack: new WeakSet(),
};

export function init(shared) {
  if (shared) state = shared;
}

const isShielded = el => !!el && el.nodeType === 1 && !el.hasAttribute('data-authoritative') &&
  ((el.nodeName === 'INPUT' && el.type === 'file') ||
   (el.nodeName === 'SELECT' && el === document.activeElement && el.value !== givenTo(el)) ||
   el === state.activeRange || state.composing.has(el) || state.dirty.has(el));

const givenMap = () => state.given || (state.given = new WeakMap());
function markupChoice(el) {
  let chosen = null;
  for (const o of el.options) if (o.hasAttribute('selected')) chosen = o;
  if (chosen) return chosen.value;
  for (const o of el.options) if (!o.disabled) return o.value;
  return '';
}
const givenTo = el => (givenMap().has(el) ? givenMap().get(el) : markupChoice(el));
export function acknowledge(el, value) { if (el && el.nodeName === 'SELECT') givenMap().set(el, value); }

function setValueKeepingCaret(el, v) {
  if (el !== document.activeElement) { el.value = v; return; }
  let start = null, end = null, dir = 'none';
  try { start = el.selectionStart; end = el.selectionEnd; dir = el.selectionDirection || 'none'; } catch (_) { start = null; }
  el.value = v;
  if (start === null || start === undefined) return;
  const n = el.value.length;
  try { el.setSelectionRange(Math.min(start, n), Math.min(end, n), dir); } catch (_) { }
}

const sameShape = (a, b) => a.nodeType === b.nodeType && a.nodeName === b.nodeName && a.namespaceURI === b.namespaceURI;

const BOUND = new Set(['INPUT', 'TEXTAREA', 'SELECT']);
function bindingOf(el) {
  if (!el || el.nodeType !== 1 || !BOUND.has(el.nodeName)) return '';
  const type = el.nodeName === 'INPUT' ? (el.getAttribute('type') || 'text').toLowerCase() : '';
  let b = el.nodeName + '|' + type + '|' + (el.getAttribute('name') || '') + '|' + (el.getAttribute('id') || '');
  if (type === 'checkbox' || type === 'radio' || type === 'hidden') b += '|' + (el.getAttribute('value') || '');
  return b;
}
const sameBinding = (a, b) => bindingOf(a) === bindingOf(b);

function keyOf(node) {
  if (!node || node.nodeType !== 1) return '';
  const ns = node.namespaceURI || '', tag = node.nodeName;
  if (node.hasAttribute('data-pset-key')) {
    return ns + '|' + tag + '|pset=' + (node.getAttribute('data-pset-plugin') || '') + ':' +
      node.getAttribute('data-pset-key') + ':' + (node.getAttribute('data-pset-type') || '');
  }
  for (let i = 0; i < KEY_ATTRS.length; i++) {
    const a = KEY_ATTRS[i];
    if (node.hasAttribute(a)) return ns + '|' + tag + '|' + a + '=' + (node.getAttribute(a) || '');
  }
  const id = node.getAttribute('id');
  if (id) return ns + '|' + tag + '|id=' + id;
  if (tag === 'BUTTON') {
    const parts = [];
    for (const a of node.attributes) {
      if (a.name.startsWith('data-') && !SKIP_BTN_KEY.has(a.name)) parts.push(a.name + '=' + a.value);
    }
    if (parts.length) { parts.sort(); return ns + '|BUTTON|btn:' + parts.join('&'); }
  }
  if (tag === 'INPUT' && node.getAttribute('type') === 'radio' && node.hasAttribute('name')) {
    return ns + '|' + tag + '|radio=' + node.getAttribute('name') + ':' + (node.getAttribute('value') || '');
  }
  return '';
}

function seedDetails(node) {
  if (!node || node.nodeType !== 1) return;
  if (node.nodeName === 'DETAILS' && !state.baseOpen.has(node)) state.baseOpen.set(node, node.hasAttribute('open'));
  if (node.querySelectorAll) {
    for (const d of node.querySelectorAll('details')) if (!state.baseOpen.has(d)) state.baseOpen.set(d, d.hasAttribute('open'));
  }
}

function syncAttrs(oldEl, newEl, skip) {
  const oa = oldEl.attributes;
  for (let i = oa.length - 1; i >= 0; i--) {
    const name = oa[i].name;
    if ((!skip || !skip.has(name)) && !newEl.hasAttribute(name)) oldEl.removeAttribute(name);
  }
  for (const a of newEl.attributes) {
    if ((!skip || !skip.has(a.name)) && oldEl.getAttribute(a.name) !== a.value) oldEl.setAttribute(a.name, a.value);
  }
}

function syncHandlers(oldEl, newEl) {
  const prev = oldEl.__aiiOn, next = newEl.__aiiOn;
  if (!prev && !next) return;
  if (!next) { for (const ev in prev) prev[ev] = null; return; }
  const map = prev || (oldEl.__aiiOn = Object.create(null));
  for (const ev in map) if (!(ev in next)) map[ev] = null;
  for (const ev in next) {
    if (!(ev in map)) oldEl.addEventListener(ev, e => oldEl.__aiiOn[ev]?.(e));
    map[ev] = next[ev];
  }
}

const optVal = opt => (opt.hasAttribute('value') ? opt.getAttribute('value') : opt.textContent);

function sameAttrs(o, n, skip) {
  const names = new Set();
  for (const a of o.attributes) if (!skip.has(a.name)) names.add(a.name);
  for (const a of n.attributes) if (!skip.has(a.name)) names.add(a.name);
  for (const name of names) if (o.getAttribute(name) !== n.getAttribute(name)) return false;
  return true;
}

function optionsEqual(a, b) {
  if (a.length !== b.length) return false;
  for (let i = 0; i < a.length; i++) {
    const o = a[i], n = b[i];
    if (o.nodeName !== n.nodeName || optVal(o) !== optVal(n) || o.textContent !== n.textContent ||
        o.disabled !== n.disabled || !sameAttrs(o, n, SKIP_OPTION)) return false;
  }
  return true;
}

function templateSelectValue(newEl, opts) {
  let chosen = null;
  for (const o of opts) if (o.hasAttribute('selected')) chosen = o;
  if (chosen) return optVal(chosen);
  for (const o of opts) if (o.selected) return optVal(o);
  return opts.length ? optVal(opts[0]) : (newEl.value || '');
}

function morphOptionList(oldEl, newEl, isSelect) {
  const oldOpts = [...oldEl.children], newOpts = [...newEl.children];
  const prevLive = isSelect ? oldEl.value : '';
  const held = isSelect && isShielded(oldEl);
  const tplVal = isSelect ? templateSelectValue(newEl, newOpts) : '';
  if (!optionsEqual(oldOpts, newOpts)) {
    const byVal = new Map();
    for (const o of oldOpts) {
      const k = o.nodeName + '\0' + optVal(o);
      if (!byVal.has(k)) byVal.set(k, []);
      byVal.get(k).push(o);
    }
    const used = new Set();
    const matched = newOpts.map(n => {
      const list = byVal.get(n.nodeName + '\0' + optVal(n));
      if (list && list.length) { const o = list.shift(); used.add(o); return o; }
      return n;
    });
    for (const o of oldOpts) if (!used.has(o)) o.remove();
    let cur = oldEl.firstChild;
    for (let i = 0; i < matched.length; i++) {
      const node = matched[i], n = newOpts[i];
      if (cur === node) cur = cur.nextSibling;
      else oldEl.insertBefore(node, cur);
      if (node !== n) {
        syncAttrs(node, n, SKIP_OPTION);
        if (node.textContent !== n.textContent) node.textContent = n.textContent;
      }
    }
  }
  if (!isSelect) return;
  const offered = new Set([...oldEl.options].map(o => o.value));
  if (!offered.has(prevLive)) { if (prevLive !== tplVal) state.fellBack?.add(oldEl); oldEl.value = tplVal; state.dirty.delete(oldEl); givenMap().set(oldEl, tplVal); return; }
  if (held) {
    if (oldEl.value !== prevLive) oldEl.value = prevLive;
    if (oldEl !== document.activeElement && state.dirty.has(oldEl) && prevLive === tplVal) { state.dirty.delete(oldEl); givenMap().set(oldEl, tplVal); }
    return;
  }
  if (oldEl.value !== tplVal) oldEl.value = tplVal;
  givenMap().set(oldEl, tplVal);
}

function morphNode(oldNode, newNode) {
  if (oldNode.nodeType === 3) {
    if (oldNode.nodeValue !== newNode.nodeValue) oldNode.nodeValue = newNode.nodeValue;
    return;
  }
  if (oldNode.nodeType !== 1) return;
  const tag = oldNode.nodeName;
  syncHandlers(oldNode, newNode);

  if (tag === 'INPUT') {
    syncAttrs(oldNode, newNode, SKIP_INPUT);
    if (oldNode.type === 'file') return;
    if (oldNode.type === 'checkbox' || oldNode.type === 'radio') {
      const tpl = newNode.checked || newNode.hasAttribute('checked');
      if (isShielded(oldNode)) {
        if (oldNode !== document.activeElement && state.dirty.has(oldNode) && oldNode.checked === tpl) state.dirty.delete(oldNode);
      } else if (oldNode.checked !== tpl) oldNode.checked = tpl;
      return;
    }
    const tpl = newNode.value;
    if (isShielded(oldNode)) {
      if (oldNode !== document.activeElement && oldNode !== state.activeRange && !state.composing.has(oldNode) && state.dirty.has(oldNode) && oldNode.value === tpl) state.dirty.delete(oldNode);
    } else if (oldNode.value !== tpl) setValueKeepingCaret(oldNode, tpl);
    return;
  }

  if (tag === 'TEXTAREA') {
    syncAttrs(oldNode, newNode, SKIP_INPUT);
    const tpl = newNode.value;
    if (isShielded(oldNode)) {
      if (oldNode !== document.activeElement && !state.composing.has(oldNode) && state.dirty.has(oldNode) && oldNode.value === tpl) state.dirty.delete(oldNode);
    } else if (oldNode.value !== tpl) setValueKeepingCaret(oldNode, tpl);
    return;
  }

  if (tag === 'SELECT' || tag === 'DATALIST') {
    syncAttrs(oldNode, newNode, null);
    morphOptionList(oldNode, newNode, tag === 'SELECT');
    return;
  }

  if (tag === 'DETAILS') {
    const prevBase = state.baseOpen.has(oldNode) ? state.baseOpen.get(oldNode) : oldNode.hasAttribute('open');
    const wantOpen = newNode.hasAttribute('open');
    syncAttrs(oldNode, newNode, SKIP_DETAILS);
    if (wantOpen !== prevBase) oldNode.open = wantOpen;
    state.baseOpen.set(oldNode, wantOpen);
    morphChildren(oldNode, [...newNode.childNodes]);
    return;
  }

  syncAttrs(oldNode, newNode, null);
  morphChildren(oldNode, [...newNode.childNodes]);
}

function findAnchor(oldParent, oldKids) {
  const targets = [];
  const active = typeof document !== 'undefined' ? document.activeElement : null;
  if (active && active !== document.body && oldParent.contains(active)) targets.push(active);
  if (state.activeRange && oldParent.contains(state.activeRange)) targets.push(state.activeRange);
  for (const fi of oldParent.querySelectorAll('input[type="file"]')) if (fi.files && fi.files.length) targets.push(fi);
  for (const t of targets) {
    for (const kid of oldKids) {
      if (kid === t || (kid.contains && kid.contains(t))) {
        let tk = '';
        for (let cur = t; cur && cur !== oldParent; cur = cur.parentNode) {
          const k = keyOf(cur);
          if (k) { tk = k; break; }
        }
        return { kid, targetKey: tk };
      }
    }
  }
  return null;
}

function hasDescendantKey(node, wantKey) {
  if (!wantKey || !node || node.nodeType !== 1) return false;
  if (keyOf(node) === wantKey) return true;
  for (const el of node.querySelectorAll('*')) if (keyOf(el) === wantKey) return true;
  return false;
}

function morphChildren(oldParent, fresh) {
  const oldKids = [...oldParent.childNodes];
  const anchorInfo = findAnchor(oldParent, oldKids);
  const anchor = anchorInfo ? anchorInfo.kid : null;

  const keyedOld = new Map();
  for (const o of oldKids) {
    const k = keyOf(o);
    if (!k) continue;
    if (!keyedOld.has(k)) keyedOld.set(k, []);
    keyedOld.get(k).push(o);
  }
  const usedOld = new Set(), pairOld = new Array(fresh.length).fill(null);

  for (let i = 0; i < fresh.length; i++) {
    const k = keyOf(fresh[i]);
    const list = k ? keyedOld.get(k) : null;
    if (list && list.length) {
      const o = list.shift();
      if (sameBinding(o, fresh[i])) { usedOld.add(o); pairOld[i] = o; }
    }
  }

  if (anchor && !usedOld.has(anchor) && !keyOf(anchor) && anchorInfo.targetKey) {
    for (let i = 0; i < fresh.length; i++) {
      if (!pairOld[i] && !keyOf(fresh[i]) && sameShape(anchor, fresh[i]) && sameBinding(anchor, fresh[i]) && hasDescendantKey(fresh[i], anchorInfo.targetKey)) {
        usedOld.add(anchor); pairOld[i] = anchor; break;
      }
    }
  }

  let scan = 0;
  for (let i = 0; i < fresh.length; i++) {
    if (pairOld[i] || keyOf(fresh[i])) continue;
    for (let j = scan; j < oldKids.length; j++) {
      const o = oldKids[j];
      if (!usedOld.has(o) && !keyOf(o) && sameShape(o, fresh[i]) && sameBinding(o, fresh[i])) {
        usedOld.add(o); pairOld[i] = o; scan = j + 1; break;
      }
    }
  }

  for (const o of oldKids) if (!usedOld.has(o)) o.remove();

  const place = (start, end, cur) => {
    for (let i = start; i < end; i++) {
      const node = pairOld[i] || fresh[i];
      if (!pairOld[i]) seedDetails(node);
      if (cur === node) cur = cur.nextSibling;
      else oldParent.insertBefore(node, cur);
    }
  };
  const anchorIdx = anchor && usedOld.has(anchor) ? pairOld.indexOf(anchor) : -1;
  if (anchorIdx >= 0) {
    place(0, anchorIdx, oldParent.firstChild);
    place(anchorIdx + 1, fresh.length, anchor.nextSibling);
  } else {
    place(0, fresh.length, oldParent.firstChild);
  }

  for (let i = 0; i < fresh.length; i++) if (pairOld[i]) morphNode(pairOld[i], fresh[i]);
}

function parseHTMLFor(root, html) {
  const tpl = document.createElement('template');
  if (root && root.namespaceURI === SVG_NS) {
    tpl.innerHTML = '<svg>' + html + '</svg>';
    return [...tpl.content.firstChild.childNodes];
  }
  tpl.innerHTML = html;
  return [...tpl.content.childNodes];
}

export function morphHTML(root, html) {
  if (state.fellBack) state.fellBack = new WeakSet();
  if (root) morphChildren(root, parseHTMLFor(root, html || ''));
}

export function patchChildren(root, ...nodes) {
  if (!root) return;
  const flat = [];
  for (const n of nodes) {
    if (n === null || n === undefined || n === false) continue;
    flat.push(typeof n === 'string' || typeof n === 'number' ? document.createTextNode(String(n)) : n);
  }
  if (root.nodeName === 'SELECT' || root.nodeName === 'DATALIST') {
    const stub = document.createElement(root.nodeName);
    stub.append(...flat);
    morphOptionList(root, stub, root.nodeName === 'SELECT');
    return;
  }
  morphChildren(root, flat);
}

export function morphElement(oldEl, next) {
  if (!oldEl) return null;
  let newEl = next;
  if (typeof next === 'string') {
    newEl = parseHTMLFor(oldEl.parentNode, next).find(n => n.nodeType === 1) || null;
  }
  if (!newEl) { oldEl.remove(); return null; }
  if (sameShape(oldEl, newEl) && sameBinding(oldEl, newEl)) { morphNode(oldEl, newEl); return oldEl; }
  seedDetails(newEl);
  oldEl.replaceWith(newEl);
  return newEl;
}

const sameControl = (a, b) => sameShape(a, b) && sameBinding(a, b);

export function putBack(fresh, held) {
  if (!fresh || !held || held.isConnected || !fresh.isConnected) return null;
  if (!sameControl(held, fresh)) return null;
  morphNode(held, fresh);
  fresh.replaceWith(held);
  return held;
}
