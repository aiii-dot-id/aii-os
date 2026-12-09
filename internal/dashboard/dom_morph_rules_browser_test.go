package dashboard

import "testing"

func TestDomMorphCoreRulesPairingBindingValue(t *testing.T) {
	const page = `<!doctype html><html><body>
<div id="stage">
  <div id="root"></div>
</div>
<script type="module" src="/__dom_rules.js"></script>
</body></html>`

	const driver = `
import { report } from '/__harness.js';
import { morphHTML } from '/dom.js';

function removedDuring(observeRoot, target, fn) {
  const gone = [];
  const mo = new MutationObserver(list => {
    for (const r of list) for (const n of r.removedNodes) if (n === target || (n.contains && n.contains(target))) gone.push(n.nodeName);
  });
  mo.observe(observeRoot, { childList: true, subtree: true });
  fn();
  for (const r of mo.takeRecords()) for (const n of r.removedNodes) if (n === target || (n.contains && n.contains(target))) gone.push(n.nodeName);
  mo.disconnect();
  return gone;
}
const typeInto = (el, v) => { el.value = v; el.dispatchEvent(new Event('input', { bubbles: true })); };
const tick = el => { el.checked = !el.checked; el.dispatchEvent(new Event('change', { bubbles: true })); };

(async () => {
  const problems = [];
  const check = (ok, msg) => { if (!ok) problems.push(msg); };
  const stage = document.getElementById('stage');
  const root = document.getElementById('root');
  const reset = () => { root.textContent = ''; if (document.activeElement && document.activeElement !== document.body) document.activeElement.blur(); };

  // K1: two rows with one effective key (two blank drafts). What the second holds survives a redraw of the same rows.
  reset();
  const twins = '<ul><li data-key="draft"><input class="n" type="text" value=""></li><li data-key="draft"><input class="n" type="text" value=""></li></ul>';
  morphHTML(root, twins);
  let rows = root.querySelectorAll('li');
  const second = rows[1], secondIn = rows[1].querySelector('input');
  typeInto(secondIn, 'second-draft');
  secondIn.blur();
  const k1 = removedDuring(stage, second, () => morphHTML(root, twins));
  rows = root.querySelectorAll('li');
  check(k1.length === 0 && rows[1] === second, 'K1: the second of two same-key rows was removed and made again: ' + JSON.stringify(k1));
  check(rows[1] && rows[1].querySelector('input').value === 'second-draft', 'K1: the second same-key row lost what it held');
  // K2: three twins, the third edited; one twin fewer in the fresh markup keeps the first two in place, in order.
  reset();
  const three = '<ul><li data-key="lv">a</li><li data-key="lv">b</li><li data-key="lv"><input class="n" type="text" value=""></li></ul>';
  morphHTML(root, three);
  rows = root.querySelectorAll('li');
  const [r0, r1] = rows;
  morphHTML(root, '<ul><li data-key="lv">a</li><li data-key="lv">b</li></ul>');
  rows = root.querySelectorAll('li');
  check(rows.length === 2 && rows[0] === r0 && rows[1] === r1, 'K2: same-key rows were not paired first with first, second with second');

  // B1: a ticked checkbox paired by position with one of another address is replaced, and the tick does not cross.
  reset();
  morphHTML(root, '<div><label><input type="checkbox" name="route" value="a@one"> a@one</label></div>');
  const boxA = root.querySelector('input');
  tick(boxA);
  morphHTML(root, '<div><label><input type="checkbox" name="route" value="b@two"> b@two</label></div>');
  const boxNow = root.querySelector('input');
  check(boxNow !== boxA, 'B1: a checkbox whose value changed was morphed, not replaced');
  check(boxNow.value === 'b@two' && !boxNow.checked, 'B1: the tick of a@one crossed to b@two (checked=' + boxNow.checked + ')');
  // B2: a text input paired by position with one of another name is replaced, and the typed text does not cross.
  reset();
  morphHTML(root, '<form><input type="text" name="first" value=""></form>');
  const first = root.querySelector('input');
  typeInto(first, 'Ann');
  first.blur();
  morphHTML(root, '<form><input type="text" name="last" value=""></form>');
  const lastNow = root.querySelector('input');
  check(lastNow !== first, 'B2: a text input whose name changed was morphed, not replaced');
  check(lastNow.name === 'last' && lastNow.value === '', 'B2: the text typed into first crossed to last: ' + JSON.stringify(lastNow.value));
  // B3: a SELECT whose name changed is replaced, and its pick does not cross.
  reset();
  morphHTML(root, '<div><select name="model"><option value="x">x</option><option value="y">y</option></select></div>');
  const selA = root.querySelector('select');
  selA.value = 'y'; selA.dispatchEvent(new Event('change', { bubbles: true }));
  morphHTML(root, '<div><select name="voice"><option value="x">x</option><option value="y">y</option></select></div>');
  const selNow = root.querySelector('select');
  check(selNow !== selA && selNow.value === 'x', 'B3: the pick of model crossed to voice (value=' + selNow.value + ')');
  // B-guard: the same binding is still morphed in place and keeps what it holds.
  reset();
  morphHTML(root, '<div><input type="checkbox" name="route" value="a@one"></div>');
  const same = root.querySelector('input');
  tick(same);
  morphHTML(root, '<div><input type="checkbox" name="route" value="a@one" title="t"></div>');
  check(root.querySelector('input') === same && same.checked && same.title === 't', 'B-guard: a checkbox of the same binding was not kept in place with its tick');

  // V1: a focused text input that was never edited takes the template value, keeps focus and its caret, in place.
  reset();
  morphHTML(root, '<div><input id="v1" type="text" value="srv0"></div>');
  const v1 = document.getElementById('v1');
  v1.focus(); v1.setSelectionRange(2, 2);
  morphHTML(root, '<div><input id="v1" type="text" value="srv1"></div>');
  check(document.getElementById('v1') === v1 && v1.value === 'srv1', 'V1: a focused, unedited input kept a stale value: ' + JSON.stringify(v1.value));
  check(document.activeElement === v1 && v1.selectionStart === 2 && v1.selectionEnd === 2, 'V1: focus or caret not kept (' + v1.selectionStart + ',' + v1.selectionEnd + ')');
  // V2: the same for a textarea.
  reset();
  morphHTML(root, '<div><textarea id="v2">srvA</textarea></div>');
  const v2 = document.getElementById('v2');
  v2.focus(); v2.setSelectionRange(1, 3);
  morphHTML(root, '<div><textarea id="v2">srvB</textarea></div>');
  check(v2.value === 'srvB', 'V2: a focused, unedited textarea kept a stale value: ' + JSON.stringify(v2.value));
  check(document.activeElement === v2 && v2.selectionStart === 1 && v2.selectionEnd === 3, 'V2: focus or selection not kept');
  // V-guard 1: a focused SELECT whose pick moved before its first morph, with no event, is held (a native pick has no event until it ends).
  reset();
  morphHTML(root, '<div><select id="vs"><option value="p">p</option><option value="q">q</option></select></div>');
  const vs = document.getElementById('vs');
  vs.focus(); vs.value = 'q';
  morphHTML(root, '<div><select id="vs"><option value="p" selected>p</option><option value="q">q</option></select></div>');
  check(vs.value === 'q', 'V-guard 1: a focused SELECT lost its pick to the template');
  // V3: a focused SELECT nobody moved follows the page through alpha, beta and alpha, its option nodes untouched.
  reset();
  const sel3 = c => '<div><select id="v3"><option value="alpha"' + (c === 'alpha' ? ' selected' : '') + '>alpha</option><option value="beta"' + (c === 'beta' ? ' selected' : '') + '>beta</option></select></div>';
  morphHTML(root, sel3('alpha'));
  const v3 = document.getElementById('v3'), v3opts = [...v3.options];
  v3.focus();
  for (const want of ['beta', 'alpha']) {
    morphHTML(root, sel3(want));
    check(document.getElementById('v3') === v3 && v3.value === want, 'V3: a focused, untouched SELECT did not follow the page to ' + want + ': ' + v3.value);
  }
  check([...v3.options].every((o, i) => o === v3opts[i]) && document.activeElement === v3, 'V3: its option nodes were replaced or it lost focus');
  // V4: picked, left, acknowledged by the page, focused again untouched: it follows the next frame.
  reset();
  morphHTML(root, sel3('alpha'));
  const v4 = document.getElementById('v3');
  v4.focus(); v4.value = 'beta'; v4.dispatchEvent(new Event('change', { bubbles: true })); v4.blur();
  morphHTML(root, sel3('beta'));
  check(v4.value === 'beta', 'V4: the acknowledged pick was not kept');
  v4.focus();
  morphHTML(root, sel3('alpha'));
  check(v4.value === 'alpha', 'V4: a SELECT focused again after its pick was acknowledged did not follow the page: ' + v4.value);
  // V-guard 2: an edited input keeps its value focused and unfocused.
  reset();
  morphHTML(root, '<div><input id="ve" type="text" value="srv0"></div>');
  const ve = document.getElementById('ve');
  ve.focus(); typeInto(ve, 'mine');
  morphHTML(root, '<div><input id="ve" type="text" value="srv1"></div>');
  check(ve.value === 'mine', 'V-guard 2: an edited, focused input lost its value');
  ve.blur();
  morphHTML(root, '<div><input id="ve" type="text" value="srv2"></div>');
  check(ve.value === 'mine', 'V-guard 2: an edited input lost its value once unfocused');

  if (problems.length === 0) report('OK');
  else report('FAIL: ' + problems.join(' | '));
})().catch(e => report('FAIL: uncaught ' + ((e && e.message) || String(e))));
`
	runPageInEngines(t, page, map[string][]byte{
		"/__dom_rules.js": []byte(driver),
	})
}
