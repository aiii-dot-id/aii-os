package dashboard

import "testing"

func TestARemovedDraftedChoiceStaysShownAndIsSent(t *testing.T) {
	page := substratePageMarkup + `<script type="module">
import { S } from './state.js';
import { frames } from './ws.js';
import { renderSettings, rejectSettingsConfig } from './views/settings.js';
import { assert, run } from './__harness.js';
run(() => {
  const el = id => document.getElementById(id);
  const away = () => el('pv-open-new');
  const focusName = () => { const a = document.activeElement; return !a ? 'nothing' : a.id ? '#' + a.id : a.tagName; };
  const stillAway = after => assert(away() && document.activeElement === away() && document.activeElement !== el('cfg-provider') && document.activeElement !== el('cfg-model'),
    'setup: after ' + after + ' focus is on ' + focusName() + ', not on Add a provider: the redraws would be held by focus, not by the draft');
  const unsaved = () => { const note = document.querySelector('[data-settings-draft]'); return note ? (note.hidden ? 'hidden' : 'shown') : 'absent'; };
  const save = after => {
    const before = frames.length;
    document.querySelector('[data-save="llm"]').click();
    stillAway(after);
    return frames.slice(before).filter(f => f.type === 'config_set').at(-1);
  };
  const pair = sent => !sent || !sent.config ? 'no frame' : JSON.stringify([sent.config['llm.provider'], sent.config['llm.model']]);
  S.identityExists = true;
  S.view = 'settings';
  S.providersLoaded = true;
  const alpha = { name: 'alpha', default: true, models: ['a1'], chat: true }, beta = { name: 'beta', models: ['b1'], chat: true }, gamma = { name: 'gamma', models: ['g-host'], chat: true };
  S.providers = [alpha, beta, gamma];
  S.config = { llm: { provider: 'alpha', model: 'a1', resolved_provider: 'alpha', resolved_model: 'a1', timeout_seconds: 120, probe_timeout_seconds: 20 },
    prompt: { max_tokens: 1000, recent_turns: 5 }, dashboard: { host: '127.0.0.1', port: 8180, tls: false } };
  renderSettings();
  const sel = el('cfg-provider');
  assert(sel && sel.value === 'alpha', 'the provider is not drawn from the host: ' + (sel && sel.value));
  assert(away() && !away().disabled, 'setup: Add a provider is not drawn as a control that can take focus');
  sel.focus(); sel.value = 'beta'; sel.dispatchEvent(new Event('change', { bubbles: true }));
  const model = el('cfg-model');
  model.focus(); model.value = 'b-typed'; model.dispatchEvent(new Event('input', { bubbles: true }));
  away().focus();
  stillAway('leaving the fields');
  renderSettings();
  stillAway('a redraw');
  assert(el('cfg-provider').value === 'beta' && el('cfg-model').value === 'b-typed', 'the draft of beta with b-typed did not stand through a redraw: ' + el('cfg-provider').value + ' with ' + el('cfg-model').value);
  S.providers = [alpha, gamma];
  renderSettings();
  stillAway('the refresh that removed beta');
  const provider = el('cfg-provider').value, shown = el('cfg-model').value, note = unsaved();
  const first = save('the Save after the removal');
  assert(provider === 'beta' && shown === 'b-typed' && note === 'shown' && pair(first) === '["beta","b-typed"]',
    'CONTROL removed-option-draft: at the redraw that removed beta the provider shows ' + provider + ', the model ' + shown + ', the unsaved notice is ' + note + ' and Save sent ' + pair(first) + ': the person\'s pick was dropped, or the pair was not sent for the host to answer');
  const words = 'substrate refused: llm.provider "beta" is not in providers.json (2 providers)';
  assert(rejectSettingsConfig(words, first.request_id), 'the refusal of the first Save was not taken');
  renderSettings();
  stillAway('the refusal and its redraw');
  assert(el('cfg-provider').value === 'beta' && el('cfg-model').value === 'b-typed' && unsaved() === 'shown' && el('settings-stack').textContent.includes('is not in providers.json'),
    'after the host refused beta, the provider shows ' + el('cfg-provider').value + ', the model ' + el('cfg-model').value + ', the unsaved notice is ' + unsaved() + ' and the host\'s words are ' + (el('settings-stack').textContent.includes('is not in providers.json') ? 'shown' : 'not shown'));
  const again = el('cfg-provider');
  again.focus(); again.value = 'gamma'; again.dispatchEvent(new Event('change', { bubbles: true }));
  const fix = el('cfg-model');
  fix.focus(); fix.value = 'g1'; fix.dispatchEvent(new Event('input', { bubbles: true }));
  away().focus();
  renderSettings();
  stillAway('the correction');
  const second = save('the Save of the corrected pair');
  assert(pair(second) === '["gamma","g1"]', 'the corrected pair was not sent: ' + pair(second));
});
</script>`
	runPageInEngines(t, page, settingsDraftModules(t))
}

