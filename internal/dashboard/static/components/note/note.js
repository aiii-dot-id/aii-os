import { h } from '../../util.js';
import { patchChildren } from '../../dom.js';
import { draw } from '../in-words/in-words.js';

let made = 0;
export function render(props = {}) {
  const el = h('article', { class: 'c-note' });
  update(el, props);
  return el;
}

function osNote(text, cls) {
  const m = /^AII OS:?/.exec(text);
  return h('p', { class: cls, role: 'note' }, ...(m ? [h('strong', {}, m[0]), text.slice(m[0].length)] : [text]));
}

const inWords = (el, text, files) => { if (!files?.(el, text)) draw(el, text); return el; };

function whereEl(where) {
  const seen = new Map();
  const keyOf = item => {
    const base = JSON.stringify([(item.sentence || '').trim(), (item.links || []).map(l => l.href || '')]);
    const n = (seen.get(base) || 0) + 1;
    seen.set(base, n);
    return 'where:' + base + (n > 1 ? ':' + n : '');
  };
  return h('section', { class: 'c-note__where', 'data-key': 'where' },
    h('h2', { class: 'c-note__where-title' }, where.label),
    h('ul', { class: 'c-note__sources' }, ...where.items.map(item => { const key = keyOf(item); return (
      h('li', { class: 'c-note__source', 'data-key': key },
        h('span', { class: 'c-note__source-text' }, item.sentence),
        h('span', { class: 'c-note__links' },
          ...(item.links || []).map(l => h('a', { href: l.href }, l.text)),
          ...(item.outcomes || []).map(o => h('span', { class: 'c-note__outcome' }, o)),
          item.quote ? h('button', { type: 'button', class: 'c-button c-button--quiet c-note__quote', 'data-key': key + ':quote', title: item.quote.title, onClick: item.quote.onQuote }, item.quote.label) : null))); })));
}

export function update(el, { state = 'none', label = '', text = '', author = '', more = null, segments = null, where = null, after = [], footer = '', files = null } = {}) {
  const said = JSON.stringify([state, label, text, author, more, segments, where, after, footer]);
  if (el.dataset.said === said) return;
  el.dataset.said = said;
  el.dataset.state = state;
  const id = el.dataset.labelId || (el.dataset.labelId = 'c-note-label-' + (++made));
  el.setAttribute('aria-labelledby', id);
  const theirs = state !== 'none' && state !== 'loading' && state !== 'error';
  patchChildren(el, ...[
    h('p', { class: 'c-note__label', id }, label),
    state === 'note' && segments
      ? h('div', { class: 'c-note__body' }, ...segments.flatMap(seg => [h('span', { class: 'c-note__voice' }, seg.text),
          ...seg.notes.map(n => osNote(n, 'c-note__os'))]))
      : state === 'error'
        ? osNote(text, 'c-note__os c-note__os--after')
        : theirs ? inWords(h('div', { class: 'c-note__text in-words' }), text, files) : h('div', { class: 'c-note__none' }, text),
    more && h('a', { class: 'c-note__more', href: more.href }, more.text),
    theirs && author && h('p', { class: 'c-note__author' }, author),
    ...after.map(n => osNote(n, 'c-note__os c-note__os--after')),
    footer && h('p', { class: 'c-note__footer' }, footer),
    where && where.items && where.items.length ? whereEl(where) : null].filter(Boolean));
}
