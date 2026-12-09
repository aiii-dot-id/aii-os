package dashboard

import "testing"

func TestPeopleMixedContactMarkClearsIndeterminateOnLineRemoval(t *testing.T) {
	const page = `<!doctype html><html><body>
<div id="settings-stack"></div>
<div id="announce" role="status" aria-live="polite"></div>
<script type="module" src="/__people_mixed.js"></script>
</body></html>`

	const driver = `
import { run, assert } from '/__harness.js';
import { S } from '/state.js';
import { renderSettings } from '/views/settings.js';

run(async () => {
  S.view = 'settings';
  S.stats = { name: 'Mira' };
  S.providersLoaded = true;
  S.providers = [];
  S.config = {
    contacts: [
      { name: 'Alex', channel: 'signal', address: '+111', wake: true, operator: true },
      { name: 'Alex', channel: 'email', address: 'alex@example.com', wake: false, operator: false },
    ],
    plugins: { installed: [] },
    dashboard: { host: '127.0.0.1', port: 8080, tls: false },
  };
  S.openSettings('messages');
  renderSettings();

  const box = key => document.querySelector('input[type="checkbox"][data-contact-field="' + key + '"]');

  // Open mixed contact editor: both marks must start indeterminate and unchecked.
  document.querySelector('[data-contact-edit="0"]').click();
  for (const key of ['wake', 'operator']) {
    const b = box(key);
    assert(b && b.indeterminate === true && b.checked === false,
      'initial mixed ' + key + ' wrong: checked=' + b?.checked + ' ind=' + b?.indeterminate);
  }

  // Case 1: remove the disabled line (index 1) -> remaining line has wake=true, operator=true.
  document.querySelector('[data-contact-remove-line="1"]').click();
  for (const key of ['wake', 'operator']) {
    const b = box(key);
    assert(b && b.indeterminate === false && b.checked === true,
      'removing disabled line left ' + key + ' stale: checked=' + b?.checked + ' ind=' + b?.indeterminate);
  }

  // Cancel and reopen to test the opposite direction.
  document.querySelector('[data-contacts-cancel]').click();
  document.querySelector('[data-contact-edit="0"]').click();
  for (const key of ['wake', 'operator']) {
    const b = box(key);
    assert(b && b.indeterminate === true && b.checked === false,
      'reopened mixed ' + key + ' wrong: checked=' + b?.checked + ' ind=' + b?.indeterminate);
  }

  // Case 2: remove the enabled line (index 0) -> remaining line has wake=false, operator=false.
  document.querySelector('[data-contact-remove-line="0"]').click();
  for (const key of ['wake', 'operator']) {
    const b = box(key);
    assert(b && b.indeterminate === false && b.checked === false,
      'removing enabled line left ' + key + ' stale: checked=' + b?.checked + ' ind=' + b?.indeterminate);
  }

  // Case 3: toggling a box dirty then cancelling and reopening must not shield stale checked state.
  box('operator').checked = true;
  box('operator').dispatchEvent(new Event('change', { bubbles: true }));
  assert(box('operator').checked === true && box('operator').indeterminate === false,
    'toggled operator box did not reflect checked');
  document.querySelector('[data-contacts-cancel]').click();
  document.querySelector('[data-contact-edit="0"]').click();
  assert(box('operator').indeterminate === true && box('operator').checked === false,
    'cancel+reopen left dirty checked state on mixed operator: checked=' + box('operator').checked + ' ind=' + box('operator').indeterminate);
});
`
	runPageInEngines(t, page, map[string][]byte{
		"/__people_mixed.js": []byte(driver),
		"/state.js":          []byte(`export const S = { view: 'settings', stats: {}, config: null, providers: [], providersLoaded: true };`),
		"/ws.js":             []byte(wsRecordingStub),
		"/shell/sheet.js":    []byte(`export const sheet = () => Promise.resolve();`),
		"/shell/router.js":   []byte(`export const route = () => ({ section: 'messages' });`),
		"/say.js":            []byte(`export const spokenAudio = () => ({});`),
		"/overlay.js":        []byte(`export const holdReloadWhile = () => {};`),
	})
}

