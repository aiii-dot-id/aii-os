import { S } from '../../state.js';
import { $, h, fill } from '../../util.js';
import { patchChildren, afterMorph } from '../../dom.js';
import { copyText, linkTo } from './page.js';
import { draw } from '../../components/in-words/in-words.js';
import { SINCE_BIRTH, within, shortWhen, choice, dateFilter } from './when.js';
import W from '../../strings/identity.js';
import WC from '../../strings/components.js';

const filters = { kind: '', when: SINCE_BIRTH, from: '', to: '', who: '', kept: false };
let opened = '', drawn = '';

export function whoOf(x) {
  if (x.provenance === 'operator' && x.operator_verbatim) return 'you';
  if (x.provenance === 'system') return 'os';
  return 'them';
}
const whoWords = (who, name) => who === 'you' ? W.whoYou : who === 'os' ? W.whoOs : (name || W.whoThemUnnamed);

function matches(x) {
  if (filters.kind && (x.category || '') !== filters.kind) return false;
  if (filters.who && whoOf(x) !== filters.who) return false;
  if (filters.kept && !x.unmetabolized) return false;
  return within(Date.parse(x.created_at || ''), filters);
}

function copying(kind, label) {
  return [
    h('button', { type: 'button', class: 'c-button c-button--quiet', 'data-exp-copy': kind }, label),
    h('span', { class: 'experience__said', role: 'status' }),
  ];
}

function wireStack(stack) {
  if (stack.__expWired) return;
  stack.__expWired = true;
  stack.addEventListener('click', async e => {
    const toggle = e.target && e.target.closest ? e.target.closest('[data-exp-toggle]') : null;
    if (toggle && stack.contains(toggle)) {
      const id = toggle.closest('[data-experience-id]')?.dataset.experienceId || '';
      if (!id) return;
      opened = opened === id ? '' : id;
      drawn = '';
      renderExperiences();
      return;
    }
    const copyBtn = e.target && e.target.closest ? e.target.closest('[data-exp-copy]') : null;
    if (!copyBtn || !stack.contains(copyBtn)) return;
    const id = copyBtn.closest('[data-experience-id]')?.dataset.experienceId || '';
    const x = ((S.identity && S.identity.experiences) || []).find(item => item.id === id);
    if (!x) return;
    const kind = copyBtn.dataset.expCopy;
    const text = kind === 'link' ? linkTo('#/identity/record/' + x.created_seq) : x.content;
    const done = kind === 'link' ? WC.linkCopied : WC.copied;
    const ok = await copyText(text);
    const said = copyBtn.parentElement && copyBtn.parentElement.querySelector('.experience__said');
    if (said && said.isConnected) said.textContent = ok ? done : WC.copyFailed;
  });
}

const changed = () => { drawn = ''; renderExperiences(); };
const select = (label, key, options) => choice(label, options, filters[key], v => { filters[key] = v; changed(); });

function entryEl(x, name) {
  const who = whoOf(x), t = Date.parse(x.created_at || '');
  const when = shortWhen(t);
  const words = h('div', { class: who === 'you' ? 'experience__words experience__words--yours in-words' : 'experience__words in-words' });
  draw(words, x.content);
  const open = opened === x.id;
  const link = x.created_seq ? copying('link', WC.copyLink) : [];
  const toggle = h('button', { type: 'button', class: 'c-button c-button--quiet', 'data-exp-toggle': '', 'aria-expanded': String(open) }, open ? WC.close : WC.open);
  const parts = [
    h('p', { class: 'experience__line' }, fill(W.entryKind, { kind: x.category || W.kindNone, who: whoWords(who, name), when })),
    words,
    x.unmetabolized ? h('p', { class: 'experience__kept' }, h('span', { class: 'c-chip' }, W.keptOutChip), ' ', h('span', { class: 'experience__hint' }, name ? fill(W.keptOut, { name }) : W.keptOutUnnamed)) : null,
    h('div', { class: 'experience__actions' }, toggle, ...link),
  ];
  if (open) parts.push(written(x));
  return h('li', { class: 'experience', 'data-experience-id': x.id }, ...parts);
}

