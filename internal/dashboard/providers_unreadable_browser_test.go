package dashboard

import "testing"

func TestShippedFrameWSHandlerUpdatesModelAndAccountsOnProvidersTransitions(t *testing.T) {
	measureJS := `import { report, until } from '/__harness.js';
import { S } from '/state.js';

const fail = m => report('FAIL: ' + m);
const live = () => window.__sockets.at(-1);
const say = m => live().say(m);
const baseCfg = (extraPlugins = {}) => ({
  llm: { provider: 'Primary', model: 'm1', resolved_provider: 'Primary', resolved_model: 'm1', timeout_seconds: 120 },
  dashboard: {}, prompt: {}, witness: {}, logs: {}, agency: {}, restart_required: [],
  plugins: Object.assign({
    autoload: 'T1', installed: [], catalog: [], catalog_url: '',
    auth_profiles: [{ name: 'gh', scheme: 'oauth2', provider: 'github', client_id: 'cid', scopes: ['repo'], hosts: ['api.github.com:443'], state: 'disconnected' }],
    providers: [{ name: 'github', services: [], hosts: ['api.github.com:443'] }],
  }, extraPlugins),
});

(async () => {
  await until(() => window.__sockets && window.__sockets.length > 0);
  live().open();
  await until(() => S.connected);
  say({ type: 'status', stats: { name: 'Quill', state: 'ok' } });
  say({ type: 'config', config: baseCfg() });

  // Open Model -> Providers first, then drive real ws.js providers frames.
  location.hash = '#/settings/model';
  await until(() => document.querySelector('[data-providers]'));

  // 1. Valid empty directory via real ws.js handler.
  say({ type: 'providers', providers: [], broken_providers: [], skip_signin_with_valid_token: true });
  await until(() => (document.querySelector('[data-providers]')?.textContent || '').includes('no providers — add one below'));
  let sec = document.querySelector('[data-providers]');
  if (sec.querySelector('[data-providers-error]')) return fail('valid empty directory rendered providers error');
  if (sec.querySelector('[data-prov-broken]')) return fail('valid empty directory rendered broken entries');

  // 2. Whole-file unreadable frame via real ws.js handler updates open Model surface.
  say({ type: 'providers', providers: [], broken_providers: [], providers_error: 'providers.json is invalid: unexpected end of JSON input', skip_signin_with_valid_token: true });
  await until(() => document.querySelector('[data-providers] [data-providers-error]'));
  sec = document.querySelector('[data-providers]');
  const errEl = sec.querySelector('[data-providers-error]');
  if (!errEl || !errEl.textContent.includes('unexpected end of JSON input')) {
    return fail('ws.js providers handler did not display providers_error on open Model view: ' + sec.textContent);
  }
  if (sec.textContent.includes('no providers — add one below')) {
    return fail('open Model view kept empty-directory copy alongside whole-file error');
  }

  // 3. Recovery to healthy directory via real ws.js handler clears error on same open surface.
  // Omit providers_error to match Go's json:"providers_error,omitempty" wire shape.
  const primary = { name: 'Primary', chat: true, api_type: 'openai', endpoint: 'https://p.test/v1', models: ['m1'], default_model: 'm1', status: 'ok' };
  say({ type: 'providers', providers: [primary], broken_providers: [], skip_signin_with_valid_token: true });
  await until(() => !document.querySelector('[data-providers] [data-providers-error]') && document.querySelector('[data-prov-row="0"]'));
  sec = document.querySelector('[data-providers]');
  if (sec.querySelector('[data-providers-error]')) return fail('recovery frame did not clear providers_error on open Model view');
  if (!sec.textContent.includes('Primary')) return fail('recovery frame did not draw recovered provider');

  // 4. Refused entry inside readable file via real ws.js handler keeps providers_error absent.
  say({ type: 'providers', providers: [primary], broken_providers: [{ position: 1, sha256: 'aa', name: 'BrokenOne', reason: 'unknown field "api_kye"' }], skip_signin_with_valid_token: true });
  await until(() => document.querySelector('[data-prov-broken="1"]'));
  sec = document.querySelector('[data-providers]');
  if (sec.querySelector('[data-providers-error]')) return fail('refused entry inside readable file falsely rendered whole-file error');
  if (!sec.textContent.includes('BrokenOne') || !sec.textContent.includes('api_kye')) {
    return fail('refused entry missing from open Model view: ' + sec.textContent);
  }

  // 4b. Unchecked reload frame after expired cache keeps prior healthy provider status and
  // prior answering local model status when server marks status_unchanged: true, while
  // changing an inline key or api_key_env (same has_key: true, status_unchanged omitted)
  // drops prior provider status and prior local route without claiming outage.
  say({ type: 'config', config: Object.assign(baseCfg(), { agency: { prefer_local_for_roles: true } }) });
  const primaryKeyed = { ...primary, has_key: true };
  const secondaryFailed = { name: 'Secondary', chat: true, api_type: 'openai', endpoint: 'https://s.test/v1', has_key: true, models: ['s1'], default_model: 's1', status: 'auth_failed', status_reason: '401 invalid key' };
  const localSpeech = { name: 'LocalSpeech', chat: false, local: true, api_type: 'openai', endpoint: 'http://127.0.0.1:8880/v1' };
  const local = { name: 'Local', chat: true, local: true, api_type: 'openai', endpoint: 'http://127.0.0.1:11434/v1', has_key: true, models: ['qwen'], default_model: 'qwen', status: 'ok' };
  say({ type: 'providers', request_id: 'q-ok', providers: [primaryKeyed, secondaryFailed, localSpeech, local], broken_providers: [], local_models: { marked: 2, provider: 'Local', model: 'qwen' }, skip_signin_with_valid_token: true });
  await until(() => (document.querySelector('[data-local-line]')?.textContent || '').includes('will use Local'));
  say({
    type: 'providers',
    providers_unchecked: true,
    providers: [
      { name: 'Primary', chat: true, api_type: 'openai', endpoint: 'https://p.test/v1', has_key: true, models: ['m1'], default_model: 'm1', status_unchanged: true },
      { name: 'Secondary', chat: true, api_type: 'openai', endpoint: 'https://s.test/v1', has_key: true, models: ['s1'], default_model: 's1', status_unchanged: true },
      localSpeech,
      { name: 'Local', chat: true, local: true, api_type: 'openai', endpoint: 'http://127.0.0.1:11434/v1', has_key: true, models: ['qwen'], default_model: 'qwen', status_unchanged: true },
      { name: 'Gamma', chat: true, api_type: 'openai', endpoint: 'https://g.test/v1', models: ['g1', 'g2'], configured_models: ['g1', 'g2'], default_model: 'g1' },
    ],
    broken_providers: [],
    local_models: { marked: 2, unchecked: true },
    skip_signin_with_valid_token: true,
  });
  await until(() => (document.querySelector('[data-providers]')?.textContent || '').includes('Gamma'));
  const localLine = document.querySelector('[data-local-line]')?.textContent || '';
  if (!localLine.includes('will use Local') || localLine.includes('main model') || localLine.includes('isn\u2019t answering')) {
    return fail('unchecked reload altered local model status to outage/fallback: ' + localLine);
  }
  if ((S.providers.find(p => p.name === 'Primary')?.status || '') !== 'ok') {
    return fail('unchecked reload cleared prior healthy status on unchanged Primary');
  }
  if ((S.providers.find(p => p.name === 'Secondary')?.status || '') !== 'auth_failed') {
    return fail('unchecked reload cleared prior auth_failed status on unchanged Secondary');
  }
  // Changed inline key or api_key_env with identical has_key: true (server omits status_unchanged):
  // drops prior card statuses (both ok and auth_failed) and drops stale local route to notChecked.
  say({
    type: 'providers',
    providers_unchecked: true,
    providers: [
      { name: 'Primary', chat: true, api_type: 'openai', endpoint: 'https://p.test/v1', has_key: true, models: ['m1'], default_model: 'm1' },
      { name: 'Secondary', chat: true, api_type: 'openai', endpoint: 'https://s.test/v1', has_key: true, api_key_env: 'SEC_KEY_2', models: ['s1'], default_model: 's1' },
      { name: 'Local', chat: true, local: true, api_type: 'openai', endpoint: 'http://127.0.0.1:11434/v1', has_key: true, models: ['qwen'], default_model: 'qwen' },
      { name: 'Gamma', chat: true, api_type: 'openai', endpoint: 'https://g.test/v1', models: ['g1', 'g2'], configured_models: ['g1', 'g2'], default_model: 'g1' },
    ],
    broken_providers: [],
    local_models: { marked: 1, unchecked: true },
    skip_signin_with_valid_token: true,
  });
  await until(() => (document.querySelector('[data-local-line]')?.textContent || '').includes('has not been checked yet'));
  const afterKeyChange = document.querySelector('[data-local-line]')?.textContent || '';
  if (afterKeyChange.includes('will use Local') || afterKeyChange.includes('main model') || afterKeyChange.includes('isn\u2019t answering')) {
    return fail('changed key on Local kept stale route or warned outage: ' + afterKeyChange);
  }
  if ((S.providers.find(p => p.name === 'Primary')?.status || '') !== '') {
    return fail('changed inline key on Primary kept stale ok status');
  }
  const secAfter = S.providers.find(p => p.name === 'Secondary');
  if ((secAfter?.status || '') !== '' || (secAfter?.status_reason || '') !== '') {
    return fail('changed api_key_env on Secondary kept stale auth_failed status/reason');
  }
  // With local box off, unchecked reload still never hides the checkbox.
  say({ type: 'config', config: Object.assign(baseCfg(), { agency: { prefer_local_for_roles: false } }) });
  await until(() => document.getElementById('local-roles-box') && !document.getElementById('local-roles-box').checked);
  // Observed failure (unchecked omitted) still warns when box is on.
  say({ type: 'config', config: Object.assign(baseCfg(), { agency: { prefer_local_for_roles: true } }) });
  say({ type: 'providers', request_id: 'q-down', providers: [primaryKeyed, { ...local, status: 'unreachable' }], broken_providers: [], local_models: { marked: 1 }, skip_signin_with_valid_token: true });
  await until(() => (document.querySelector('[data-local-line]')?.textContent || '').includes('main model'));

  // 5. Connected accounts on open Plugins/Permissions view transitions healthy -> unreadable -> healthy via real ws.js config handler.
  location.hash = '#/settings/permissions';
  await until(() => document.querySelector('[data-accounts-part]'));
  if (document.querySelector('[data-accounts-providers-error]') || document.querySelector('[data-profile-error="gh"]')) {
    return fail('healthy Connected accounts rendered providers load error');
  }
  say({ type: 'config', config: baseCfg({
    providers_error: 'decode providers.json: unexpected EOF',
    providers: [],
    auth_profiles: [{ name: 'gh', scheme: 'oauth2', provider: 'github', client_id: 'cid', scopes: ['repo'], state: 'disconnected', error: 'the OAuth contracts cannot be read: decode providers.json: unexpected EOF' }],
  }) });
  await until(() => document.querySelector('[data-accounts-providers-error]') && document.querySelector('[data-profile-error="gh"]'));
  if (!document.querySelector('[data-accounts-providers-error]').textContent.includes('unexpected EOF')) {
    return fail('Connected accounts card missing providers_error text');
  }
  if (!document.querySelector('[data-profile-error="gh"]').textContent.includes('unexpected EOF')) {
    return fail('OAuth profile row missing contract load error text');
  }
  say({ type: 'config', config: baseCfg() });
  await until(() => !document.querySelector('[data-accounts-providers-error]') && !document.querySelector('[data-profile-error="gh"]'));

  report('OK');
})().catch(e => fail((e && e.message) || String(e)));
`
	runStatusMeasurement(t, statusFakeSocketJS, measureJS)
}