func TestAPickAfterAHostFallbackIsKept(t *testing.T) {
	page := substratePageMarkup + `<script type="module">
import { S } from './state.js';
import { frames } from './ws.js';
import { renderSettings } from './views/settings.js';
import { assert, run } from './__harness.js';
run(() => {
  const el = id => document.getElementById(id);
  const away = () => el('pv-open-new');
  const focusName = () => { const a = document.activeElement; return !a ? 'nothing' : a.id ? '#' + a.id : a.tagName; };
  const stillAway = after => assert(away() && document.activeElement === away() && document.activeElement !== el('cfg-provider') && document.activeElement !== el('cfg-model'),
    'setup: after ' + after + ' focus is on ' + focusName() + ', not on Add a provider: the redraws would be held by focus, not by the draft');
  const unsaved = () => { const note = document.querySelector('[data-settings-draft]'); return note ? (note.hidden ? 'hidden' : 'shown') : 'absent'; };
  S.identityExists = true;
  S.view = 'settings';
  S.providersLoaded = true;
  const alpha = { name: 'alpha', default: true, models: ['a1'], chat: true }, beta = { name: 'beta', models: ['b1'], chat: true }, gamma = { name: 'gamma', models: ['g-host'], chat: true };
  S.providers = [alpha, beta, gamma];
  S.config = { llm: { provider: 'alpha', model: 'a1', resolved_provider: 'alpha', resolved_model: 'a1', timeout_seconds: 120, probe_timeout_seconds: 20 },
    prompt: { max_tokens: 1000, recent_turns: 5 }, dashboard: { host: '127.0.0.1', port: 8180, tls: false } };
  renderSettings();
  assert(el('cfg-provider') && el('cfg-provider').value === 'alpha', 'the provider is not drawn from the host: ' + (el('cfg-provider') && el('cfg-provider').value));
  assert(away() && !away().disabled, 'setup: Add a provider is not drawn as a control that can take focus');
  away().focus();
  stillAway('the first draw');
  S.providers = [beta, { ...gamma, default: true }];
  S.config.llm.provider = 'gamma'; S.config.llm.resolved_provider = 'gamma'; S.config.llm.model = 'g-host'; S.config.llm.resolved_model = 'g-host';
  renderSettings();
  stillAway('the host move to gamma that removed alpha');
  assert(el('cfg-provider').value === 'gamma' && unsaved() === 'hidden', 'setup: after the host moved to gamma and alpha was removed, the provider shows ' + el('cfg-provider').value + ' and the unsaved notice is ' + unsaved());
  const sel = el('cfg-provider');
  sel.focus(); sel.value = 'beta'; sel.dispatchEvent(new Event('change', { bubbles: true }));
  const model = el('cfg-model');
  model.focus(); model.value = 'b1'; model.dispatchEvent(new Event('input', { bubbles: true }));
  away().focus();
  stillAway('the pick of beta');
  renderSettings();
  stillAway('the redraw after the pick');
  assert(el('cfg-provider').value === 'beta' && unsaved() === 'shown', 'CONTROL stale-fallback-pick: after the host-driven fallback to gamma and a pick of beta, a redraw shows ' + el('cfg-provider').value + ' and the unsaved notice is ' + unsaved() + ': an earlier redraw\'s fallback retired the new pick');
  renderSettings();
  stillAway('a second readback');
  assert(el('cfg-provider').value === 'beta' && el('cfg-model').value === 'b1' && unsaved() === 'shown', 'after a second readback the provider shows ' + el('cfg-provider').value + ', the model shows ' + el('cfg-model').value + ' and the unsaved notice is ' + unsaved());
  const before = frames.length;
  document.querySelector('[data-save="llm"]').click();
  stillAway('Save');
  const sent = frames.slice(before).filter(f => f.type === 'config_set').at(-1);
  assert(sent && sent.config && sent.config['llm.provider'] === 'beta' && sent.config['llm.model'] === 'b1', 'Save did not send the pick of beta with b1: ' + JSON.stringify(sent));
});
</script>`
	runPageInEngines(t, page, settingsDraftModules(t))
}
