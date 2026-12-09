import { S } from '../../state.js';
import { $, h, fill } from '../../util.js';
import { morphHTML, patchChildren, afterMorph } from '../../dom.js';
import { lastVisit } from '../home/note.js';
import { entriesSince, fieldOf, kindWord } from './record-read.js';
import { relationshipHTML } from './relationships.js';
import W from '../../strings/identity.js';

const MOST = 200, DAY = 86400000;
const WORDS = { 'belief.upsert': 'statement', 'belief.supersede': 'reason', 'experience.create': 'content' };
const wordsOf = row => WORDS[row.type] ? fieldOf(row.head, WORDS[row.type]) : '';

function itemEl(row) {
  const kind = kindWord(row.type, W);
  if (!kind) return null;
  const t = Date.parse(row.time);
  const when = isNaN(t) ? '' : new Date(t).toLocaleString([], { weekday: 'short', day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit' });
  const words = wordsOf(row);
  return h('li', { class: 'between__item', 'data-key': 'between-' + row.seq, 'data-seq': row.seq, 'data-type': row.type },
    h('p', { class: 'between__label' }, kind, when ? ' · ' + when : ''),
    words && h('p', { class: 'between__words' }, words),
    h('a', { class: 'between__open', href: '#/identity/record/' + row.seq }, W.openInRecord));
}

let shown = null;
S.renderBetweenAgain = () => { shown = null; renderBetween(); };
const viewEl = document.getElementById('view-between');
if (viewEl) viewEl.setAttribute('aria-label', W.tabs.between);

export function renderBetween() {
  const stack = $('between-stack');
  if (!stack || S.view !== 'between') return;
  const told = !!S.stats, named = (S.stats && S.stats.name) || '', name = named;
  const { at, seq, known, before } = lastVisit(), head = Number(S.cont && S.cont.ledger_seq) || 0;
  const others = (S.identity && S.identity.relationships) || [];
  const key = JSON.stringify([seq, known, before, head, told, name, others.map(r => r.id + ':' + r.record)]);
  if (shown === key) return;
  shown = key;
  const changes = h('section', { class: 'between__changes', 'data-key': 'between-changes' });
  const parts = [changes];
  if (others.length && told) {
    const othersList = h('div', { class: 'between__others-list', 'data-key': 'between-others-list' });
    morphHTML(othersList, others.map(relationshipHTML).join(''));
    parts.push(h('section', { class: 'between__others', 'data-key': 'between-others', 'aria-labelledby': 'between-others' },
      h('h2', { id: 'between-others', class: 'between__h' }, name ? fill(W.others, { name }) : W.othersUnnamed),
      othersList));
  }
  patchChildren(stack, ...parts);
  afterMorph(stack, () => {
    const liveChanges = stack.querySelector('.between__changes');
    if (!known || !liveChanges) return;
    if (!seq && !before) { if (told) liveChanges.append(h('p', { class: 'between__none' }, name ? fill(W.betweenFirstVisit, { name }) : W.betweenFirstVisitUnnamed)); return; }
    const days = Math.max(0, Math.floor((Date.now() - at) / DAY));
    liveChanges.append(h('h2', { id: 'between-since', class: 'between__h' }, before ? W.sinceFirstMet : fill(W.sinceVisit, { days })));
    liveChanges.setAttribute('aria-labelledby', 'between-since');
    if (!before && head && head <= seq) { liveChanges.append(h('p', { class: 'between__none' }, W.sinceNothing)); return; }
    entriesSince(before ? 0 : seq, MOST).then(({ rows, more }) => {
      const target = stack.querySelector('.between__changes');
      if (shown !== key || !target) return;
      if (!rows.length) { target.append(h('p', { class: 'between__none' }, W.sinceNothing)); return; }
      const said = rows.filter(row => kindWord(row.type, W)), unsaid = rows.length - said.length;
      if (said.length) target.append(h('ol', { class: 'between__list' }, ...said.map(itemEl)));
      if (unsaid) target.append(h('p', { class: 'between__more' }, h('a', { href: '#/identity/record' }, unsaid === 1 ? W.betweenUnsaidOne : fill(W.betweenUnsaid, { n: unsaid.toLocaleString() }))));
      if (more) target.append(h('p', { class: 'between__more' }, h('a', { href: '#/identity/record' }, W.openInRecord)));
    }, err => { const target = stack.querySelector('.between__changes'); if (shown === key && target) { shown = null; target.append(h('p', { class: 'between__none', role: 'alert' }, err.message)); } });
  });
}
