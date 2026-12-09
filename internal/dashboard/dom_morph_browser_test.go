package dashboard

import "testing"

func TestDomMorphCoreUnitAndNegativeControls(t *testing.T) {
	const page = `<!doctype html><html><body>
<div id="stage">
  <div id="root"></div>
</div>
<div id="announce" role="status" aria-live="polite"></div>
<script type="module" src="/__dom_unit.js"></script>
</body></html>`

	const driver = `
import { report } from '/__harness.js';
import { morphHTML, patchChildren, morphElement, markClean } from '/dom.js';
import { renderInto } from '/announce.js';
import { h } from '/util.js';

function watchNoDetach(observeRoot, target, fn) {
  const ancestors = new Set();
  for (let cur = target; cur && cur !== observeRoot; cur = cur.parentNode) ancestors.add(cur);
  const removals = [];
  const readds = [];
  const collect = list => {
    for (const r of list) {
      for (const n of r.removedNodes) {
        if (n === target || ancestors.has(n) || (n.contains && n.contains(target))) removals.push(n.nodeName);
      }
      for (const n of r.addedNodes) {
        if (n === target || (n.contains && n.contains(target))) readds.push(n.nodeName);
      }
    }
  };
  const mo = new MutationObserver(collect);
  mo.observe(observeRoot, { childList: true, subtree: true });
  fn();
  collect(mo.takeRecords());
  mo.disconnect();
  return { removals, readds };
}

(async () => {
  const problems = [];
  const check = (ok, msg) => { if (!ok) problems.push(msg); };
  const stage = document.getElementById('stage');
  const root = document.getElementById('root');

  // 1. Focused <input type="text"> + <textarea> + sibling update (I1, I3, I4).
  morphHTML(root, '<div><input id="t1" type="text" value="srv0"><textarea id="ta1">srvTa0</textarea><span id="sib1">s0</span></div>');
  const t1 = document.getElementById('t1');
  const ta1 = document.getElementById('ta1');
  t1.focus();
  t1.value = 'unsaved-draft';
  t1.dispatchEvent(new Event('input', { bubbles: true }));
  t1.setSelectionRange(7, 7);
  const r1 = watchNoDetach(stage, t1, () => {
    morphHTML(root, '<div><input id="t1" type="text" value="srv1" placeholder="p1"><textarea id="ta1">srvTa1</textarea><span id="sib1">s1</span></div>');
  });
  check(r1.removals.length === 0 && r1.readds.length === 0, '1: focused input detached: ' + JSON.stringify(r1));
  check(document.getElementById('t1') === t1 && document.activeElement === t1, '1: input identity or focus lost');
  check(t1.value === 'unsaved-draft' && t1.selectionStart === 7 && t1.placeholder === 'p1', '1: input draft/caret/attr mismatch');
  check(document.getElementById('sib1').textContent === 's1' && ta1.value === 'srvTa1', '1: clean sibling/textarea did not update');

  // Textarea focused edit + caret preserved.
  ta1.focus();
  ta1.value = 'line1\nline2';
  ta1.dispatchEvent(new Event('input', { bubbles: true }));
  ta1.setSelectionRange(5, 5);
  const r1b = watchNoDetach(stage, ta1, () => {
    morphHTML(root, '<div><input id="t1" type="text" value="srv2"><textarea id="ta1">srvTa2</textarea><span id="sib1">s2</span></div>');
  });
  check(r1b.removals.length === 0 && r1b.readds.length === 0, '1b: textarea detached');
  check(document.activeElement === ta1 && ta1.value === 'line1\nline2' && ta1.selectionStart === 5, '1b: textarea draft/caret lost');
  // Unfocused dirty t1 STILL preserved until markClean!
  check(t1.value === 'unsaved-draft', '1b: unfocused dirty input was overwritten before markClean');

  // 2. Negative control 3: markClean retires dirty so next server value lands, while post-markClean edit stays protected.
  t1.blur();
  markClean(root);
  morphHTML(root, '<div><input id="t1" type="text" value="srv3"><textarea id="ta1">srvTa3</textarea><span id="sib1">s3</span></div>');
  check(t1.value === 'srv3', '2: markClean did not retire dirty input: got ' + t1.value);
  t1.value = 'after-clean';
  t1.dispatchEvent(new Event('input', { bubbles: true }));
  morphHTML(root, '<div><input id="t1" type="text" value="srv4"><textarea id="ta1">srvTa4</textarea><span id="sib1">s4</span></div>');
  check(t1.value === 'after-clean', '2: post-markClean edit was overwritten');

  // 3. Checkbox & radio group dirty preservation.
  morphHTML(root, '<div><input id="cb1" type="checkbox"><input type="radio" name="rg" value="a" checked><input type="radio" name="rg" value="b"></div>');
  const cb1 = document.getElementById('cb1');
  const radA = root.querySelector('input[value="a"]');
  const radB = root.querySelector('input[value="b"]');
  cb1.checked = true;
  cb1.dispatchEvent(new Event('change', { bubbles: true }));
  radB.checked = true;
  radB.dispatchEvent(new Event('change', { bubbles: true }));
  morphHTML(root, '<div><input id="cb1" type="checkbox"><input type="radio" name="rg" value="a" checked><input type="radio" name="rg" value="b"></div>');
  check(cb1.checked === true, '3: dirty checkbox overwritten');
  check(radB.checked === true && radA.checked === false, '3: dirty radio group reverted to radA');

  // 4. <select> & <datalist> I2 zero mutations on unchanged options + in-place option patch + withdrawn option negative control.
  morphHTML(root, '<div><select id="sel1"><option value="">Pick</option><option value="x">X</option><option value="y">Y</option></select><datalist id="dl1"><option value="m1"></option><option value="m2"></option></datalist></div>');
  const sel1 = document.getElementById('sel1');
  const dl1 = document.getElementById('dl1');
  sel1.focus();
  sel1.value = 'x';
  sel1.dispatchEvent(new Event('change', { bubbles: true }));
  let selMut = 0, dlMut = 0;
  const sm = new MutationObserver(rs => { selMut += rs.length; });
  const dm = new MutationObserver(rs => { dlMut += rs.length; });
  sm.observe(sel1, { childList: true, subtree: true, characterData: true });
  dm.observe(dl1, { childList: true, subtree: true, characterData: true });
  const r4 = watchNoDetach(stage, sel1, () => {
    morphHTML(root, '<div><select id="sel1"><option value="">Pick</option><option value="x">X</option><option value="y">Y</option></select><datalist id="dl1"><option value="m1"></option><option value="m2"></option></datalist></div>');
  });
  selMut += sm.takeRecords().length;
  dlMut += dm.takeRecords().length;
  sm.disconnect();
  dm.disconnect();
  check(r4.removals.length === 0 && selMut === 0 && dlMut === 0, '4: unchanged select/datalist mutated: sel=' + selMut + ' dl=' + dlMut);

  // Negative control 4: changing option text MUST update option in place while preserving dirty selection 'x'.
  const r4b = watchNoDetach(stage, sel1, () => {
    morphHTML(root, '<div><select id="sel1"><option value="">Pick</option><option value="y">Y-renamed</option><option value="x">X-renamed</option></select><datalist id="dl1"><option value="m1"></option></datalist></div>');
  });
  check(r4b.removals.length === 0 && sel1.value === 'x', '4b: reordered/renamed options detached select or lost x: ' + sel1.value);
  check([...sel1.options].find(o => o.value === 'y')?.textContent === 'Y-renamed', '4b: option text did not update');

  // Negative control 1: withdrawing selected option 'x' MUST reset select to template value '' and clear dirty!
  morphHTML(root, '<div><select id="sel1"><option value="">Pick</option><option value="y">Y-renamed</option></select></div>');
  check(sel1.value === '', '4c: withdrawn option did not reset select value: got ' + sel1.value);

  // 5. <input type="file"> retains attached FileList with zero detach.
  morphHTML(root, '<div><input id="fi1" type="file"><p id="fsib">v0</p></div>');
  const fi1 = document.getElementById('fi1');
  const dt = new DataTransfer();
  dt.items.add(new File(['payload'], 'secret.age', { type: 'application/octet-stream' }));
  fi1.files = dt.files;
  const r5 = watchNoDetach(stage, fi1, () => {
    morphHTML(root, '<div><input id="fi1" type="file"><p id="fsib">v1</p></div>');
  });
  check(r5.removals.length === 0 && fi1.files.length === 1 && fi1.files[0].name === 'secret.age', '5: file input detached or lost FileList');
  check(document.getElementById('fsib').textContent === 'v1', '5: sibling did not update');

  // 6. <input type="range"> mid-drag preservation + release.
  morphHTML(root, '<div><input id="rng1" type="range" min="0" max="100" value="20"></div>');
  const rng1 = document.getElementById('rng1');
  rng1.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, pointerId: 1 }));
  rng1.value = '80';
  morphHTML(root, '<div><input id="rng1" type="range" min="0" max="100" value="25"></div>');
  check(rng1.value === '80', '6: range clobbered during pointer drag: ' + rng1.value);
  window.dispatchEvent(new PointerEvent('pointerup', { bubbles: true, pointerId: 1 }));
  markClean(root);
  rng1.blur();
  morphHTML(root, '<div><input id="rng1" type="range" min="0" max="100" value="30"></div>');
  check(rng1.value === '30', '6: range did not accept server value after release + markClean: ' + rng1.value);

  // 7. IME composition shield.
  morphHTML(root, '<div><input id="ime1" type="text" value="base"></div>');
  const ime1 = document.getElementById('ime1');
  ime1.dispatchEvent(new Event('compositionstart', { bubbles: true }));
  ime1.value = 'kanji-in-progress';
  morphHTML(root, '<div><input id="ime1" type="text" value="server-overwrite"></div>');
  check(ime1.value === 'kanji-in-progress', '7: IME composition overwritten');
  ime1.dispatchEvent(new Event('compositionend', { bubbles: true }));

  // 8. <details> preserves user-toggled .open unless template open attribute itself transitions.
  morphHTML(root, '<div><details data-unsent><summary>More</summary><p id="dsib">d0</p></details></div>');
  const det = root.querySelector('details[data-unsent]');
  det.open = true;
  const r8 = watchNoDetach(stage, det, () => {
    morphHTML(root, '<div><details data-unsent><summary>More</summary><p id="dsib">d1</p></details></div>');
  });
  check(r8.removals.length === 0 && det.open === true && document.getElementById('dsib').textContent === 'd1', '8: details closed or detached');
  // Explicit server transition (open absent -> open present -> open absent) IS respected.
  morphHTML(root, '<div><details data-unsent open><summary>More</summary><p id="dsib">d2</p></details></div>');
  morphHTML(root, '<div><details data-unsent><summary>More</summary><p id="dsib">d3</p></details></div>');
  check(det.open === false, '8b: explicit template open transition did not close details');

  // 9. SVG namespace preservation + case-sensitive viewBox.
  morphHTML(root, '<div id="svg-wrap"><svg viewBox="0 0 16 16"><circle cx="8" cy="8" r="3"></circle></svg></div>');
  const svg = root.querySelector('svg');
  check(svg && svg.namespaceURI === 'http://www.w3.org/2000/svg' && svg.getAttribute('viewBox') === '0 0 16 16', '9: initial svg namespace/viewBox wrong');
  const r9 = watchNoDetach(stage, svg, () => {
    morphHTML(root, '<div id="svg-wrap"><svg viewBox="0 0 24 24"><circle cx="12" cy="12" r="5"></circle></svg></div>');
  });
  check(r9.removals.length === 0 && svg.namespaceURI === 'http://www.w3.org/2000/svg' && svg.getAttribute('viewBox') === '0 0 24 24' && svg.querySelector('circle').getAttribute('r') === '5', '9: svg update broke namespace/viewBox/circle');

  // 10. Nested ids + unkeyed wrapper carrying keyed control when sibling inserted before it.
  morphHTML(root, '<div id="outer"><div class="wrap"><div id="mid"><input id="inner" type="text" value="v0"></div></div></div>');
  const outer = document.getElementById('outer');
  const inner = document.getElementById('inner');
  inner.focus();
  inner.value = 'typed-nested';
  inner.dispatchEvent(new Event('input', { bubbles: true }));
  const r10 = watchNoDetach(stage, inner, () => {
    morphHTML(root, '<div id="outer"><div class="banner">Inserted before</div><div class="wrap"><div id="mid"><input id="inner" type="text" value="v1"></div></div></div>');
  });
  check(r10.removals.length === 0 && r10.readds.length === 0 && document.getElementById('outer') === outer && document.getElementById('inner') === inner && document.activeElement === inner && inner.value === 'typed-nested',
    '10: nested id / unkeyed wrapper detached on sibling insert: ' + JSON.stringify(r10));

  // 11. Stationary-anchor keyed reordering across tricky permutations (morphHTML + patchChildren).
  const mkRow = (id, label) => {
    const li = document.createElement('li');
    li.setAttribute('data-experience-id', id);
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.textContent = label;
    li.append(btn);
    return li;
  };
  patchChildren(root, document.createElement('ol'));
  const ol = root.querySelector('ol');
  patchChildren(ol, mkRow('a', 'A0'), mkRow('target', 'T0'), mkRow('b', 'B0'), mkRow('c', 'C0'));
  const targetBtn = ol.querySelector('[data-experience-id="target"] button');
  targetBtn.focus();
  const perms = [
    [['b', 'B1'], ['target', 'T1'], ['a', 'A1'], ['c', 'C1']],
    [['target', 'T2'], ['c', 'C2'], ['b', 'B2'], ['a', 'A2']],
    [['new0', 'N0'], ['a', 'A3'], ['c', 'C3'], ['target', 'T3']],
    [['b', 'B4'], ['new1', 'N1'], ['target', 'T4'], ['a', 'A4']],
  ];
  for (let p = 0; p < perms.length; p++) {
    const perm = perms[p];
    const r = watchNoDetach(stage, targetBtn, () => {
      patchChildren(ol, ...perm.map(([id, lbl]) => mkRow(id, lbl)));
    });
    const order = [...ol.children].map(n => n.getAttribute('data-experience-id')).join(',');
    const want = perm.map(([id]) => id).join(',');
    check(r.removals.length === 0 && r.readds.length === 0, '11 perm ' + p + ': stationary anchor detached: ' + JSON.stringify(r));
    check(order === want && document.activeElement === targetBtn && targetBtn.textContent === 'T' + (p + 1),
      '11 perm ' + p + ': order=' + order + ' want=' + want + ' text=' + targetBtn.textContent);
  }

  // 12. Negative control 2: changed key (digest change hm-A:sha1 -> hm-A:sha2) MUST NOT reuse dirty select!
  morphHTML(root, '<section data-held-key="hm-A:sha1"><select data-mail-route="hm-A:sha1"><option value="">Choose</option><option value="alice">Alice</option></select></section>');
  const hmSel = root.querySelector('select');
  hmSel.value = 'alice';
  hmSel.dispatchEvent(new Event('change', { bubbles: true }));
  morphHTML(root, '<section data-held-key="hm-A:sha2"><select data-mail-route="hm-A:sha2"><option value="">Choose</option><option value="alice">Alice</option></select></section>');
  const hmSel2 = root.querySelector('select');
  check(hmSel2 !== hmSel && hmSel2.value === '', '12: digest-changed key reused dirty select: value=' + hmSel2.value);

  // 13. morphElement updates element in place with zero detach (wireNotify pattern).
  morphHTML(root, '<section data-notify-card><input type="checkbox" data-notify-asks><p data-notify-said hidden></p></section>');
  const card = root.querySelector('[data-notify-card]');
  const sw = root.querySelector('[data-notify-asks]');
  sw.focus();
  const r13 = watchNoDetach(stage, sw, () => {
    morphElement(card, '<section data-notify-card><input type="checkbox" data-notify-asks checked><p data-notify-said>Enabled</p></section>');
  });
  check(r13.removals.length === 0 && r13.readds.length === 0 && document.activeElement === sw && root.querySelector('[data-notify-said]').textContent === 'Enabled',
    '13: morphElement detached switch or missed sibling update: ' + JSON.stringify(r13));

  // 14. Negative control 5: genuinely removed active node is removed cleanly (no stale node leaked).
  morphHTML(root, '<div id="gone-wrap"><input id="gone-inp" type="text"></div>');
  const goneInp = document.getElementById('gone-inp');
  goneInp.focus();
  morphHTML(root, '<p id="replaced-msg">Removed</p>');
  check(!goneInp.isConnected && !document.getElementById('gone-inp') && document.getElementById('replaced-msg').textContent === 'Removed',
    '14: removed active control leaked into DOM');

  // 15. renderInto hands over to morphHTML while preserving data-announce diffing + quiet flag.
  const ann = document.getElementById('announce');
  ann.textContent = '';
  renderInto(root, '<div><input id="ri1" type="text" value="a"><p data-announce>Quiet status</p></div>', true);
  check(ann.textContent === '', '15: quiet renderInto announced unexpectedly: ' + ann.textContent);
  const ri1 = document.getElementById('ri1');
  ri1.focus();
  ri1.value = 'typed-ri';
  ri1.dispatchEvent(new Event('input', { bubbles: true }));
  const r15 = watchNoDetach(stage, ri1, () => {
    renderInto(root, '<div><input id="ri1" type="text" value="b"><p data-announce>Quiet status</p><p data-announce>Fresh news</p></div>', false);
  });
  check(r15.removals.length === 0 && ri1.value === 'typed-ri' && document.activeElement === ri1, '15: renderInto detached or clobbered focused input');
  check(ann.textContent.includes('Fresh news') && !ann.textContent.includes('Quiet status'), '15: renderInto announcement diff wrong: ' + ann.textContent);

  // 16. Decision buttons (Confirm / Always / Deny): focused Deny never morphs into Confirm on unchanged redraw,
  // and a changed or withdrawn act removes Deny rather than transferring focus to Confirm.
  const actMarkup = (actID, summary) => '<div class="acts"><div class="act" data-act-card="' + actID + '"><p>' + summary + '</p><div class="savebar">' +
    '<button class="btn" data-act-plugin="org.example.p" data-act-id="' + actID + '" data-act-decision="confirm">Confirm</button> ' +
    '<button class="btn" data-act-plugin="org.example.p" data-act-id="' + actID + '" data-act-decision="always">Always</button> ' +
    '<button class="btn ghost" data-act-plugin="org.example.p" data-act-id="' + actID + '" data-act-decision="deny">Deny</button>' +
    '</div></div></div>';
  renderInto(root, actMarkup('act-1', 'Send mail'), true);
  const deny1 = root.querySelector('[data-act-decision="deny"]');
  deny1.focus();
  const r16a = watchNoDetach(stage, deny1, () => {
    renderInto(root, actMarkup('act-1', 'Send mail'), true);
  });
  check(r16a.removals.length === 0 && r16a.readds.length === 0 && document.activeElement === deny1 &&
    deny1.dataset.actDecision === 'deny' && deny1.dataset.actId === 'act-1' && deny1.textContent === 'Deny',
    '16a: focused Deny changed identity/decision/label on unchanged redraw: ' + JSON.stringify({ r: r16a, dec: deny1.dataset.actDecision, txt: deny1.textContent }));
  // Changed act: old Deny removed, never focused as Confirm on act-2.
  renderInto(root, actMarkup('act-2', 'Delete all'), true);
  const confirm2 = root.querySelector('[data-act-decision="confirm"]');
  check(!deny1.isConnected && document.activeElement !== confirm2 && confirm2.dataset.actId === 'act-2',
    '16b: changed act kept old Deny or transferred focus to Confirm');
  // Withdrawn act: old Deny removed cleanly.
  const deny2 = root.querySelector('[data-act-decision="deny"]');
  deny2.focus();
  renderInto(root, '<div class="acts"></div>', true);
  check(!deny2.isConnected && document.activeElement !== deny2, '16c: withdrawn act left old Deny connected');
  // Unkeyed sibling buttons: focused third button stays third on unchanged redraw (never jumps to first).
  morphHTML(root, '<div><button type="button">First</button><button type="button">Second</button><button type="button">Third</button></div>');
  const btns = [...root.querySelectorAll('button')];
  btns[2].focus();
  const r16d = watchNoDetach(stage, btns[2], () => {
    morphHTML(root, '<div><button type="button">First</button><button type="button">Second</button><button type="button">Third</button></div>');
  });
  check(r16d.removals.length === 0 && document.activeElement === btns[2] && btns[2].textContent === 'Third',
    '16d: unkeyed focused button jumped to first sibling: txt=' + btns[2].textContent);

  // 17. Sorted plugin insertion before an open Manage card keeps active field connected even if positional id shifts.
  const manageRow = (pid, idx) => '<li data-plugin-row="' + pid + '"><div id="manage-' + idx + '" data-manage-of="' + pid + '"><input type="text" data-pset-plugin="' + pid + '" data-pset-key="host" data-pset-type="string" value="orig"></div></li>';
  morphHTML(root, '<ul>' + manageRow('org.example.beta', 0) + '</ul>');
  const betaInput = root.querySelector('[data-manage-of="org.example.beta"] input');
  betaInput.focus();
  betaInput.value = 'typed-host';
  betaInput.dispatchEvent(new Event('input', { bubbles: true }));
  betaInput.setSelectionRange(5, 5);
  const r17 = watchNoDetach(stage, betaInput, () => {
    morphHTML(root, '<ul>' + manageRow('org.example.alpha', 0) + manageRow('org.example.beta', 1) + '</ul>');
  });
  check(r17.removals.length === 0 && r17.readds.length === 0 &&
    root.querySelector('[data-manage-of="org.example.beta"] input') === betaInput &&
    document.activeElement === betaInput && betaInput.value === 'typed-host' && betaInput.selectionStart === 5,
    '17: sorted plugin insertion detached open Manage card input: ' + JSON.stringify(r17));

  // 18. patchChildren updates util.h onclick handlers cleanly without stale closures or duplicate fires.
  const fired = [];
  const mkLogRow = (name, label) => h('div', { 'data-logfile': name },
    h('button', { type: 'button', onclick: () => fired.push(label) }, label));
  patchChildren(root, mkLogRow('app.log', 'first-action'));
  const logBtn = root.querySelector('[data-logfile="app.log"] button');
  logBtn.focus();
  const r18 = watchNoDetach(stage, logBtn, () => {
    patchChildren(root, mkLogRow('app.log', 'second-action'));
  });
  logBtn.click();
  check(r18.removals.length === 0 && document.activeElement === logBtn && logBtn.textContent === 'second-action',
    '18: patchChildren detached button or missed label update');
  check(fired.length === 1 && fired[0] === 'second-action',
    '18: click after patchChildren did not invoke current handler exactly once: ' + JSON.stringify(fired));
  // Removing onclick stops firing without leaving old listener active.
  patchChildren(root, h('div', { 'data-logfile': 'app.log' }, h('button', { type: 'button' }, 'inert')));
  logBtn.click();
  check(fired.length === 1, '18b: removed util.h handler still fired: ' + JSON.stringify(fired));

  if (problems.length === 0) report('OK');
  else report('FAIL: ' + problems.join(' | '));
})().catch(e => report('FAIL: uncaught ' + ((e && e.message) || String(e))));
`
	runPageInEngines(t, page, map[string][]byte{
		"/__dom_unit.js": []byte(driver),
	})
}
