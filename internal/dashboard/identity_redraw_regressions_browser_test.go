package dashboard

import "testing"

func TestBeliefsQuoteUsesRevisedStatementAfterRedraw(t *testing.T) {
	const page = `<!doctype html><html><body>
<section id="beliefs-view"></section>
<script type="module" src="/__beliefs_quote.js"></script>
</body></html>`

	const driver = `
import { run, assert } from '/__harness.js';
import { S } from '/state.js';
import { renderBeliefs } from '/views/identity/beliefs.js';
import { __quoted } from '/views/identity/page.js';

run(async () => {
  S.stats = { name: 'Mira' };
  S.identity = {
    beliefs: [{ id: 'b-1', statement: 'Old statement text', confidence: 0.7, evidence_count: 1 }],
    retired: [],
  };
  renderBeliefs();
  const row0 = document.querySelector('[data-belief-id="b-1"]');
  const btn0 = row0 && row0.querySelector('.c-belief__quote');
  assert(row0 && btn0, 'missing initial belief row or Quote button');

  S.identity = {
    beliefs: [{ id: 'b-1', statement: 'Revised statement text', confidence: 0.9, evidence_count: 2 }],
    retired: [],
  };
  renderBeliefs();
  const row1 = document.querySelector('[data-belief-id="b-1"]');
  const btn1 = row1 && row1.querySelector('.c-belief__quote');
  assert(row1 === row0 && btn1 === btn0, 'belief row or Quote button was not retained in place');
  assert(row1.querySelector('.c-belief__statement').textContent === 'Revised statement text',
    'displayed statement did not update');

  btn1.click();
  assert(__quoted.length === 1, 'expected exactly 1 quote call, got ' + __quoted.length);
  assert(__quoted[0].includes('Revised statement text') && !__quoted[0].includes('Old statement text'),
    'Quote sent stale words: ' + JSON.stringify(__quoted));
});
`
	runPageInEngines(t, page, map[string][]byte{
		"/__beliefs_quote.js": []byte(driver),
		"/state.js":           []byte(`export const S = { view: 'memory', stats: {}, identity: null, recall: null };`),
		"/ws.js":              []byte(wsRecordingStub),
		"/views/identity/page.js": []byte(`
export const __quoted = [];
export const copyText = async () => true;
export const linkTo = h => h;
export const showAddress = () => {};
export const putInReply = text => { __quoted.push(text); };
export const quoteWords = (prefix, name, text) => prefix.replace('{name}', name || '') + text;
`),
		"/views/identity/beliefs-show.js": []byte(`
export const kept = () => true;
export const rows = () => [];
export const chips = () => null;
export const more = () => null;
export const none = () => '';
`),
		"/views/identity/trail.js": []byte(`
export const openTrail = () => {};
export const trailNow = () => ({ id: '', state: 'loading', trail: null, reason: '' });
export const revisionOf = () => '';
`),
		"/views/memory.js": []byte(`export const recallHTML = t => t;`),
	})
}

func TestWhoWithdrawnPortraitRejectsLateRecordMetadata(t *testing.T) {
	const page = `<!doctype html><html><body>
<div id="identity-stack"></div>
<script type="module" src="/__who_portrait.js"></script>
</body></html>`

	const driver = `
import { run, assert } from '/__harness.js';
import { S } from '/state.js';
import { renderWho } from '/views/identity/who.js';
import { __pending } from '/views/identity/record-read.js';

run(async () => {
  S.view = 'identity';
  S.stats = { name: 'Mira' };
  S.identity = { synthesis: 'Portrait A' };
  renderWho(true);
  assert(__pending.length === 1, 'expected 1 pending record read, got ' + __pending.length);

  // Withdraw portrait before Portrait A's record read resolves.
  S.identity = { synthesis: '' };
  renderWho(false);
  const meta = document.getElementById('who-portrait-meta');
  assert(meta && meta.textContent === '', 'meta should start empty after portrait withdrawal');

  // Now resolve the delayed Portrait A read.
  __pending[0].resolve({
    range_bytes: 4096,
    rows: [{ seq: 42, time: '2026-11-28T12:00:00Z', payload: JSON.stringify({ synthesis_text: 'Portrait A' }) }],
  });
  await new Promise(r => setTimeout(r, 30));

  const metaAfter = document.getElementById('who-portrait-meta');
  assert(metaAfter && metaAfter.textContent === '' && !metaAfter.querySelector('a'),
    'delayed read populated withdrawn portrait metadata: ' + JSON.stringify(metaAfter && metaAfter.innerHTML));
});
`
	runPageInEngines(t, page, map[string][]byte{
		"/__who_portrait.js": []byte(driver),
		"/state.js":          []byte(`export const S = { view: 'identity', stats: {}, identity: null, work: null };`),
		"/views/identity/record-read.js": []byte(`
export const __pending = [];
export function readRecord(params) {
  return new Promise(resolve => { __pending.push({ params, resolve }); });
}
export async function payloadOf(row) { return row.payload; }
`),
		"/views/identity/relationships.js": []byte(`export const approvalHTML = () => '<div></div>';`),
	})
}

func TestWhenDateFilterScopedToOwnGroup(t *testing.T) {
	const page = `<!doctype html><html><body>
<div id="grp1" class="experiences__filters" role="group"></div>
<div id="grp2" class="record__filters" role="group"></div>
<script type="module" src="/__when_scope.js"></script>
</body></html>`

	const driver = `
import { run, assert } from '/__harness.js';
import { SINCE_BIRTH, dateFilter } from '/views/identity/when.js';

run(async () => {
  const W = { filterDate: 'When', last30: '30d', last7: '7d', sinceBirth: 'All', chooseDates: 'Dates', dateFrom: 'From', dateTo: 'To' };
  const f1 = { when: SINCE_BIRTH, from: '', to: '' };
  const f2 = { when: SINCE_BIRTH, from: '', to: '' };
  const g1 = document.getElementById('grp1');
  const g2 = document.getElementById('grp2');
  g1.append(...dateFilter(W, f1, () => {}));
  g2.append(...dateFilter(W, f2, () => {}));

  const d1 = g1.querySelector('.c-filter__dates');
  const d2 = g2.querySelector('.c-filter__dates');
  assert(d1.hidden === true && d2.hidden === true, 'both date boxes should start hidden');

  const sel2 = g2.querySelector('select');
  sel2.value = 'dates';
  sel2.dispatchEvent(new Event('change', { bubbles: true }));

  assert(d2.hidden === false, 'group 2 date box did not open');
  assert(d1.hidden === true, 'changing group 2 opened group 1 date box');
});
`
	runPageInEngines(t, page, map[string][]byte{
		"/__when_scope.js": []byte(driver),
	})
}