function written(x) {
  const inWords = h('div', { class: 'experience__in-words in-words' });
  draw(inWords, x.content);
  return h('div', { class: 'experience__open' },
    h('section', { 'aria-label': W.inWords }, h('h3', { class: 'experience__h' }, W.inWords), inWords),
    h('section', { 'aria-label': W.asWritten }, h('h3', { class: 'experience__h' }, W.asWritten), h('pre', { class: 'experience__as-written' }, x.content)),
    h('div', { class: 'experience__actions' }, ...copying('entry', W.copyEntry)));
}

function focused(stack) {
  const el = document.activeElement;
  if (!el || !stack.contains(el)) return null;
  const expId = el.closest('[data-experience-id]')?.dataset.experienceId || '';
  const sel = el.id ? '#' + CSS.escape(el.id)
    : el.hasAttribute('data-exp-toggle') ? '[data-exp-toggle]'
    : el.hasAttribute('data-exp-copy') ? '[data-exp-copy="' + CSS.escape(el.dataset.expCopy) + '"]'
    : el.hasAttribute('data-key') ? '[data-key="' + CSS.escape(el.dataset.key) + '"]'
    : '';
  return { el, expId, sel };
}
function refocus(stack, at) {
  const cur = document.activeElement;
  if (!at || (cur && cur !== document.body)) return;
  if (at.el && at.el.isConnected && stack.contains(at.el)) {
    at.el.focus();
    return;
  }
  if (!at.sel) return;
  const scope = at.expId ? stack.querySelector('[data-experience-id="' + CSS.escape(at.expId) + '"]') : stack.querySelector('.experiences__filters');
  const el = scope && scope.querySelector(at.sel);
  if (el) el.focus();
}

const view = document.getElementById('view-experiences');
if (view) view.setAttribute('aria-label', W.tabs.experiences);

S.renderExperiences = () => renderExperiences();
export function renderExperiences() {
  const stack = $('experiences-stack');
  if (!stack || S.view !== 'experiences') return;
  wireStack(stack);
  const named = (S.stats && S.stats.name) || '', name = named;
  const all = (S.identity && S.identity.experiences) || [];
  const key = JSON.stringify([!!S.identity, all, name, filters, opened]);
  if (key === drawn) return;
  drawn = key;
  if (!S.identity) { patchChildren(stack); return; }
  if (!all.length) { patchChildren(stack, h('p', { class: 'experiences__none' }, W.experiencesNone)); return; }
  const kinds = [...new Set(all.map(x => x.category || ''))].filter(Boolean).sort();
  const row = h('div', { class: 'experiences__filters', 'data-key': 'exp-filters', role: 'group', 'aria-label': W.filters },
    select(W.filterKind, 'kind', [['', W.anyKind], ...kinds.map(k => [k, k])]),
    ...dateFilter(W, filters, changed),
    select(W.filterWho, 'who', [['', W.anyone], ['you', W.whoYou], ['them', name || W.whoThemUnnamed], ['os', W.whoOs]]));
  const kept = h('input', { type: 'checkbox', id: 'exp-filter-kept', checked: filters.kept, onchange: e => { filters.kept = e.currentTarget.checked; changed(); } });
  row.append(h('label', { class: 'c-filter c-filter--check', 'data-key': 'exp-filter-kept-wrap' }, kept, h('span', {}, W.keptOutChip)));
  const shown = all.filter(matches), at = focused(stack);
  patchChildren(stack, h('section', { class: 'experiences', 'data-key': 'exp-section' },
    row,
    h('p', { class: 'experiences__scope' }, W.experiencesScope, ' ', h('a', { href: '#/identity/record' }, W.openRecord)),
    shown.length ? h('ol', { class: 'experiences__list', 'data-key': 'exp-list' }, ...shown.map(x => entryEl(x, name))) : h('p', { class: 'experiences__none' }, W.experiencesNoMatch)));
  afterMorph(stack, () => refocus(stack, at));
}