func TestHomeNoteCitationDisclosureAndQuoteKeepSentenceIdentity(t *testing.T) {
	const page = `<!doctype html><html><body>
<div id="views"></div>
<script type="module" src="/__home_note_cite.js"></script>
</body></html>`

	const driver = `
import { run, assert } from '/__harness.js';
import { S } from '/state.js';
import { __quoted } from '/views/identity/page.js';
import { renderNote } from '/views/home/note-page.js';

run(async () => {
  S.view = 'note'; S.identityLoaded = true;
  S.stats = { name: 'Mira' };
  const writtenAt = '2026-11-28T18:00:00Z';
  S.identity = {
    note: {
      written_at: writtenAt,
      text: 'Sentence A. Sentence B.',
      claims: [
        { sentence: 'Sentence A.', entries: [10] },
        { sentence: 'Sentence B.', entries: [20] },
      ],
    },
  };
  renderNote();

  const wheres = () => [...document.querySelectorAll('li.c-note__source')];
  assert(wheres().length === 2, 'expected 2 initial citations, got ' + wheres().length);
  const bDet = wheres()[1];
  const bQuote = bDet.querySelector('.c-note__quote');
  assert(bDet.textContent.includes('#20') && bQuote, 'missing Sentence B disclosure or Quote button');

  // Focus Sentence B's Quote button.
  bQuote.focus();
  assert(document.activeElement === bQuote, 'Sentence B Quote did not take focus');

  // Insert a new cited sentence X ahead of A and B under the same note.
  S.identity = {
    note: {
      written_at: writtenAt,
      text: 'Sentence X. Sentence A. Sentence B.',
      claims: [
        { sentence: 'Sentence X.', entries: [5] },
        { sentence: 'Sentence A.', entries: [10] },
        { sentence: 'Sentence B.', entries: [20] },
      ],
    },
  };
  renderNote();

  const afterInsert = wheres();
  assert(afterInsert.length === 3, 'expected 3 citations after insert, got ' + afterInsert.length);
  assert(afterInsert[2] === bDet && bDet.textContent.includes('#20'),
    'Sentence B source line lost its identity after inserting Sentence X ahead');
  assert(document.activeElement === bQuote && bDet.contains(bQuote),
    'Sentence B Quote button lost focus or moved out of #20 citation');

  // Clicking the focused Quote button must quote Sentence B, not Sentence A or X.
  document.activeElement.click();
  await new Promise(r => setTimeout(r, 20));
  assert(__quoted.length === 1 && __quoted[0].includes('Sentence B.'),
    'focused Quote button quoted wrong sentence: ' + JSON.stringify(__quoted));

  // Removing Sentence B must detach its disclosure and never hand its open state or focus to X or A.
  S.identity = {
    note: {
      written_at: writtenAt,
      text: 'Sentence X. Sentence A.',
      claims: [
        { sentence: 'Sentence X.', entries: [5] },
        { sentence: 'Sentence A.', entries: [10] },
      ],
    },
  };
  renderNote();

  const afterRemove = wheres();
  assert(afterRemove.length === 2, 'expected 2 citations after removing B, got ' + afterRemove.length);
  assert(!bDet.isConnected && !bQuote.isConnected, 'removed Sentence B source line stayed connected');
  assert(!document.activeElement || !document.activeElement.classList.contains('c-note__quote'),
    'removing Sentence B shifted focus onto another Quote button');
});
`
	runPageInEngines(t, page, map[string][]byte{
		"/__home_note_cite.js":           []byte(driver),
		"/state.js":                      []byte(`export const S = { view: 'chat', stats: {}, identity: null, cont: {} };`),
		"/shell/visit.js":                []byte(`export const arrivalOfThisVisit = () => ({ at: 0, seq: 0 });`),
		"/views/identity/record-read.js": []byte(`export const firstEntryTime = () => Promise.resolve(1);`),
		"/views/identity/page.js": []byte(`
export const __quoted = [];
export const quoteWords = (prefix, name, sentence) => prefix + name + ': ' + sentence;
export const putInReply = text => { __quoted.push(text); };
`),
	})
}

