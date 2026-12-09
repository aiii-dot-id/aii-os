package dashboard

import "testing"

const settingsAckSelectPage = substratePageMarkup + `<script type="module">
import { S } from './state.js';
import { frames } from './ws.js';
import { renderSettings, acceptSettingsConfig } from './views/settings.js';
import { assert, run } from './__harness.js';

run(() => {
  const el = id => document.getElementById(id);
  S.identityExists = true;
  S.view = 'settings';
  S.providersLoaded = true;
  S.providers = [{ name: 'alpha', models: ['a1', 'a2'], chat: true }, { name: 'beta', default: true, models: ['b1'], chat: true }];
  S.config = { llm: { provider: 'alpha', model: 'a1', resolved_provider: 'alpha', resolved_model: 'a1', timeout_seconds: 120, probe_timeout_seconds: 20 },
    prompt: { max_tokens: 1000, recent_turns: 5 }, dashboard: { host: '127.0.0.1', port: 8180, tls: false } };
  renderSettings();
  const select = el('cfg-provider');
  const options = [...select.options];

  // Pick beta and save it.
  select.focus();
  select.value = 'beta';
  select.dispatchEvent(new Event('change', { bubbles: true }));
  document.querySelector('[data-save="llm"]').click();
  const sent = frames.filter(f => f.type === 'config_set').at(-1);
  assert(sent && sent.config['llm.provider'] === 'beta', 'rig: the pick was not the one saved: ' + JSON.stringify(sent && sent.config));

  // Focus it again before the answer; the answer carries what the save sent.
  select.blur();
  select.focus();
  const answer = JSON.parse(JSON.stringify(S.config));
  for (const [path, v] of Object.entries(sent.config)) {
    if (path === 'overrides_digest') continue;
    const [a, b, more] = path.split('.');
    assert(b && more === undefined, 'rig: a sent path the answer cannot carry: ' + path);
    answer[a] = { ...answer[a], [b]: v };
  }
  answer.llm.resolved_provider = 'beta';
  S.config = answer;
  assert(acceptSettingsConfig(sent.request_id), 'rig: the save was not acknowledged');
  renderSettings();
  assert(el('cfg-provider') === select && select.value === 'beta' && document.activeElement === select, 'the acknowledged pick was not kept, focused: ' + select.value);

  // The host moves the provider back, with no blur or edit between.
  S.config = { ...S.config, llm: { ...S.config.llm, provider: 'alpha', resolved_provider: 'alpha' } };
  renderSettings();
  assert(el('cfg-provider') === select && document.activeElement === select, 'the select was replaced or lost focus');
  assert(select.value === 'alpha', 'A FOCUSED SELECT WHOSE SAVED PICK THE PAGE ACKNOWLEDGED DID NOT FOLLOW THE NEXT FRAME: ' + select.value);
  assert([...select.options].every((o, i) => o === options[i]) && select.options.length === options.length, 'its option nodes were replaced');
});
</script>`

func TestAnAcknowledgedPickFollowsTheNextFrameWhileFocused(t *testing.T) {
	runPageInEngines(t, settingsAckSelectPage, settingsDraftModules(t))
}