func TestShippedFrameWSHandlerUpdatesFirstRunOnProvidersTransitions(t *testing.T) {
	measureJS := `import { report, until } from '/__harness.js';
import { S } from '/state.js';

const fail = m => report('FAIL: ' + m);
const live = () => window.__sockets.at(-1);
const say = m => live().say(m);

(async () => {
  await until(() => window.__sockets && window.__sockets.length > 0);
  live().open();
  await until(() => S.connected);
  // Pre-birth status keeps First Run open (identityExists = false).
  say({ type: 'status', stats: {} });
  say({ type: 'config', config: { genesis: { agent_memory_off: false, agent_memory_found: false } } });
  await until(() => document.getElementById('fb-choices'));

  // 1. Valid empty directory via real ws.js handler.
  say({ type: 'providers', providers: [], broken_providers: [], skip_signin_with_valid_token: true });
  await until(() => S.providersLoaded);
  let errEl = document.querySelector('[data-providers-error]');
  if (errEl && !errEl.hidden) return fail('valid empty directory showed providers error on First Run');

  // 2. Whole-file unreadable frame via real ws.js handler updates open First Run surface.
  say({ type: 'providers', providers: [], broken_providers: [], providers_error: 'read providers.json: permission denied', skip_signin_with_valid_token: true });
  await until(() => {
    const el = document.querySelector('[data-providers-error]');
    return el && !el.hidden && el.textContent.includes('permission denied');
  });

  // 3. Recovery to readable file (with a valid provider and a refused sibling entry) clears whole-file error on same open First Run surface.
  // Omit providers_error to match Go's json:"providers_error,omitempty" wire shape.
  say({
    type: 'providers',
    providers: [{ name: 'OpenAI', chat: true, api_type: 'openai', endpoint: 'https://api.openai.test/v1', models: ['o-small'], default_model: 'o-small' }],
    broken_providers: [{ position: 1, sha256: 'bb', name: 'BrokenOne', reason: 'unknown field "api_kye"' }],
    skip_signin_with_valid_token: true,
  });
  await until(() => {
    const el = document.querySelector('[data-providers-error]');
    return (!el || el.hidden) && !!document.querySelector('[data-row="OpenAI"]');
  });

  report('OK');
})().catch(e => fail((e && e.message) || String(e)));
`
	runStatusMeasurement(t, statusFakeSocketJS, measureJS)
}
