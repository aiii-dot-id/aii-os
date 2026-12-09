import * as morph from './dom-morph.js';
const D = typeof document !== 'undefined' ? document : null;
const W = typeof window !== 'undefined' ? window : null;
const IN = 'input,textarea,select';
const dirty = new WeakMap(), composing = new WeakSet(), baseOpen = new WeakMap();
const state = { dirty, composing, baseOpen, activeRange: null, fellBack: new WeakSet() };
if (D) {
  const on = (t, ev, fn) => t.addEventListener(ev, fn, true);
  const auth = e => e.hasAttribute('data-authoritative');
  const mark = ({ target: t }) => {
    if (t?.nodeType !== 1 || auth(t)) return;
    const g = t.nodeName;
    if (g === 'TEXTAREA' || g === 'SELECT' || (g === 'INPUT' && t.type !== 'file')) {
      dirty.set(t, true);
      if (t.type === 'radio' && t.name) for (const r of (t.form || D).querySelectorAll('input[type="radio"]'))
        if (r.name === t.name && !auth(r)) dirty.set(r, true);
    }
  };
  on(D, 'input', mark); on(D, 'change', mark);
  on(D, 'compositionstart', e => e.target && composing.add(e.target));
  on(D, 'compositionend', e => e.target && composing.delete(e.target));
  on(D, 'pointerdown', e => { if (e.target?.nodeName === 'INPUT' && e.target.type === 'range') state.activeRange = e.target; });
  const end = () => { state.activeRange = null; };
  if (W) { on(W, 'pointerup', end); on(W, 'pointercancel', end); }
}
morph.init(state);
export function afterMorph(rs, fn) { if (fn) fn(); }
export function morphHTML(r, html, a) {
  if (!r) return;
  morph.morphHTML(r, html); a?.();
}
export function patchChildren(r, ...ns) {
  if (!r) return;
  morph.patchChildren(r, ...ns);
}
export function morphElement(o, next, a) {
  if (!o) return null;
  const e = morph.morphElement(o, next); a?.(e); return e;
}
export function putBack(fresh, held) { return morph.putBack(fresh, held); }
export function markClean(s) {
  if (!s) return;
  dirty.delete(s);
  if (s.querySelectorAll) for (const e of s.querySelectorAll(IN)) dirty.delete(e);
}
export const markDirty = e => { if (e) dirty.set(e, true); };
export const acknowledge = (e, v) => morph.acknowledge(e, v);
export const fellBack = e => { if (!e || !state.fellBack.has(e)) return false; state.fellBack.delete(e); return true; };
