package dashboard

import "testing"

func TestALeftFieldIsNotGivenFocusBack(t *testing.T) {
	page := substratePageMarkup + `<script type="module">
import { S } from './state.js';
import { renderSettings } from './views/settings.js';
import { assert, run } from './__harness.js';
run(() => {
  const el = id => document.getElementById(id);
  S.identityExists = true;
  S.view = 'settings';
  S.providersLoaded = true;
  S.providers = [{ name: 'fixture', default: true, models: ['base', 'draft'], chat: true }];
  S.config = { llm: { provider: 'fixture', model: 'base', resolved_provider: 'fixture', resolved_model: 'base', timeout_seconds: 120, probe_timeout_seconds: 20 },
    prompt: { max_tokens: 1000, recent_turns: 5 }, dashboard: { host: '127.0.0.1', port: 8180, tls: false } };
  renderSettings();
  const model = el('cfg-model');
  assert(model && model.value === 'base', 'the model is not drawn from the host: ' + (model && model.value));
  model.focus();
  assert(document.activeElement === model, 'setup: the model field did not take focus');
  model.blur();
  assert(document.activeElement === document.body, 'setup: after the model field was left, focus is on ' + (document.activeElement ? document.activeElement.nodeName + (document.activeElement.id ? '#' + document.activeElement.id : '') : 'nothing') + ', not on the page body: the redraw would not meet the focus owed to a field left for nothing');
  S.config.llm.model = 'new-host';
  renderSettings();
  const now = el('cfg-model'), refocused = document.activeElement === now;
  assert(!refocused && now.value === 'new-host', 'CONTROL left-field-not-refocused: after the person left the model field, a redraw ' + (refocused ? 'gave it focus back' : 'left focus away from it') + ' and the field shows ' + now.value + ' (the host says new-host)');
});
</script>`
	runPageInEngines(t, page, settingsDraftModules(t))
}
