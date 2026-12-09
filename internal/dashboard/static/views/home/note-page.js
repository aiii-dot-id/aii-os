import { S } from '../../state.js';
import { $, h, fill } from '../../util.js';
import { patchChildren } from '../../dom.js';
import * as note from '../../components/note/note.js';
import W from '../../strings/home.js';
import WI from '../../strings/identity.js';
import WC from '../../strings/chat.js';

const quoteOf = (sentence, name) => name && sentence ? {
  label: fill(WI.quoteTo, { name }), title: fill(WI.quoteToHint, { name }),
  onQuote: () => import('../identity/page.js').then(m => m.putInReply(m.quoteWords(WC.quotePrefix, name, sentence))),
} : null;

function noteProps(n, name) {
  const taken = [];
  for (const c of n.claims || []) {
    if (!c.sentence) continue;
    let first = null, free = null;
    for (let at = n.text.indexOf(c.sentence); at >= 0 && !free; at = n.text.indexOf(c.sentence, at + 1)) {
      const end = at + c.sentence.length, held = taken.find(t => at < t.end && end > t.start);
      if (!held) free = { start: at, end, outcomes: [] };
      else first ||= held;
    }
    const t = free || first;
    if (!t) continue;
    if (free) taken.push(free);
    for (const o of c.outcomes || []) if (!t.outcomes.includes(o)) t.outcomes.push(o);
  }
  taken.sort((a, b) => a.start - b.start);
  const home = new Map();
  const outcomeByID = new Map();
  for (const o of n.not_succeeded || []) {
    outcomeByID.set(o.id, o);
    const t = taken.find(t => t.outcomes.includes(o.id));
    if (t) (home.get(t) || home.set(t, []).get(t)).push(o);
  }

  const claimGroups = [];
  for (let idx = 0; idx < (n.claims || []).length; idx++) {
    const c = n.claims[idx];
    if (!c || !c.sentence) continue;
    const firstAt = n.text.indexOf(c.sentence);
    if (firstAt < 0) continue;
    const entries = c.entries || [];
    const outcomes = c.outcomes || [];
    if (!entries.length && !outcomes.length) continue;
    let freeAt = -1;
    for (let pos = firstAt; pos >= 0; pos = n.text.indexOf(c.sentence, pos + 1)) {
      if (!claimGroups.some(g => g.sentence === c.sentence && g.start === pos)) { freeAt = pos; break; }
    }
    let g;
    if (freeAt >= 0) {
      g = { start: freeAt, order: idx, sentence: c.sentence, entries: [], outcomes: [] };
      claimGroups.push(g);
    } else {
      g = claimGroups.find(g => g.sentence === c.sentence && g.start === firstAt);
    }
    for (const e of entries) if (!g.entries.includes(e)) g.entries.push(e);
    for (const o of outcomes) if (!g.outcomes.includes(o)) g.outcomes.push(o);
  }
  claimGroups.sort((a, b) => (a.start - b.start) || (a.order - b.order));
  const sources = claimGroups.map(g => ({
    sentence: g.sentence,
    links: g.entries.map(e => ({ href: '#/identity/record/' + e, text: '#' + e })),
    outcomes: g.outcomes.map(oid => {
      const o = outcomeByID.get(oid);
      return o ? fill(W.noteSourceOutcome, { summary: o.summary, outcome: o.outcome }) : fill(W.noteSourceOutcomeID, { id: oid });
    }),
    quote: g.entries.length ? quoteOf(g.sentence.trim(), name) : null,
  }));

  const at = iso => { const t = Date.parse(iso || ''); return isNaN(t) ? '' : new Date(t).toLocaleString([], { weekday: 'short', hour: 'numeric', minute: '2-digit' }); };
  const from = Date.parse(n.window_from || '');
  const when = isNaN(from) || Date.now() - from <= 25 * 3600000 ? W.noteSinceYesterday
    : new Date(from).toLocaleString([], { weekday: 'long', day: 'numeric', month: 'long', hour: 'numeric', minute: '2-digit' });
  const line = (o, words) => fill(words, { summary: o.summary, outcome: o.outcome, time: at(o.at), when });
  const segments = [];
  let cursor = 0;
  for (const t of taken) {
    segments.push({ text: n.text.slice(cursor, t.end), notes: (home.get(t) || []).map(o => line(o, W.noteNotDone)) });
    cursor = t.end;
  }
  if (cursor < n.text.length) segments.push({ text: n.text.slice(cursor), notes: [] });
  for (let i = 1; i < segments.length; i++) {
    const lead = /^\s+/.exec(segments[i].text);
    if (lead) { segments[i - 1].text += lead[0]; segments[i].text = segments[i].text.slice(lead[0].length); }
  }
  const placed = new Set([...home.values()].flat());
  const after = (n.not_succeeded || []).filter(o => !placed.has(o)).map(o => line(o, W.noteNotDoneAfter));
  if (n.not_succeeded_beyond) after.push(fill(W.noteNotDoneMoreBeyond, { n: n.not_succeeded_more || 0 }));
  else if (n.not_succeeded_more) after.push(n.not_succeeded_more === 1 ? W.noteNotDoneMoreOne : fill(W.noteNotDoneMore, { n: n.not_succeeded_more }));
  if (n.not_succeeded_unread) after.push(fill(W.noteNotDoneUnread, { reason: n.not_succeeded_unread, when }));
  if (n.unchecked) after.push(n.unchecked === 1 ? W.noteUncheckedOne : fill(W.noteUnchecked, { n: n.unchecked }));
  const t = Date.parse(n.written_at || ''), d = new Date(t), time = isNaN(t) ? '' : d.toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' });
  const day = time && d.toDateString() !== new Date().toDateString() ? d.toLocaleDateString([], { weekday: 'long', month: 'long', day: 'numeric' }) : '';
  return {
    state: 'note',
    label: name ? fill(W.noteLabel, { name }) : W.noteLabelUnnamed,
    segments,
    where: sources.length ? { label: W.whereFrom, items: sources } : null,
    after,
    footer: time && name ? fill(day ? W.noteWrittenOn : W.noteWrittenAt, { name, time, day }) + ' ' + W.noteLinksHint : W.noteLinksHint,
  };
}