func TestAboutTabsNameUpdateKeepsTablistNodesFocusAndScroll(t *testing.T) {
	const driver = `
import { report, until } from '/__harness.js';
import { S } from '/state.js';

const sockets = window.__sockets;
const statsFrame = name => ({
  type: 'status',
  stats: {
    born: true, name, version: 'test', build: 'test',
    ledger_seq: 9, lifetime_ticks: 1,
    belief_count: 0, intention_count: 0, experience_count: 0, reflection_count: 0,
  },
});

async function run() {
  try {
    await until(() => sockets.length > 0, 4000);
    sockets[0].open();
    sockets[0].say(statsFrame(''));
    await until(() => S.view === 'chat', 4000);

    S.go('identity');
    await until(() => !!document.querySelector('#place-tabs [role="tablist"] [role="tab"]'), 4000);

    const host = document.getElementById('place-tabs');
    const tablist = host.querySelector('[role="tablist"]');
    const tabBtn = tablist.querySelector('[role="tab"][aria-selected="true"]') || tablist.querySelector('[role="tab"]');
    if (!tablist || !tabBtn) { report('FAIL: missing About tablist or tab button'); return; }

    // Ensure the tab strip overflows horizontally so scrollLeft preservation is genuinely exercised.
    if (tablist.scrollWidth <= tablist.clientWidth + 10) {
      tablist.style.maxWidth = '150px';
      tablist.style.overflowX = 'auto';
    }
    if (tablist.scrollWidth <= tablist.clientWidth + 10) {
      report('FAIL: tablist did not overflow horizontally: sw=' + tablist.scrollWidth + ' cw=' + tablist.clientWidth);
      return;
    }

    tabBtn.focus();
    tablist.scrollLeft = Math.min(24, tablist.scrollWidth - tablist.clientWidth);
    const wantScroll = tablist.scrollLeft;
    if (!(wantScroll > 0)) {
      report('FAIL: could not establish non-zero scrollLeft on tablist');
      return;
    }
    if (document.activeElement !== tabBtn) {
      report('FAIL: About tab button did not take focus before name update');
      return;
    }

    const removals = [];
    const mo = new MutationObserver(rs => {
      for (const r of rs) for (const n of r.removedNodes) {
        if (n === tablist || n === tabBtn || (n.contains && (n.contains(tablist) || n.contains(tabBtn)))) {
          removals.push(n.nodeName);
        }
      }
    });
    mo.observe(host, { childList: true, subtree: true });

    const checkAfter = async wantName => {
      sockets[0].say(statsFrame(wantName));
      await until(() => (host.querySelector('[role="tablist"]')?.getAttribute('aria-label') || '').includes(wantName), 3000);
      for (const r of mo.takeRecords()) for (const n of r.removedNodes) {
        if (n === tablist || n === tabBtn || (n.contains && (n.contains(tablist) || n.contains(tabBtn)))) {
          removals.push(n.nodeName);
        }
      }
      if (removals.length > 0) return 'name=' + wantName + ' detached tablist/button: ' + JSON.stringify(removals);
      if (host.querySelector('[role="tablist"]') !== tablist || !tablist.isConnected || !tabBtn.isConnected) {
        return 'name=' + wantName + ' replaced tablist or tab button node';
      }
      if (document.activeElement !== tabBtn) {
        return 'name=' + wantName + ' lost keyboard focus on tab button';
      }
      if (Math.abs(tablist.scrollLeft - wantScroll) > 1) {
        return 'name=' + wantName + ' reset tablist scrollLeft from ' + wantScroll + ' to ' + tablist.scrollLeft;
      }
      return '';
    };

    const err1 = await checkAfter('Mira');
    if (err1) { mo.disconnect(); report('FAIL: ' + err1); return; }
    const err2 = await checkAfter('Lyra');
    mo.disconnect();
    if (err2) { report('FAIL: ' + err2); return; }
    report('OK');
  } catch (e) {
    report('FAIL: ' + ((e && e.message) || e));
  }
}
run();
`
	runRealPageAtSize(t, statusFakeSocketJS, driver, append([]string{"components/tabs/tabs.css"}, homeStyles...), 360, 760)
}

