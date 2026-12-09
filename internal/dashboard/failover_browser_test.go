package dashboard

import "testing"

// THE MODEL CARD SHOWS THE OPERATOR'S LATER PROVIDERS AS THE FILE STATES
// THEM: llm.failover in its order, the resolver's
// words beside a choice no turn could be sent to, and the one sentence that
// says what the list covers. Nothing is drawn where there is no list.
func TestTheModelCardShowsTheListAndWhatItCovers(t *testing.T) {
	page := `<!doctype html>
<div id="settings-stack"></div>
<script type="module">
import { S } from './state.js';
import { renderSettings } from './views/settings.js';
import { assert, run } from './__harness.js';
run(() => {
  const config = failover => ({ llm: { provider: 'First', model: 'm', endpoint: 'https://x.test', api_key_masked: 'none', timeout_seconds: 0, probe_timeout_seconds: 45,
      refused_retry_max_seconds: 0, refused_retry_max_default: 3600, failover },
    dashboard: { host: '127.0.0.1', port: 1, tls: false }, prompt: {}, witness: {}, logs: {}, plugins: {}, agency: {}, cognition: {}, restart_required: [] });
  S.config = config(undefined);
  S.providers = []; S.providersLoaded = true; S.view = 'settings';
  renderSettings();
  assert(!document.querySelector('[data-failover]'), 'a list was drawn where the file states none');

  S.config = config([{ provider: 'Spare', model: 's1' }, { provider: 'Gone', problem: 'llm.provider "Gone" is not in providers.json (2 providers)' }]);
  renderSettings();
  const list = document.querySelector('[data-failover]');
  assert(list, 'the list the file states is not drawn');
  const items = [...list.querySelectorAll('li')].map(li => li.textContent);
  assert(items.length === 2 && items[0] === 'Spare / s1' && items[1].startsWith('Gone ') && items[1].includes('is not in providers.json'), 'the list is not the file\'s, in its order, with the resolver\'s words: ' + items.join(' | '));
  assert(list.textContent.includes('This list is used for chat only. Memory and background work stay on your first choice, and wait while it does not answer.'), 'what the list covers is not said beside it: ' + list.textContent);
});
</script>`
	runPageInEngines(t, page, settingsFieldModules(t))
}

// WHILE THE OPERATOR'S LIST HAS THE TURNS ON A LATER PROVIDER, STATUS'S TRUST
// LINE NAMES THE ONE THAT ANSWERS, in the line's own words;
// on the first choice it names the first.
func TestStatusTrustNamesTheProviderTheTurnsAnswerWith(t *testing.T) {
	runStatusPage(t, "800px", `
  normal(); S.config.llm.answering_provider = 'Spare AI'; S.config.llm.answering_model = 'm2'; renderStatus();
  assert(line('trust') === fill(W.trustLine, { name: 'Mira', model: 'm2', provider: 'Spare AI' }), 'trust while a later choice answers: ' + line('trust'));
  normal(); renderStatus();
  assert(line('trust') === fill(W.trustLine, { name: 'Mira', model: 'm1', provider: 'Example AI' }), 'trust on the first choice: ' + line('trust'));`)
}
