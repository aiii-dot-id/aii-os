package dashboard

import "testing"

func TestFirstRunMakesNoOfferToCopyNotesAndCardDescribesFilesOnlyInBrowser(t *testing.T) {
	t.Run("first_run_makes_no_offer_and_sends_no_config_set", func(t *testing.T) {
		page := `<!doctype html><div class="fb on" id="firstboot"></div><script type="module">
import { S } from './state.js';
import { frames } from './ws.js';
import { renderProviderOptions } from './views/firstrun/start.js';
import { assert, run } from './__harness.js';
const $ = id => document.getElementById(id);
const hosted = { name: 'OpenAI', endpoint: 'https://api.openai.test/v1', models: ['o-small'], default_model: 'o-small', chat: true };
run(() => {
  const problems = [];
  S.config = { genesis: { agent_memory_off: false, agent_memory_found: true } };
  S.providers = [hosted];
  renderProviderOptions();
  const pick = document.querySelector('[data-row="OpenAI"] input');
  pick.checked = true; pick.dispatchEvent(new Event('change'));

  const checkboxes = [...document.querySelectorAll('#firstboot input[type="checkbox"]')];
  if (checkboxes.length > 0) {
    problems.push('first run still renders checkbox(es): ' + checkboxes.map(el => el.id || el.outerHTML).join(', '));
  }
  const steps = [...document.querySelectorAll('#firstboot .first-run__begin li')]
    .filter(li => !li.hidden && li.getClientRects().length > 0 && getComputedStyle(li).visibility !== 'hidden')
    .map(li => li.innerText.trim());
  const wantSteps = [
    'The founding principles are fetched from aiii.id and checked.',
    'Your identity says their first words.',
  ];
  if (steps.length !== wantSteps.length || steps.some((s, i) => s !== wantSteps[i])) {
    problems.push('first-run Begin steps unexpected: ' + JSON.stringify(steps));
  }
  const beginText = $('firstboot').querySelector('.first-run__begin')?.innerText || '';
  for (const banned of ['Claude Code', 'Claude app', 'Codex', 'Copy those notes']) {
    if (beginText.includes(banned)) {
      problems.push('first-run Begin section still mentions ' + JSON.stringify(banned) + ': ' + beginText);
    }
  }
  const beginLower = beginText.toLowerCase();
  for (const banned of ['notes', 'other ai agents', 'other assistants']) {
    if (beginLower.includes(banned)) {
      problems.push('first-run Begin section still mentions ' + JSON.stringify(banned) + ': ' + beginText);
    }
  }

  // With S.config unset, pressing Begin must ask directly for genesis and
  // send no config_set frame beforehand.
  S.config = null;
  const before = frames.length;
  $('fb-birth').click();
  const out = frames.slice(before);
  if (out.some(f => f.type === 'config_set')) {
    problems.push('Begin sent config_set before genesis: ' + JSON.stringify(out));
  }
  if (out.length !== 1 || out[0].type !== 'genesis' || out[0].genesis.provider !== 'OpenAI') {
    problems.push('Begin did not send only genesis: ' + JSON.stringify(out));
  }
  assert(problems.length === 0, problems.join(' | '));
});
</script>`
		runPageInEngines(t, page, substrateModules(t))
	})

	t.Run("settings_notes_card_describes_files_only", func(t *testing.T) {
		page := permissionsPageMarkup + `<script type="module">
import { S } from './state.js';
import { connect } from './ws.js';
import { renderPlugins } from './views/plugins.js';
import { assert, run } from './__harness.js';
` + offerSettingsJS + `run(() => {
  const shown = el => !!el && !el.hidden && el.getClientRects().length > 0 && getComputedStyle(el).display !== 'none' && getComputedStyle(el).visibility !== 'hidden';
  const sockets = [];
  window.setTimeout = () => 1; window.clearTimeout = () => {};
  window.WebSocket = class {
    constructor() { this.readyState = 0; this.frames = []; sockets.push(this); }
    send(bytes) { this.frames.push(JSON.parse(bytes)); }
    recv(frame) { this.onmessage({ data: JSON.stringify(frame) }); }
  };
  S.view = 'plugins'; S.identityExists = true; S.providersLoaded = true; S.config = ` + permissionsPageConfigJS + `; S.tools = [];
  connect(); const socket = sockets.at(-1); socket.readyState = 1; socket.onopen();
  renderPlugins();
  socket.recv({ type: 'sandbox', sandbox: { root: '/home', extra_roots: [], off: false, agent_notes: { copied: false } } });

  const card = document.querySelector('[data-agent-notes]');
  assert(shown(card), 'Settings Copy notes card is missing or hidden');
  const hint = document.getElementById('notes-hint');
  const btn = document.getElementById('notes-copy');
  const problems = [];
  if (!shown(hint)) {
    problems.push('Copy notes explanation (#notes-hint) is missing or hidden');
  }
  const visible = (hint && shown(hint) ? hint.innerText : '') || '';
  const cardVisible = card.innerText || '';
  for (const want of [
    'as files they can read with the tools they have',
    'nothing in this release learns from them',
  ]) {
    if (!visible.includes(want) || !cardVisible.includes(want)) {
      problems.push('rendered Copy notes explanation missing ' + JSON.stringify(want));
    }
  }
  for (const banned of [
    'as a birth does',
    'as a new identity\u2019s birth does',
    'A birth copies',
  ]) {
    if (cardVisible.includes(banned)) {
      problems.push('rendered Copy notes card still claims ' + JSON.stringify(banned));
    }
  }
  if (!shown(btn)) {
    problems.push('Copy notes button (#notes-copy) is missing or hidden');
  } else {
    btn.click();
    const asked = socket.frames.filter(f => f.type === 'agent_notes_copy');
    if (asked.length !== 1) {
      problems.push('pressing Copy notes sent ' + asked.length + ' agent_notes_copy frames, want 1');
    }
  }
  assert(problems.length === 0, problems.join(' | ') + ' (rendered card: ' + cardVisible + ')');
});
</script>`
		runPageInEngines(t, page, permissionsPageModules(t))
	})
}
