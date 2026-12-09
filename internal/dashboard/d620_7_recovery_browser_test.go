package dashboard

import "testing"

const d6207RecoveryPage = `<!doctype html>
<div class="app"><div class="stack" id="plugins-stack"></div></div>
<script type="module">
import { assert, run } from './__harness.js';
import { S } from './state.js';
import { renderPlugins, rejectPluginAction } from './views/plugins.js';
import { frames } from './ws.js';

run(() => {
  const remedy = 'Install a corrected release.';
  const summary = 'plugin aiii.voice 0.1.0-beta.12: register refused: pattern length 1025 exceeds limit of 1024 bytes. ' + remedy + ' (tool speak: 1025 bytes); AND its cleanup did not complete: socket busy';
  const targetSHA = 'sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa';
  const fromSHA = 'sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb';

  // 1. Refused canonical slot with compatible successor + full refusal details (stage/class/cause/remedy/evidence/cleanup).
  // 2. Refused canonical slot with NO successor (incompatible host/OS or unknown version).
  // 3. Hand-placed custom-directory refused slot (manual recovery, no Update, no Uninstall, no stored-kept Uninstall hint).
  // 4. Recovered native successor awaiting bound Start.
  S.config = { plugins: {
    autoload: 'T1', skips: [],
    stored: [
      { id: 'aiii.voice', memories: 3, replaced: 0, keys: 1 },
      { id: 'aiii.custom', memories: 2, replaced: 0, keys: 0 },
    ],
    catalog: [
      {
        id: 'aiii.voice', title: 'Voice', version: '0.1.0-beta.13', tier: 'T3',
        available: true, installed: false, update_available: true, build: 'system',
        target_sha256: targetSHA, from_sha256: fromSHA,
        pending: 'refused', pending_text: summary,
      },
      {
        id: 'aiii.noup', title: 'No Successor', version: '0.2.0', tier: 'T3',
        available: false, installed: false, update_available: false,
        requires: 'needs Linux 99.0 or newer (this is 12.0)',
        pending: 'refused', pending_text: 'plugin aiii.noup : verify refused: bad archive. ' + remedy,
      },
      {
        id: 'aiii.custom', title: 'Custom Dir', version: '2.0.0', tier: 'T3',
        available: true, installed: false, update_available: false, build: 'portable',
        pending: 'refused', pending_text: 'plugin aiii.custom 1.0.0: register refused: bad schema. ' + remedy,
        package_dir: 'plugins/custom-voice', manual_recovery: true,
      },
      {
        id: 'aiii.ready', title: 'Recovered Native', version: '0.1.0-beta.13', tier: 'T3',
        available: true, installed: false, build: 'system',
        pending: 'unstarted', pending_text: 'Runs as a native program; signed for fs.private. Not started yet: press Start when you have read this.',
        start_version: '0.1.0-beta.13', start_sha256: targetSHA,
      },
      {
        id: 'aiii.faultup', title: 'Fault With Successor', version: '0.1.0-beta.14', tier: 'T3',
        available: true, installed: false, update_available: true, build: 'portable',
        target_sha256: targetSHA, from_sha256: fromSHA,
        pending: 'refused', pending_text: 'plugin aiii.faultup 0.1.0-beta.13: register refused: duplicate tool name',
      },
      {
        id: 'aiii.customlimit', title: 'Custom Host Limit', version: '2.0.0', tier: 'T3',
        available: true, installed: false, update_available: false, build: 'portable',
        pending: 'refused', pending_text: 'plugin aiii.customlimit 1.0.0: register refused: pattern over host limit',
        package_dir: 'plugins/custom-limit', manual_recovery: true,
      },
      {
        id: 'aiii.retryup', title: 'Retryable With Successor', version: '0.2.0', tier: 'T3',
        available: true, installed: false, update_available: true, build: 'portable',
        target_sha256: targetSHA, from_sha256: fromSHA,
        pending: 'refused', pending_text: 'plugin aiii.retryup 0.1.0: register refused: argument schema over configured bound',
      },
    ],
    pending: [
      {
        id: 'aiii.voice', version: '0.1.0-beta.12', phase: 'refused', summary: summary,
        update_version: '0.1.0-beta.13', update_build: 'system',
        target_sha256: targetSHA, from_sha256: fromSHA,
        refusal: {
          stage: 'register', class: 'permanent',
          cause: 'pattern length 1025 exceeds limit of 1024 bytes',
          remedy: remedy, evidence: 'tool speak: 1025 bytes', cleanup: 'socket busy',
          wakes_on: ['package'], host_limit: true,
        },
      },
      {
        id: 'aiii.noup', version: '', phase: 'refused',
        summary: 'plugin aiii.noup : verify refused: bad archive. ' + remedy,
        refusal: { stage: 'verify', class: 'permanent', cause: 'bad archive', remedy: remedy },
      },
      {
        id: 'aiii.custom', version: '1.0.0', phase: 'refused',
        summary: 'plugin aiii.custom 1.0.0: register refused: bad schema. ' + remedy,
        package_dir: 'plugins/custom-voice', manual_recovery: true,
        refusal: { stage: 'register', class: 'permanent', cause: 'bad schema', remedy: remedy },
      },
      {
        id: 'aiii.ready', version: '0.1.0-beta.13', phase: 'unstarted',
        summary: 'Runs as a native program; signed for fs.private. Not started yet: press Start when you have read this.',
        start_sha256: targetSHA,
      },
      {
        id: 'aiii.faultup', version: '0.1.0-beta.13', phase: 'refused',
        summary: 'plugin aiii.faultup 0.1.0-beta.13: register refused: duplicate tool name',
        update_version: '0.1.0-beta.14', update_build: 'portable',
        target_sha256: targetSHA, from_sha256: fromSHA,
        refusal: {
          stage: 'register', class: 'permanent', cause: 'duplicate tool name',
          remedy: remedy, wakes_on: ['package'], package_fault: true,
        },
      },
      {
        id: 'aiii.customlimit', version: '1.0.0', phase: 'refused',
        summary: 'plugin aiii.customlimit 1.0.0: register refused: pattern over host limit',
        package_dir: 'plugins/custom-limit', manual_recovery: true,
        refusal: {
          stage: 'register', class: 'permanent', cause: 'pattern over host limit',
          remedy: remedy, wakes_on: ['package'], host_limit: true,
        },
      },
      {
        id: 'aiii.retryup', version: '0.1.0', phase: 'refused',
        summary: 'plugin aiii.retryup 0.1.0: register refused: argument schema over configured bound',
        update_version: '0.2.0', update_build: 'portable',
        target_sha256: targetSHA, from_sha256: fromSHA,
        refusal: {
          stage: 'register', class: 'permanent', cause: 'argument schema over configured bound',
          remedy: 'Raise plugins.runtime.max_input_schema_bytes or install a smaller release.',
          wakes_on: ['package', 'config'],
        },
      },
    ],
    installed: [],
  } };
  renderPlugins();
  const st = document.getElementById('plugins-stack');

  // --- Scenario 1: aiii.voice (refused + successor + single Remedy + Cleanup) ---
  const voiceCard = st.querySelector('[data-pending="aiii.voice"]');
  const voiceRow = st.querySelector('[data-entry="aiii.voice"]');
  assert(voiceCard !== null && voiceRow !== null, 'voice card or row missing');
  const voiceRemedyCount = voiceCard.textContent.split(remedy).length - 1;
  assert(voiceRemedyCount === 1, 'voice card Remedy count=' + voiceRemedyCount + ' want 1; text=' + voiceCard.textContent);
  assert(voiceCard.textContent.includes('pattern length 1025 exceeds limit of 1024 bytes'), 'cause missing');
  assert(voiceCard.textContent.includes('permanent at register'), 'class/stage missing');
  assert(voiceCard.textContent.includes('tool speak: 1025 bytes'), 'evidence missing');
  assert(voiceCard.querySelector('[data-refusal-cleanup]').textContent.includes('socket busy'), 'cleanup missing');
  assert(voiceCard.textContent.includes('update to 0.1.0-beta.13'), 'card update chip missing');
  assert(voiceCard.textContent.includes('A release that fits, or a host with a larger limit, gets past it.'), 'voice host_limit note missing');

  const updateIn = where => st.querySelector(where + ' [data-plugin="install:aiii.voice"]');
  const cardUpdate = () => updateIn('[data-pending="aiii.voice"]');
  const rowUpdate = () => updateIn('[data-entry="aiii.voice"]');
  assert(cardUpdate() !== null && cardUpdate().textContent === 'Update', 'card Update button missing');
  assert(rowUpdate() !== null && rowUpdate().textContent === 'Update', 'row Update button missing');
  assert(voiceCard.querySelector('[data-plugin="retry:aiii.voice"]') === null, 'host_limit voice card must omit Try again');
  assert(voiceCard.querySelector('[data-plugin="uninstall:aiii.voice"]') !== null, 'card Uninstall missing');
  assert(voiceRow.querySelector('[data-plugin="retry:aiii.voice"]') === null, 'host_limit voice row must omit Try again');
  assert(voiceRow.querySelector('[data-plugin="uninstall:aiii.voice"]') !== null, 'row Uninstall missing');

  // Pressing Update sends the exact archive-bound payload, and both drawings of
  // it show the same press: disabled, in the factory's own busy words. The press
  // redraws, and so does the refusal, so every button read here is made again
  // after the drawing rather than held from before it.
  cardUpdate().click();
  assert(frames.length === 1, 'expected 1 frame, got ' + frames.length);
  const f1 = frames[0];
  assert(f1.type === 'plugin' && f1.plugin.action === 'install' && f1.plugin.id === 'aiii.voice' &&
    f1.plugin.target_version === '0.1.0-beta.13' && f1.plugin.target_sha256 === targetSHA && f1.plugin.from_sha256 === fromSHA,
    'card Update frame wrong: ' + JSON.stringify(f1));
  assert(cardUpdate() !== null && cardUpdate().disabled, 'card Update not disabled after the press');
  assert(cardUpdate().textContent === 'Installing…', 'card Update label=' + cardUpdate().textContent + ' want Installing…');
  assert(rowUpdate() !== null && rowUpdate().disabled, 'row Update not disabled after the card press');
  assert(rowUpdate().textContent === 'Installing…', 'row Update label=' + rowUpdate().textContent + ' want Installing…');
  rowUpdate().click();
  assert(frames.length === 1, 'a second press while the request was out sent a frame: ' + frames.length);
  assert(rejectPluginAction(f1.request_id) === true, 'rejectPluginAction did not take the refusal');
  assert(cardUpdate() !== null && !cardUpdate().disabled && cardUpdate().textContent === 'Update', 'card Update not restored after the refusal');
  assert(rowUpdate() !== null && !rowUpdate().disabled && rowUpdate().textContent === 'Update', 'row Update not restored after the refusal');

  rowUpdate().click();
  assert(frames.length === 2, 'expected 2 frames, got ' + frames.length);
  const f2 = frames[1];
  assert(f2.plugin.action === 'install' && f2.plugin.id === 'aiii.voice' &&
    f2.plugin.target_version === '0.1.0-beta.13' && f2.plugin.target_sha256 === targetSHA && f2.plugin.from_sha256 === fromSHA,
    'row Update frame wrong: ' + JSON.stringify(f2));
  // Both drawings must show the row press, and f1's refusal arriving now is the
  // discriminating case: f2 is still out, so a handler that gave back whichever
  // request was active would take it. Only an id comparison leaves f2 alone.
  assert(cardUpdate() !== null && cardUpdate().disabled && cardUpdate().textContent === 'Installing…', 'the card drawing must show the row press too');
  assert(rowUpdate() !== null && rowUpdate().disabled && rowUpdate().textContent === 'Installing…', 'the row drawing must show its own press');
  assert(rejectPluginAction(f1.request_id) === false, 'a stale refusal gave back the press that was still out');
  assert(frames.length === 2, 'a stale refusal sent a frame: ' + frames.length);
  assert(cardUpdate() !== null && cardUpdate().disabled && cardUpdate().textContent === 'Installing…', 'a stale refusal restored the card');
  assert(rowUpdate() !== null && rowUpdate().disabled && rowUpdate().textContent === 'Installing…', 'a stale refusal restored the row');
  assert(rejectPluginAction(f2.request_id) === true, 'rejectPluginAction did not take the current refusal');
  assert(cardUpdate() !== null && !cardUpdate().disabled && cardUpdate().textContent === 'Update', 'card Update not restored after the current refusal');
  assert(rowUpdate() !== null && !rowUpdate().disabled && rowUpdate().textContent === 'Update', 'row Update not restored after the current refusal');

  // --- Scenario 2: aiii.noup (no successor / unknown version / incompatible requires) ---
  const noupCard = st.querySelector('[data-pending="aiii.noup"]');
  const noupRow = st.querySelector('[data-entry="aiii.noup"]');
  assert(noupCard.textContent.split(remedy).length - 1 === 1, 'noup card Remedy count != 1');
  assert(noupCard.querySelector('[data-plugin="install:aiii.noup"]') === null, 'noup card must omit Update');
  assert(noupRow.querySelector('[data-plugin="install:aiii.noup"]') === null, 'noup row must omit Update');
  assert(noupCard.querySelector('[data-plugin="retry:aiii.noup"]') !== null && noupCard.querySelector('[data-plugin="uninstall:aiii.noup"]') !== null, 'noup card must keep Try again and Uninstall');
  assert(noupRow.textContent.includes('needs Linux 99.0 or newer'), 'noup row must show requires chip');

  // --- Scenario 3: aiii.custom (hand-placed custom directory) ---
  const custCard = st.querySelector('[data-pending="aiii.custom"]');
  const custRow = st.querySelector('[data-entry="aiii.custom"]');
  assert(custCard.querySelector('[data-manual-recovery]').textContent.includes('plugins/custom-voice'), 'custom card missing actual dir');
  assert(custRow.querySelector('[data-manual-recovery]').textContent.includes('plugins/custom-voice'), 'custom row missing actual dir');
  assert(custCard.querySelector('[data-plugin="install:aiii.custom"]') === null && custCard.querySelector('[data-plugin="uninstall:aiii.custom"]') === null, 'custom card must omit Update and Uninstall');
  assert(custRow.querySelector('[data-plugin="install:aiii.custom"]') === null && custRow.querySelector('[data-plugin="uninstall:aiii.custom"]') === null, 'custom row must omit Update and Uninstall');
  assert(custRow.querySelector('[data-stored-kept="aiii.custom"]') === null, 'custom row must omit stored-kept Uninstall hint');
  assert(custCard.querySelector('[data-plugin="retry:aiii.custom"]') !== null && custRow.querySelector('[data-plugin="retry:aiii.custom"]') !== null, 'custom slot keeps Try again');

  // --- Scenario 4: aiii.ready (recovered native successor bound Start from BOTH card and catalog row) ---
  const readyCard = st.querySelector('[data-pending="aiii.ready"]');
  const startBtn = readyCard.querySelector('[data-plugin-start="aiii.ready"]');
  assert(startBtn !== null, 'ready native card Start button missing');
  startBtn.click();
  assert(frames.length === 3, 'expected 3 frames');
  const f3 = frames[2];
  assert(f3.type === 'plugin' && f3.plugin.action === 'start' && f3.plugin.id === 'aiii.ready' &&
    f3.plugin.target_version === '0.1.0-beta.13' && f3.plugin.target_sha256 === targetSHA,
    'card bound Start frame wrong: ' + JSON.stringify(f3));
  S.pluginStartAnswered(f3.request_id);
  renderPlugins();
  const readyRow = st.querySelector('[data-entry="aiii.ready"]');
  const rowStartBtn = readyRow && readyRow.querySelector('[data-plugin-start="aiii.ready"]');
  assert(rowStartBtn !== null, 'ready native catalog row Start button missing');
  rowStartBtn.click();
  assert(frames.length === 4, 'expected 4 frames');
  const f4 = frames[3];
  assert(f4.type === 'plugin' && f4.plugin.action === 'start' && f4.plugin.id === 'aiii.ready' &&
    f4.plugin.target_version === '0.1.0-beta.13' && f4.plugin.target_sha256 === targetSHA,
    'catalog row bound Start frame wrong: ' + JSON.stringify(f4));

  // --- Scenario 5: package_fault + catalog successor omits Try again, keeps bound Update & Uninstall ---
  const faultCard = st.querySelector('[data-pending="aiii.faultup"]');
  const faultRow = st.querySelector('[data-entry="aiii.faultup"]');
  assert(faultCard !== null && faultRow !== null, 'faultup card or row missing');
  assert(faultCard.textContent.includes('Only a corrected release gets past it.'), 'faultup card missing package_fault note: ' + faultCard.textContent);
  assert(faultCard.querySelector('[data-plugin="retry:aiii.faultup"]') === null, 'faultup card must omit Try again');
  assert(faultRow.querySelector('[data-plugin="retry:aiii.faultup"]') === null, 'faultup row must omit Try again');
  assert(faultCard.querySelector('[data-plugin="install:aiii.faultup"]') !== null, 'faultup card must keep Update');
  assert(faultRow.querySelector('[data-plugin="install:aiii.faultup"]') !== null, 'faultup row must keep Update');
  assert(faultCard.querySelector('[data-plugin="uninstall:aiii.faultup"]') !== null, 'faultup card must keep Uninstall');
  assert(faultRow.querySelector('[data-plugin="uninstall:aiii.faultup"]') !== null, 'faultup row must keep Uninstall');

  // --- Scenario 6: manual_recovery + host_limit omits Try again, Update, Uninstall, and empty savebar ---
  const clCard = st.querySelector('[data-pending="aiii.customlimit"]');
  const clRow = st.querySelector('[data-entry="aiii.customlimit"]');
  assert(clCard !== null && clRow !== null, 'customlimit card or row missing');
  assert(clCard.querySelector('[data-manual-recovery]').textContent.includes('plugins/custom-limit'), 'customlimit card missing manual dir');
  assert(clCard.textContent.includes('A release that fits, or a host with a larger limit, gets past it.'), 'customlimit card missing host_limit note');
  assert(clCard.querySelector('[data-plugin="retry:aiii.customlimit"]') === null, 'customlimit card must omit Try again');
  assert(clRow.querySelector('[data-plugin="retry:aiii.customlimit"]') === null, 'customlimit row must omit Try again');
  assert(clCard.querySelector('.savebar') === null, 'customlimit card must not render empty savebar');

  // --- Scenario 7: retryable canonical refusal + successor retains Update, Try again, and Uninstall ---
  const retryUpCard = st.querySelector('[data-pending="aiii.retryup"]');
  const retryUpRow = st.querySelector('[data-entry="aiii.retryup"]');
  assert(retryUpCard !== null && retryUpRow !== null, 'retryup card or row missing');
  assert(retryUpCard.textContent.includes('It is looked at again on its own when the plugin limits change.'), 'retryup card missing config-wake note');
  assert(retryUpCard.querySelector('[data-plugin="install:aiii.retryup"]') !== null, 'retryup card missing Update');
  assert(retryUpRow.querySelector('[data-plugin="install:aiii.retryup"]') !== null, 'retryup row missing Update');
  assert(retryUpCard.querySelector('[data-plugin="retry:aiii.retryup"]') !== null, 'retryup card missing Try again');
  assert(retryUpRow.querySelector('[data-plugin="retry:aiii.retryup"]') !== null, 'retryup row missing Try again');
  assert(retryUpCard.querySelector('[data-plugin="uninstall:aiii.retryup"]') !== null, 'retryup card missing Uninstall');
  assert(retryUpRow.querySelector('[data-plugin="uninstall:aiii.retryup"]') !== null, 'retryup row missing Uninstall');
});
</script>`

func TestD6207RefusedRecoveryCardCatalogAndStartInBrowser(t *testing.T) {
	runPageInEngines(t, d6207RecoveryPage, map[string][]byte{
		"/views/settings.js": []byte(`export function captureForm(){} export function restoreForm(){} export function forgetForm(){} export function saveConfigSection(){}
export function savebarHTML(section, note) { return ''; }
export function sendConfigChanges() {}
export function configFeedbackHTML() { return ''; }`),
		"/ws.js": []byte(`export const frames = []; export function send(f) { f.request_id = 'req-' + (frames.length + 1); frames.push(f); return f.request_id; }`),
	})
}