func TestAboutDirectRecordTabRevealsThenKeepsManualScroll(t *testing.T) {
	const driver = `
import { report, until } from '/__harness.js';
import { S } from '/state.js';

const sockets = window.__sockets;
const statsFrame = name => ({
  type: 'status',
  stats: {
    born: true, name, version: 'test', build: 'test',
    ledger_seq: 9, lifetime_ticks: 1,
    belief_count: 0, intention_count: 0, experience_count: 0, reflection_count: 0,
  },
});

async function run() {
  try {
    await until(() => sockets.length > 0, 4000);
    sockets[0].open();
    sockets[0].say(statsFrame(''));
    await until(() => S.view === 'chat', 4000);

    // Direct navigation from chat to About's last tab (Record) on a narrow viewport.
    S.go('record');
    await until(() => !!document.querySelector('#place-tabs [role="tablist"] [data-tab="record"][aria-selected="true"]'), 4000);
    await new Promise(r => requestAnimationFrame(() => requestAnimationFrame(r)));

    const host = document.getElementById('place-tabs');
    const tablist = host.querySelector('[role="tablist"]');
    const recordBtn = tablist.querySelector('[data-tab="record"]');
    if (!tablist || !recordBtn) { report('FAIL: missing tablist or record tab'); return; }
    if (tablist.scrollWidth <= tablist.clientWidth + 10) {
      report('FAIL: narrow viewport tablist did not genuinely overflow: sw=' + tablist.scrollWidth + ' cw=' + tablist.clientWidth);
      return;
    }

    // Without any tap or focus change, Record must already be scrolled into view.
    const lr = tablist.getBoundingClientRect();
    const br = recordBtn.getBoundingClientRect();
    if (!(tablist.scrollLeft > 0) || br.left < lr.left - 1 || br.right > lr.right + 1) {
      report('FAIL: directly opened Record tab is not visible in overflowing tablist: scrollLeft=' + tablist.scrollLeft +
        ' list=[' + lr.left + ',' + lr.right + '] btn=[' + br.left + ',' + br.right + ']');
      return;
    }

    // Manually scroll back toward the start, then deliver a name-only status update:
    // manual scroll position must stay untouched and neither node may detach.
    const manualScroll = Math.max(0, Math.floor(tablist.scrollLeft / 2));
    tablist.scrollLeft = manualScroll;
    const pinnedScroll = tablist.scrollLeft;

    const removals = [];
    const mo = new MutationObserver(rs => {
      for (const r of rs) for (const n of r.removedNodes) {
        if (n === tablist || n === recordBtn || (n.contains && (n.contains(tablist) || n.contains(recordBtn)))) {
          removals.push(n.nodeName);
        }
      }
    });
    mo.observe(host, { childList: true, subtree: true });

    sockets[0].say(statsFrame('Mira'));
    await until(() => (host.querySelector('[role="tablist"]')?.getAttribute('aria-label') || '').includes('Mira'), 3000);
    await new Promise(r => requestAnimationFrame(r));
    for (const r of mo.takeRecords()) for (const n of r.removedNodes) {
      if (n === tablist || n === recordBtn || (n.contains && (n.contains(tablist) || n.contains(recordBtn)))) {
        removals.push(n.nodeName);
      }
    }
    mo.disconnect();

    if (removals.length > 0 || host.querySelector('[role="tablist"]') !== tablist || !recordBtn.isConnected) {
      report('FAIL: name-only update detached or replaced tablist/record button: ' + JSON.stringify(removals));
      return;
    }
    if (Math.abs(tablist.scrollLeft - pinnedScroll) > 1) {
      report('FAIL: name-only update overwrote manual scrollLeft from ' + pinnedScroll + ' to ' + tablist.scrollLeft);
      return;
    }
    report('OK');
  } catch (e) {
    report('FAIL: ' + ((e && e.message) || e));
  }
}
run();
`
	runRealPageAtSize(t, statusFakeSocketJS, driver, append([]string{"components/tabs/tabs.css"}, homeStyles...), 280, 760)
}