function stack() {
  let el = $('note-stack');
  if (el) return el;
  let view = $('view-note');
  if (!view) {
    const host = $('views');
    if (!host) return null;
    view = h('section', { class: 'view', id: 'view-note' });
    host.appendChild(view);
  }
  el = h('div', { class: 'stack', id: 'note-stack' });
  patchChildren(view, el);
  return el;
}

export function renderNote() {
  const host = stack();
  if (!host) return;
  const kept = S.identity && S.identity.note;
  const name = (S.stats && S.stats.name) || '';
  const label = name ? fill(W.noteLabel, { name }) : W.noteLabelUnnamed;
  let props;
  if (S.identityError) {
    props = { state: 'error', label, text: fill(W.noteReadFailed, { reason: S.identityError }) };
  } else if (!S.identityLoaded && !(kept && kept.text)) {
    props = { state: 'loading', label, text: W.noteLoading };
  } else if (kept && kept.text) {
    props = noteProps(kept, name);
  } else {
    props = { state: 'none', label, text: name ? fill(W.noteNone, { name }) : W.noteNoneUnnamed };
  }
  let wrap = host.querySelector(':scope > .note-page');
  if (!wrap) {
    wrap = h('div', { class: 'note-page' },
      h('a', { class: 'note-page__back', href: '#/chat' }, W.noteBackToChat),
      note.render(props));
    patchChildren(host, wrap);
    return;
  }
  note.update(wrap.querySelector(':scope > .c-note'), props);
}

S.renderNote = renderNote;
