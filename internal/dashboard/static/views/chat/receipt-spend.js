import { signedFetch } from '../../pagekey.js';
import { fill } from '../../util.js';
import { patchChildren } from '../../dom.js';
import W from '../../strings/receipt-spend.js';

const states = new WeakMap();

function usageText(value) {
  if (!value || value.tokens === null) return W.turnSpendUnknown;
  if (!Number.isSafeInteger(value.tokens) || value.tokens < 0 || typeof value.complete !== 'boolean') throw Error();
  if (value.tokens === 1) return value.complete ? W.turnSpendOne : W.turnSpendOneFloor;
  return fill(value.complete ? W.turnSpendExact : W.turnSpendFloor, { n: value.tokens.toLocaleString() });
}

async function read(state) {
  const { box, list, page, ids, source, valid } = state;
  state.request?.abort();
  state.request = null;
  patchChildren(list);
  if (!box.open || !ids.length) return;
  if (!valid) { list.textContent = W.turnSpendUnavailable; return; }
  const request = new AbortController();
  state.request = request;
  list.textContent = W.turnSpendLoading;
  try {
    const lines = [];
    for (let i = 0; i < ids.length; i += 20) {
      const batch = ids.slice(i, i + 20);
      const q = new URLSearchParams({ identity: page.identity, source, incarnation: page.incarnation });
      for (const id of batch) q.append('turn_id', id);
      const response = await signedFetch('/interaction/turn-spend?' + q, {
        credentials: 'same-origin', cache: 'no-store', signal: request.signal,
      });
      if (!response.ok) throw Error();
      const values = await response.json();
      if (!values || typeof values !== 'object' || Array.isArray(values)) throw Error();
      for (const id of batch) {
        const line = document.createElement('li');
        const usage = Object.hasOwn(values, id) ? values[id] : null;
        line.textContent = fill(W.turnSpendLine, { turn: id, usage: usageText(usage) });
        lines.push(line);
      }
    }
    if (state.request === request) patchChildren(list, ...lines);
  } catch (_) {
    if (state.request === request) list.textContent = W.turnSpendUnavailable;
  }
}

export function syncReceiptSpend(el, it, live) {
  const box = el.querySelector('.receipt'), list = el.querySelector('.receipt-spend');
  if (!box || !list) return;
  let state = states.get(box);
  if (!state) {
    state = { box, list };
    states.set(box, state);
  }
  const page = it.items[0]?.anchor.page;
  const valid = !!(page?.identity && page.incarnation && !page.error && !page.stale && !it.conflict);
  const signature = JSON.stringify([it.turns, it.source, valid, live, box.open]);
  if (state.signature === signature && state.page === page) return;
  Object.assign(state, { signature, page, ids: it.turns, source: it.source, valid });
  list.hidden = !it.turns.length;
  read(state);
}
