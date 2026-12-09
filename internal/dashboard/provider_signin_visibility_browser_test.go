package dashboard

import "testing"

const providerSignInVisibilityPage = substratePageMarkup + `<script type="module">
import { S } from './state.js';
import { renderSettings } from './views/settings.js';
import { assert, run } from './__harness.js';
run(() => {
  const claude = { name: 'Claude (Max/Pro)', api_type: 'anthropic', endpoint: 'https://api.anthropic.test', models: ['m1'], default_model: 'm1',
    can_sign_in: true, credential: 'claude-code',
    credential_info: { kind: 'claude-code', plan: 'max', expires_at: '2099-01-01T00:00:00Z' } };
  S.providers = [claude];
  S.identityExists = true; S.providersLoaded = true;
  S.config = { llm: { provider: claude.name, model: 'm1', resolved_provider: claude.name, resolved_model: 'm1', timeout_seconds: 120 }, credential_kinds: ['claude-code', 'codex'] };
  renderSettings();
  S.settingsSection('providers'); S.requestSettingsSection(); renderSettings();
  document.querySelector('[data-prov-row="0"]').click();
  const button = () => document.querySelector('#settings-stack [data-prov-signin]:not([data-prov-signin-other])');
  const other = () => document.querySelector('#settings-stack [data-prov-signin-other]');
  const stack = () => document.querySelector('#settings-stack').textContent;
  assert(!button(), 'a valid adopted token still offers sign-in');
  assert(other() && other().textContent === 'Use a different account', 'a valid adopted token offers no way to another account');
  assert(other().dataset.provSignin === claude.name, 'the way to another account does not start this provider\'s sign-in: ' + other().dataset.provSignin);
  assert(!/eyJ|sk-/.test(document.querySelector('#settings-stack').innerHTML), 'something token-shaped reached the page');
  assert(stack().includes('usable to 2099-01-01 00:00:00 UTC'), 'a valid token is not announced by the editor: ' + stack().slice(0, 300));
  claude.credential_info = { kind: 'claude-code', plan: 'max', expires_at: '2026-01-01T00:00:00Z', expired: true };
  renderSettings();
  assert(button() && !other(), 'an expired token does not offer sign-in, or offers both');
  claude.credential_info = { kind: 'claude-code', error: 'no credential file' };
  renderSettings();
  assert(button(), 'an unreadable or missing token does not offer sign-in');
  delete claude.credential_info;
  renderSettings();
  assert(button(), 'no credential fact at all does not offer sign-in');
  claude.credential_info = { kind: 'claude-code', plan: 'max', expires_at: '2099-01-01T00:00:00Z' };
  claude.signin = { status: 'pending', manual: true, url: 'https://authority.example/authorize' };
  renderSettings();
  assert(document.querySelector('#settings-stack [data-signin-complete]') && document.querySelector('#settings-stack [data-prov-signin-cancel]'),
    'a sign-in under way lost its progress or its cancel beside a valid token');
  delete claude.signin;
  claude.status = 'no_credential'; claude.status_reason = 'no claude-code credentials at ~/.claude/.credentials.json — sign in to this provider from Settings';
  renderSettings();
  assert(button(), 'a credential the runtime refused does not offer sign-in');
  claude.status = 'ok'; delete claude.status_reason;
  const past = new Date(Date.now() - 60000).toISOString();
  claude.credential_info = { kind: 'claude-code', plan: 'max', expires_at: past };
  renderSettings();
  assert(button(), 'a usable time already past does not offer sign-in');
  assert(stack().includes('EXPIRED ' + past.replace('T', ' ').replace('Z', ' UTC')), 'the editor still announces a usable time already past as usable: ' + stack().slice(0, 300));
  claude.credential_info = { kind: 'claude-code', plan: 'max', expires_at: '2099-01-01T00:00:00Z' };
  claude.signin = { status: 'failed' };
  renderSettings();
  assert(!button() && other() && stack().includes('Sign-in failed.'), 'a failed sign-in beside a valid token lost its notice, offered the button, or lost the way to another account: ' + stack().slice(0, 300));
  delete claude.signin;
  S.skipSignInWithValidToken = false;
  renderSettings();
  assert(button() && !other(), 'with the setting off, a valid token still hides sign-in, or offers both');
  S.skipSignInWithValidToken = true;
  renderSettings();
  assert(!button() && other(), 'with the setting back on, a valid token still offers sign-in, or no way to another account');
});
</script>`

func TestSignInControlsAppearOnlyWithoutAValidToken(t *testing.T) {
	runPageInEngines(t, providerSignInVisibilityPage, substrateModules(t))
}
