package dashboard

import "testing"

// A BELIEF WHOSE RECORD STATED NO CONFIDENCE READS "NOT STATED", in three
// engines: the row says it, with no number and in no tone of doubt, and its trail's header says the
// same (held()); a stated zero is still doubtful, with its number.
func TestABeliefWithNoStatedConfidenceReadsNotStated(t *testing.T) {
	runPageInEngines(t, componentPage(`
import { run } from '/__harness.js';
import { render, held, capital } from '/components/belief-row/belief-row.js';
run(async (assert) => {
  const row = confidence => render({ belief: { id: 'b', statement: 'Plain words last.', confidence, evidence_count: 2 }, name: 'Mira' });
  const list = document.createElement('ul');
  const none = row(null), missing = row(undefined), zero = row(0);
  list.append(none, missing, zero);
  document.getElementById('root').append(list);
  const said = el => el.querySelector('.c-belief__held').textContent;
  for (const el of [none, missing]) {
    assert(said(el) === 'Not stated · 2 pieces of evidence', 'a belief with no stated confidence says: ' + said(el));
    assert(el.getAttribute('data-tone') === 'unstated', 'a belief with no stated confidence is drawn in the tone ' + el.getAttribute('data-tone'));
  }
  assert(said(zero) === 'Doubtful (0.00) · 2 pieces of evidence' && zero.getAttribute('data-tone') === 'doubtful', 'a stated zero is not doubtful with its number: ' + said(zero));
  assert(capital(held(null)) === 'Not stated', 'the trail\'s word for none is ' + capital(held(null)));
});`, "belief-row"), componentModules(t, "belief-row"))
}

// FIRMLY HELD IS BY A STATED CONFIDENCE ALONE, on the
// real page: About them never shows a belief whose record stated no confidence as firmly held.
// With none stated it says "No belief has a stated confidence."; with some, it lists only those,
// highest first; the way to all of them counts every belief either way.
func TestFirmlyHeldIsByAStatedConfidenceAlone(t *testing.T) {
	record := `{"version":1,"rows":[{"seq":"1","time":"2026-10-02T09:00:00Z","type":"self_model.synthesize","ring":3,"bytes":10,"head":"{}"}],"first_view_bytes":0,"range_bytes":0}`
	for _, c := range []struct{ name, beliefs, want string }{
		{"none stated", `[{ id: 'b1', statement: 'One.' }, { id: 'b2', statement: 'Two.', confidence: null }, { id: 'b3', statement: 'Three.' }]`, `none|All 3 beliefs, and why`},
		{"mixed", `[{ id: 'b1', statement: 'Unscored.' }, { id: 'b2', statement: 'Low.', confidence: 0.2 }, { id: 'b3', statement: 'Zero.', confidence: 0 }, { id: 'b4', statement: 'High.', confidence: 0.9 }]`, `High.|Low.|Zero.|All 4 beliefs, and why`},
		{"all stated", `[{ id: 'b1', statement: 'A.', confidence: 0.5 }, { id: 'b2', statement: 'B.', confidence: 0.95 }, { id: 'b3', statement: 'C.', confidence: 0.7 }, { id: 'b4', statement: 'D.', confidence: 0.1 }]`, `B.|C.|A.|All 4 beliefs, and why`},
		// With no belief held at all the section is not drawn, as before: there is nothing
		// to say firmly or otherwise (no belief is held with or without a stated confidence).
		{"no belief held", `[{ id: 'gone', statement: 'Archived.', confidence: 0.9, status: 'archived' }]`, `absent`},
	} {
		t.Run(c.name, func(t *testing.T) {
			js := `import { report, until } from '/__harness.js';
import { S } from '/state.js';
const W = (await import('/strings/identity.js')).default;
const sockets = window.__sockets;
const tick = () => new Promise(r => setTimeout(r, 40));
async function run() {
  await until(() => sockets.length > 0);
  sockets[0].open(); await tick();
  sockets[0].say({ type: 'status', stats: { born: true, name: 'Mira', version: 'test', build: 'test', ledger_seq: 4, lifetime_ticks: 1, belief_count: 3, intention_count: 0, experience_count: 0, reflection_count: 0 } });
  sockets[0].say({ type: 'continuity', continuity: { mode: 'normal', ledger_seq: 4 } });
  sockets[0].say({ type: 'identity', identity: { beliefs: ` + c.beliefs + `, intentions: [], experiences: [] } });
  S.go('identity'); await until(() => document.querySelector('.who'), 5000);
  if (` + "`" + c.want + "`" + ` === 'absent') { await tick(); report(document.querySelector('[aria-labelledby="who-firm"]') ? 'FAIL: firmly held is drawn with no belief held' : 'OK'); return; }
  await until(() => document.querySelector('[aria-labelledby="who-firm"]'), 5000);
  const firm = document.querySelector('[aria-labelledby="who-firm"]');
  const listed = [...firm.querySelectorAll('li')].map(li => li.textContent);
  const none = firm.querySelector('.who__none');
  const got = (none ? (none.textContent === W.noneStated ? ['none'] : ['said ' + none.textContent]) : listed).concat([firm.querySelector('a[href="#/identity/beliefs"]')?.textContent]).join('|');
  report(got === ` + "`" + c.want + "`" + ` ? 'OK' : 'FAIL: firmly held shows ' + got + ', want ` + c.want + `');
}
run().catch(e => report('FAIL: the run stopped: ' + ((e && e.message) || e)));
`
			runRealPageServing(t, statusFakeSocketJS, js, append([]string{"views/identity/who.css", "components/tabs/tabs.css"}, homeStyles...), map[string][]byte{"/record": []byte(record)})
		})
	}
}
