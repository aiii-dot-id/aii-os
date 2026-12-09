import { h, fill, composing } from '../../util.js';
import { patchChildren } from '../../dom.js';
import W from '../../strings/home.js';

let made = 0;
const theirs = a => a.kind !== 'word' && a.kind !== 'confirm';

export function render({ ask: a, name = '', onAnswer = () => false, into = null }) {
  const id = (into && into.dataset.askDomId) || ('c-ask-' + (++made));
  const attrs = { class: 'c-ask', 'data-ask-dom-id': id, 'data-kind': a.kind, 'data-from': theirs(a) ? 'identity' : a.kind === 'word' ? 'host' : 'plugin', 'data-state': 'open', 'aria-labelledby': id + '-label ' + id + '-text' };
  let el = into;
  if (el) { el.className = ''; for (const [k, v] of Object.entries(attrs)) el.setAttribute(k, v); }
  else el = h('section', attrs);
  const label = theirs(a) ? fill(W.asks, { name: name || W.yourIdentity }) : a.kind === 'word' ? W.askWordsTitle : a.from || a.plugin || '';
  const text = a.kind === 'confirm' ? a.text || a.operation || '' : a.text || '';
  const kids = [
    h('p', { class: 'c-ask__label', id: id + '-label' }, label),
    h('p', { class: 'c-ask__text' + (theirs(a) ? ' c-ask__text--theirs' : ''), id: id + '-text' }, a.kind === 'word' ? '“' + text + '”' : text),
  ];
  if (a.kind === 'confirm') {
    if (a.operation || a.effects) kids.push(h('p', { class: 'c-ask__hint' }, [a.operation, a.effects].filter(Boolean).join(' · ')));
    const args = Object.keys(a.args || {}).sort();
    if (args.length) kids.push(h('dl', { class: 'c-ask__args' }, ...args.flatMap(k => [h('dt', {}, k), h('dd', {}, typeof a.args[k] === 'string' ? a.args[k] : JSON.stringify(a.args[k]))])));
  }
  const bar = h('div', { class: 'c-ask__bar' });
  const press = (b, p) => {
    if (el.dataset.state !== 'open' && el.dataset.state !== 'refused') return;
    if (!onAnswer(p)) return;
    el.querySelectorAll('[aria-pressed]').forEach(o => o.setAttribute('aria-pressed', String(o === b)));
  };
  const button = (text, p, quiet, extra) => h('button', Object.assign({
    type: 'button',
    class: 'c-button c-button--' + (quiet ? 'quiet' : 'secondary') + ' c-ask__choice' + (quiet ? ' c-ask__choice--quiet' : ''),
    'aria-pressed': 'false',
    onclick: p ? e => press(e.currentTarget, p) : null,
  }, extra || {}), text);
  const enterKeepsComposing = input => { input.onkeydown = e => { if (e.key === 'Enter' && composing(e)) e.preventDefault(); }; };
  const field = () => {
    const input = h('input', { type: 'text', class: 'c-ask__input', 'data-key': id + '-input', maxlength: '2000', placeholder: W.askAnswerPlaceholder, 'aria-label': W.askAnswerPlaceholder });
    const say = h('button', { type: 'submit', class: 'c-button c-button--primary c-ask__send', 'data-key': id + '-send' }, W.askSend);
    const form = h('form', { class: 'c-ask__say', 'data-key': id + '-form', onsubmit: e => {
      e.preventDefault();
      const liveIn = e.currentTarget.querySelector('.c-ask__input');
      const liveSay = e.currentTarget.querySelector('.c-ask__send');
      const words = (liveIn ? liveIn.value : '').trim();
      if (!words) { liveIn?.focus(); return; }
      press(liveSay, { answer: 'said', text: words });
    } }, input, say);
    enterKeepsComposing(input);
    return form;
  };
  let barAdded = false;
  switch (a.kind) {
    case 'choose': {
      bar.append(...(a.choices || []).map(c => button(c, { answer: 'chose', choice: c }, false, { 'data-ask-choice': c })));
      const other = button(W.askSomethingElse, null, true, { 'data-ask-other': '', onclick: e => {
        const btn = e.currentTarget;
        const f = field();
        btn.after(f);
        btn.remove();
        el.querySelector('.c-ask__input')?.focus();
      } });
      other.removeAttribute('aria-pressed');
      bar.append(other, button(W.askNotNow, { answer: 'not_now' }, true, { 'data-ask-choice': 'not_now' }));
      break;
    }
    case 'connect':
      bar.append(button(W.askConnectRead, { answer: 'connect', scope: 'read' }, false, { 'data-ask-choice': 'read' }),
        button(W.askConnectChange, { answer: 'connect', scope: 'modify' }, false, { 'data-ask-choice': 'modify' }),
        button(W.askNotNow, { answer: 'not_now' }, true, { 'data-ask-choice': 'not_now' }));
      kids.push(bar, h('p', { class: 'c-ask__hint' }, [a.connector, W.askConnectSetUp].filter(Boolean).join(' · ')));
      barAdded = true;
      break;
    case 'word':
      bar.append(button(W.askWordsYes, { answer: 'confirm' }, false, { 'data-ask-choice': 'confirm' }),
        button(W.askWordsNo, { answer: 'no' }, true, { 'data-ask-choice': 'no' }));
      break;
    case 'voice': {
      const who = h('input', { type: 'text', class: 'c-ask__input', 'data-key': id + '-voice-who', maxlength: '200', placeholder: W.askVoiceWho, 'aria-label': W.askVoiceWho });
      const no = button(W.askVoiceNo, null, true, { 'data-ask-choice': 'no', onclick: e => {
        const liveWho = e.currentTarget.closest('form')?.querySelector('.c-ask__input');
        press(e.currentTarget, { answer: 'no', text: (liveWho ? liveWho.value : '').trim() });
      } });
      const say = h('form', { class: 'c-ask__say', 'data-key': id + '-voice-form', onsubmit: e => {
        e.preventDefault();
        const liveWho = e.currentTarget.querySelector('.c-ask__input');
        const liveNo = e.currentTarget.querySelector('[data-ask-choice="no"]');
        if (liveWho && liveWho.value.trim() && liveNo) liveNo.click();
      } }, who, no);
      enterKeepsComposing(who);
      bar.append(button(W.askVoiceYes, { answer: 'confirm' }, false, { 'data-ask-choice': 'confirm' }), say);
      if (a.heard) kids.push(h('p', { class: 'c-ask__hint' }, '“' + a.heard + '”'));
      break;
    }
    case 'confirm':
      bar.append(button(W.askAllowOnce, { act: 'confirm' }, false, { 'data-ask-act': 'confirm' }),
        button(W.askAllowAlways, { act: 'always' }, false, { 'data-ask-act': 'always' }),
        button(W.askDeny, { act: 'deny' }, true, { 'data-ask-act': 'deny' }));
      kids.push(bar, h('p', { class: 'c-ask__hint' }, W.askAlwaysNote));
      barAdded = true;
      break;
    default:
      bar.append(field(), button(W.askNotNow, { answer: 'not_now' }, true, { 'data-ask-choice': 'not_now' }),
        button(W.askWordsNo, { answer: 'no' }, true, { 'data-ask-choice': 'no' }));
  }
  if (!barAdded) kids.push(bar);
  kids.push(h('p', { class: 'c-ask__note' }));
  patchChildren(el, ...kids);
  return el;
}

export function update(el, { state, note = '' }) {
  el.dataset.state = state;
  const live = state === 'open' || state === 'refused';
  el.querySelectorAll('button, input').forEach(b => { b.disabled = !live; });
  if (live) el.querySelectorAll('[aria-pressed="true"]').forEach(b => b.setAttribute('aria-pressed', 'false'));
  const said = el.querySelector('.c-ask__note');
  if (said.textContent !== note) said.textContent = note;
}

export const typed = el => el.querySelector('.c-ask__input')?.value || '';
export function type(el, words) {
  if (!words) return;
  if (!el.querySelector('.c-ask__input')) [...el.querySelectorAll('.c-ask__choice--quiet:not([aria-pressed])')].forEach(b => b.click());
  const input = el.querySelector('.c-ask__input');
  if (input) input.value = words;
}
