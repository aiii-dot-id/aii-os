import { S } from '../../state.js';
import { $, h, fill } from '../../util.js';
import { patchChildren } from '../../dom.js';
import { arrivalOfThisVisit } from '../../shell/visit.js';
import { firstEntryTime } from '../identity/record-read.js';
import W from '../../strings/home.js';

const arrival = arrivalOfThisVisit();
let seqKept = false;
function rememberThisVisit() {
  try {
    if (!rememberThisVisit.at) { localStorage.setItem('aii.lastSeenAt', String(Date.now())); rememberThisVisit.at = true; }
    const seq = S.cont && S.cont.ledger_seq;
    if (seq && !seqKept) { localStorage.setItem('aii.lastSeenSeq', String(seq)); seqKept = true; }
  } catch (err) { }
}

let born = 0;
const bornRead = () => { if (S.view === 'chat') renderHome(); S.renderBetweenAgain?.(); };
firstEntryTime().then(t => { born = t; bornRead(); }, () => { born = -1; bornRead(); });
const visit = () => !born ? { at: 0, seq: 0, known: false } : born > 0 && arrival.at && arrival.at < born ? { at: 0, seq: 0, known: true, before: true } : { ...arrival, known: true };

export const lastVisit = visit;

function head() {
  let el = $('chat-head');
  if (el) return el;
  const view = $('view-chat'), body = view && view.querySelector(':scope > .chat-body');
  if (!body) return null;
  el = h('div', { class: 'chat-head', id: 'chat-head' },
    h('div', { class: 'chat-head__slot', id: 'chat-note' }));
  view.insertBefore(el, body);
  return el;
}

export function renderHome() {
  if (!head()) return;
  rememberThisVisit();
  const kept = S.identity && S.identity.note, slot = $('chat-note');
  const name = (S.stats && S.stats.name) || '';
  if (kept && kept.text) {
    const label = name ? fill(W.noteLabel, { name }) : W.noteLabelUnnamed;
    let link = slot.querySelector(':scope > a.chat-head__note-link');
    if (!link) {
      link = h('a', { class: 'chat-head__note-link', href: '#/note' }, label);
      patchChildren(slot, link);
    } else if (link.textContent !== label) {
      link.textContent = label;
    }
  } else if (slot.firstChild) {
    patchChildren(slot);
  }
}
