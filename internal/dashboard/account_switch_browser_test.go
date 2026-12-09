package dashboard

import "testing"

const birthAccountSwitchPage = substratePageMarkup + `<script type="module">
import { S } from './state.js';
import { frames } from './ws.js';
import { renderProviderOptions } from './firstboot.js';
import { assert, run } from './__harness.js';

run(() => {
  // 1. Preselected subscription row with a valid token offers "Use a different account"
  //    immediately (without requiring explicit row click) and keeps #fb-signin-start hidden.
  const claude = {
    name: 'Claude (Pro/Max)', endpoint: 'https://api.anthropic.test', models: ['c1'], default_model: 'c1',
    preselect: true, preselect_why: 'a working claude-code credential is on this machine',
    can_sign_in: true, credential: 'claude-code',
    credential_info: { kind: 'claude-code', plan: 'max', expires_at: '2099-01-01T00:00:00Z' },
  };
  const openai = { name: 'OpenAI', endpoint: 'https://api.openai.test', models: ['g1'], default_model: 'g1', can_sign_in: true };
  S.providers = [claude, openai];
  renderProviderOptions();
  const startBtn = () => document.getElementById('fb-signin-start');
  const otherBtn = () => document.getElementById('fb-signin-other');
  const cancelBtn = () => document.getElementById('fb-signin-cancel');
  const note = () => document.querySelector('#fb-signin [data-signin-browser-note]');
  assert(!startBtn(), 'preselected valid-token row must not show #fb-signin-start');
  assert(otherBtn() && otherBtn().textContent === 'Use a different account', 'preselected valid-token row must offer "Use a different account"');
  assert(otherBtn().hasAttribute('data-prov-signin-other'), '#fb-signin-other missing data-prov-signin-other attribute');

  // Clicking #fb-signin-other starts provider_signin and keeps pending progress + cancel + browser note visible.
  const beforeFrames = frames.length;
  otherBtn().click();
  const started = frames.slice(beforeFrames).find(f => f.type === 'provider_signin' && f.provider === claude.name);
  assert(!!started, 'clicking #fb-signin-other did not send provider_signin for preselected provider');
  claude.signin = { status: 'pending', manual: true, url: 'https://authority.example/authorize' };
  renderProviderOptions();
  assert(startBtn() && !otherBtn(), 'pending sign-in must not show #fb-signin-other beside #fb-signin-start');
  assert(!!cancelBtn(), 'pending sign-in lost #fb-signin-cancel');
  assert(!!note() && /sign out|private/i.test(note().textContent), 'pending sign-in missing browser-session note: ' + (note() ? note().textContent : '<none>'));

  // Completion triggers model rediscovery because clicking #fb-signin-other marked userSelected.
  const beforeConnected = frames.length;
  claude.signin = { status: 'connected' };
  renderProviderOptions();
  assert(frames.slice(beforeConnected).some(f => f.type === 'query' && f.query === 'discover' && f.provider === claude.name),
    'connected sign-in after #fb-signin-other did not trigger model discovery');
  assert(!startBtn() && otherBtn(), 'after sign-in completes with valid token, #fb-signin-other must return alone');

  // 2. Switching explicitly to another valid-token row shows #fb-signin-other and never #fb-signin-start.
  delete claude.signin;
  openai.credential = 'codex';
  openai.credential_info = { kind: 'codex', expires_at: '2099-01-01T00:00:00Z' };
  renderProviderOptions();
  const sel = document.getElementById('fb-provider');
  sel.value = '1'; sel.onchange();
  assert(!startBtn() && otherBtn() && otherBtn().textContent === 'Use a different account',
    'explicit valid-token row must offer #fb-signin-other without #fb-signin-start');

  // 3. With skipSignInWithValidToken=false on an explicitly selected valid-token row,
  //    the button uses the switch label ("Use a different account"), not initial sign-in.
  S.skipSignInWithValidToken = false;
  renderProviderOptions();
  assert(startBtn() && startBtn().textContent === 'Use a different account' && startBtn().hasAttribute('data-prov-signin-other'),
    'explicit valid-token row with skipSignInWithValidToken=false must use switch label, got: ' + (startBtn() ? startBtn().textContent : '<none>'));
});
</script>`

const birthPreselectSkipOffValidTokenPage = substratePageMarkup + `<script type="module">
import { S } from './state.js';
import { renderProviderOptions } from './firstboot.js';
import { assert, run } from './__harness.js';

run(() => {
  // Preselected valid-token subscription with skipSignInWithValidToken=false must still
  // offer "Use a different account" (never clear the row or show initial sign-in).
  S.skipSignInWithValidToken = false;
  S.providers = [
    {
      name: 'Claude (Pro/Max)', endpoint: 'https://api.anthropic.test', models: ['c1'], default_model: 'c1',
      preselect: true, can_sign_in: true, credential: 'claude-code',
      credential_info: { kind: 'claude-code', plan: 'max', expires_at: '2099-01-01T00:00:00Z' },
    },
  ];
  renderProviderOptions();
  const start = document.getElementById('fb-signin-start');
  const other = document.getElementById('fb-signin-other');
  assert(!start, 'preselected valid-token row with skip=false must not show #fb-signin-start');
  assert(other && other.textContent === 'Use a different account',
    'preselected valid-token row with skip=false lost "Use a different account"');
});
</script>`

const birthPreselectNoTokenPage = substratePageMarkup + `<script type="module">
import { S } from './state.js';
import { renderProviderOptions } from './firstboot.js';
import { assert, run } from './__harness.js';

run(() => {
  S.providers = [
    { name: 'Claude (Pro/Max)', endpoint: 'https://api.anthropic.test', models: ['c1'], default_model: 'c1', preselect: true, can_sign_in: true },
  ];
  renderProviderOptions();
  assert(!document.getElementById('fb-signin-start'), 'preselected row without valid token must keep #fb-signin-start hidden');
  assert(!document.getElementById('fb-signin-other'), 'preselected row without valid token must not show #fb-signin-other');
  S.skipSignInWithValidToken = false;
  renderProviderOptions();
  assert(!document.getElementById('fb-signin-start'), 'preselected row without valid token must keep #fb-signin-start hidden when skip=false');
  assert(!document.getElementById('fb-signin-other'), 'preselected row without valid token must not show #fb-signin-other when skip=false');
});
</script>`

const signInProgressNotePage = `<!doctype html><div id="out"></div><script type="module">
import { signInProgress } from './signin.js';
import { assert, run } from './__harness.js';

run(() => {
  const out = document.getElementById('out');
  out.innerHTML = signInProgress({ status: 'pending', manual: true, url: 'https://authority.example/auth' }, 'provider', 'Claude (Pro/Max)');
  const manualCode = out.querySelector('.device-code');
  const manualNote = out.querySelector('[data-signin-browser-note]');
  assert(manualCode && manualCode.textContent.includes('Continue sign-in'), 'manual pending lost link text');
  assert(manualNote && /sign out/i.test(manualNote.textContent) && /private/i.test(manualNote.textContent),
    'manual pending missing browser-session note: ' + (manualNote ? manualNote.textContent : '<none>'));

  out.innerHTML = signInProgress({ status: 'pending', device: { user_code: 'WXYZ-9999', verification_uri: 'https://authority.example/device' } }, 'provider', 'ChatGPT (Plus/Pro)');
  const devCode = out.querySelector('.device-code');
  const devNote = out.querySelector('[data-signin-browser-note]');
  assert(devCode && devCode.textContent.includes('WXYZ-9999'), 'device pending lost user code');
  assert(devNote && /sign out/i.test(devNote.textContent) && /private/i.test(devNote.textContent),
    'device pending missing browser-session note: ' + (devNote ? devNote.textContent : '<none>'));

  out.innerHTML = signInProgress({ status: 'connected' }, 'provider', 'Claude (Pro/Max)');
  assert(!out.querySelector('[data-signin-browser-note]'), 'non-pending state must not render browser-session note');
});
</script>`

const chatQuotaAndProviderBindingJS = `import { report, until } from '/__harness.js';
const problems = [];
const check = (ok, why) => { if (!ok) problems.push(why); };
const tick = () => new Promise(r => setTimeout(r, 30));
const sockets = window.__sockets, sent = window.__sent;
const live = () => sockets.at(-1);
const say = f => live().say(f);
const stats = { born: true, name: 'Mira', version: 'test', build: 'test', ledger_seq: 3, lifetime_ticks: 1, belief_count: 0, intention_count: 0, experience_count: 0, reflection_count: 0 };
const providers = [
  { name: 'Claude (Pro/Max)', api_type: 'anthropic', endpoint: 'https://api.anthropic.test', models: ['claude-sonnet'], default_model: 'claude-sonnet', can_sign_in: true, credential: 'claude-code',
    credential_info: { kind: 'claude-code', plan: 'max', expires_at: '2099-01-01T00:00:00Z' } },
  { name: 'Anthropic', api_type: 'anthropic', endpoint: 'https://api.anthropic.test', models: ['claude-sonnet'], default_model: 'claude-sonnet', can_sign_in: false, has_key: true },
];
const words = (n, role, content) => ({ id: 'w' + n, sequence: String(n), kind: 'message', role, content, turn_id: 't' + n, recorded_at: '2026-11-20T05:0' + n + ':00Z', details: {} });
const answered = new Set();
const held = [];
function readBack() {
  for (let q; (q = sent.filter(f => f.type === 'query' && f.query === 'interaction').at(-1)) && !answered.has(q.request_id);) {
    answered.add(q.request_id);
    const source = q.interaction_query.source;
    const rows = source === 'recorded' ? held : [];
    const fingerprint = 'fp-' + q.request_id;
    say({ type: 'interaction_page', request_id: q.request_id, interaction_window: { fingerprint, has_older: false, has_newer: false },
      interaction_page: { version: 1, source, identity: 'i1', incarnation: source, fingerprint, cursor: '', rows } });
  }
}
const rowAt = id => document.querySelector('#thread-inner > [data-interaction-key="' + CSS.escape(JSON.stringify(['i1', 'recorded', 'recorded', id])) + '"]');
const failureOn = id => { const n = rowAt(id)?.querySelector(':scope > .msg.operator > .turn-failure'); return n ? n.textContent.replace(/\s+/g, ' ').trim() : ''; };

async function run() {
  await until(() => sockets.length > 0);
  sockets[0].open(); await tick();
  say({ type: 'status', stats });
  say({ type: 'continuity', continuity: { mode: 'normal' } });
  say({ type: 'providers', providers });
  say({ type: 'config', config: { llm: { provider: 'Claude (Pro/Max)', resolved_provider: 'Claude (Pro/Max)', model: 'claude-sonnet' } } });
  await tick(); readBack(); await tick();

  const pushMsg = async (n, text) => {
    held.push(words(n, 'operator', text));
    say({ type: 'interaction_changed', source: 'recorded', identity: 'i1', incarnation: 'recorded', latest_id: 'w' + n });
    await until(() => { readBack(); return !!rowAt('w' + n); }, 5000);
    await tick();
  };
  const fail = (n, extra) => say(Object.assign({ type: 'error', message: 'identity error: API returned 429', turn_ref: { identity: 'i1', source: 'recorded', incarnation: 'recorded', id: 'w' + n } }, extra));

  // Case 1: Quota refusal on can_sign_in answering provider -> names provider and offers "Use a different account".
  await pushMsg(1, 'Quota on sign-in provider.');
  fail(1, { turn_failure: 'provider_quota_limited', turn_reason: 'Too Many Requests', turn_provider: 'Claude (Pro/Max)' });
  await tick();
  const f1 = failureOn('w1');
  check(f1.includes('Claude (Pro/Max)') && f1.includes('usage limit') && f1.includes('choose “Use a different account”.'),
    'Case 1 (quota on sign-in provider) wrong wording: "' + f1 + '"');

  // Case 2 (Mismatch A): Configured S.config.llm is Claude (Pro/Max) (can_sign_in=true),
  // but the provider that actually returned the refusal is Anthropic (can_sign_in=false).
  await pushMsg(2, 'Mismatch A: configured sign-in, answering API key.');
  fail(2, { turn_failure: 'provider_quota_limited', turn_reason: 'Too Many Requests', turn_provider: 'Anthropic' });
  await tick();
  const f2 = failureOn('w2');
  check(f2.includes('Anthropic') && f2.includes('usage limit') && !f2.includes('Claude') && !f2.includes('Use a different account'),
    'Case 2 (Mismatch A) bound to configured provider or suggested sign-in switch: "' + f2 + '"');

  // Case 3 (Mismatch B): Configured S.config.llm is Anthropic (can_sign_in=false),
  // but the provider that actually returned the refusal is Claude (Pro/Max) (can_sign_in=true).
  say({ type: 'config', config: { llm: { provider: 'Anthropic', resolved_provider: 'Anthropic', model: 'claude-sonnet' } } });
  await tick();
  await pushMsg(3, 'Mismatch B: configured API key, answering sign-in.');
  fail(3, { turn_failure: 'provider_quota_limited', turn_reason: 'Too Many Requests', turn_provider: 'Claude (Pro/Max)' });
  await tick();
  const f3 = failureOn('w3');
  check(f3.includes('Claude (Pro/Max)') && !f3.includes('Anthropic') && f3.includes('choose “Use a different account”.'),
    'Case 3 (Mismatch B) missed answering sign-in provider hint: "' + f3 + '"');

  // Case 4: Plain throttle 429 on can_sign_in provider -> says try again shortly and names NO account switch.
  say({ type: 'config', config: { llm: { provider: 'Claude (Pro/Max)', resolved_provider: 'Claude (Pro/Max)', model: 'claude-sonnet' } } });
  await tick();
  await pushMsg(4, 'Plain throttle 429.');
  fail(4, { turn_failure: 'provider_rate_limited', turn_reason: 'Too Many Requests', turn_provider: 'Claude (Pro/Max)' });
  await tick();
  const f4 = failureOn('w4');
  check(f4.includes('Claude (Pro/Max)') && /try again shortly/i.test(f4) && !f4.includes('Use a different account') && !f4.includes('usage limit'),
    'Case 4 (plain throttle 429) mislabeled throttle as account limit: "' + f4 + '"');

  // Case 5: Missing turn_provider attribution -> keep generic daemon refusal (never substitute S.config.llm or suggest switching).
  await pushMsg(5, 'Missing attribution quota.');
  fail(5, { turn_failure: 'provider_quota_limited', turn_reason: 'Too Many Requests' });
  await tick();
  const f5 = failureOn('w5');
  check(f5 === 'identity error: API returned 429' && !f5.includes('Claude') && !f5.includes('Use a different account'),
    'Case 5 (missing turn_provider on quota) fabricated configured provider or switch advice: "' + f5 + '"');

  await pushMsg(6, 'Missing attribution rate limit.');
  fail(6, { turn_failure: 'provider_rate_limited', turn_reason: 'Too Many Requests' });
  await tick();
  const f6 = failureOn('w6');
  check(f6 === 'identity error: API returned 429' && !f6.includes('Claude'),
    'Case 6 (missing turn_provider on throttle) fabricated configured provider: "' + f6 + '"');

  // Case 7: With skip_signin_with_valid_token=false, chat quota text matches the exact button
  // rendered in Settings -> Providers ("Sign in with Claude"), and following the hint into Settings
  // finds that exact button label; toggling the preference back matches "Use a different account".
  say({ type: 'providers', providers, skip_signin_with_valid_token: false });
  await tick();
  await pushMsg(7, 'Quota with skip_signin_with_valid_token off.');
  fail(7, { turn_failure: 'provider_quota_limited', turn_reason: 'Too Many Requests', turn_provider: 'Claude (Pro/Max)' });
  await tick();
  const f7 = failureOn('w7');
  check(f7.includes('Claude (Pro/Max)') && f7.includes('choose “Sign in with Claude”.') && !f7.includes('Use a different account'),
    'Case 7 (skip=false) named button absent from Settings: "' + f7 + '"');
  location.hash = '#/settings/model/providers';
  await until(() => !!document.querySelector('#settings-stack [data-prov-row="0"]'), 5000);
  document.querySelector('#settings-stack [data-prov-row="0"]').click();
  await until(() => !!document.querySelector('#settings-stack [data-prov-signin]'), 5000);
  const btnOff = document.querySelector('#settings-stack [data-prov-signin]');
  check(btnOff && btnOff.textContent.trim() === 'Sign in with Claude' && f7.includes(btnOff.textContent.trim()),
    'Settings button with skip=false did not match chat hint: btn="' + (btnOff ? btnOff.textContent : '<none>') + '" hint="' + f7 + '"');
  say({ type: 'providers', providers, skip_signin_with_valid_token: true });
  await until(() => document.querySelector('#settings-stack [data-prov-signin]')?.textContent.trim() === 'Use a different account', 5000);
  const btnOn = document.querySelector('#settings-stack [data-prov-signin]');
  check(btnOn && btnOn.textContent.trim() === 'Use a different account' && f1.includes(btnOn.textContent.trim()),
    'Settings button with skip=true did not match Case 1 chat hint: btn="' + (btnOn ? btnOn.textContent : '<none>') + '" hint="' + f1 + '"');

  report(problems.length ? 'FAIL:\n  - ' + problems.join('\n  - ') : 'OK');
}
run().catch(e => report('FAIL: ' + ((e && e.message) || e)));
`

const birthQuotaAndThrottleJS = `import { report, until } from '/__harness.js';
const problems = [];
const check = (ok, why) => { if (!ok) problems.push(why); };
const tick = () => new Promise(r => setTimeout(r, 30));
const sockets = window.__sockets;
const live = () => sockets.at(-1);
const say = f => live().say(f);

async function run() {
  await until(() => sockets.length > 0);
  sockets[0].open(); await tick();
  say({ type: 'status', stats: { born: false } });
  await until(() => document.getElementById('fb-birth')?.onclick, 6000);
  say({ type: 'providers', providers: [
    { name: 'Claude (Pro/Max)', endpoint: 'https://api.anthropic.test', models: ['c1'], default_model: 'c1', preselect: true, can_sign_in: true, credential: 'claude-code',
      credential_info: { kind: 'claude-code', plan: 'max', expires_at: '2099-01-01T00:00:00Z' } },
    { name: 'OpenAI', endpoint: 'https://api.openai.test', models: ['g1'], default_model: 'g1', can_sign_in: true, credential: 'codex',
      credential_info: { kind: 'codex', expires_at: '2099-01-01T00:00:00Z' } },
    { name: 'Anthropic', endpoint: 'https://api.anthropic.test', models: ['c1'], default_model: 'c1', can_sign_in: false, has_key: true },
  ]});
  await tick();
  const result = () => (document.getElementById('fb-result')?.textContent || '').trim();

  // 1. Birth quota refusal on selected can_sign_in provider with valid token -> appends switch hint under daemon text.
  say({ type: 'error', message: 'genesis failed: API returned 429: insufficient_quota', turn_failure: 'provider_quota_limited', turn_reason: 'Too Many Requests', turn_provider: 'Claude (Pro/Max)' });
  await tick();
  const r1 = result();
  check(r1.includes('genesis failed: API returned 429: insufficient_quota') && r1.includes('Claude (Pro/Max)') && r1.includes('Choose “Use a different account” above, then press Begin again.'),
    'birth quota on selected sign-in provider did not append switch hint under daemon text: "' + r1 + '"');

  // 2. Birth quota refusal naming a DIFFERENT sign-in-capable provider than the selected row -> must NOT point to selected row's switch button.
  say({ type: 'error', message: 'genesis failed: API returned 429: insufficient_quota', turn_failure: 'provider_quota_limited', turn_reason: 'Too Many Requests', turn_provider: 'OpenAI' });
  await tick();
  const r2diff = result();
  check(r2diff === 'genesis failed: API returned 429: insufficient_quota' && !r2diff.includes('Use a different account'),
    'birth quota naming different sign-in provider pointed to selected row switch button: "' + r2diff + '"');

  // 3. Birth quota refusal whose answering provider cannot sign in (even while Claude is selected) -> daemon text only, no switch hint.
  say({ type: 'error', message: 'genesis failed: API returned 429: credit balance', turn_failure: 'provider_quota_limited', turn_reason: 'Too Many Requests', turn_provider: 'Anthropic' });
  await tick();
  const r2 = result();
  check(r2 === 'genesis failed: API returned 429: credit balance' && !r2.includes('Use a different account'),
    'birth quota on non-sign-in provider appended switch hint: "' + r2 + '"');

  // 4. Birth quota refusal with MISSING turn_provider attribution -> daemon text only (never substitute selectedProvider).
  say({ type: 'error', message: 'genesis failed: API returned 429: quota', turn_failure: 'provider_quota_limited', turn_reason: 'Too Many Requests' });
  await tick();
  const r2miss = result();
  check(r2miss === 'genesis failed: API returned 429: quota' && !r2miss.includes('Claude') && !r2miss.includes('Use a different account'),
    'birth quota missing turn_provider substituted selectedProvider: "' + r2miss + '"');

  // 5. Birth plain throttle 429 with attribution -> appends try again shortly, names NO account switch.
  say({ type: 'error', message: 'genesis failed: API returned 429: rate_limit_error', turn_failure: 'provider_rate_limited', turn_reason: 'Too Many Requests', turn_provider: 'Claude (Pro/Max)' });
  await tick();
  const r3 = result();
  check(r3.includes('genesis failed: API returned 429: rate_limit_error') && r3.includes('Claude (Pro/Max)') && /try again shortly/i.test(r3) && !r3.includes('Use a different account'),
    'birth plain throttle 429 wrong wording: "' + r3 + '"');

  // 6. Birth plain throttle 429 with MISSING turn_provider attribution -> daemon text only (never substitute selectedProvider).
  say({ type: 'error', message: 'genesis failed: API returned 429: slow down', turn_failure: 'provider_rate_limited', turn_reason: 'Too Many Requests' });
  await tick();
  const r3miss = result();
  check(r3miss === 'genesis failed: API returned 429: slow down' && !r3miss.includes('Claude'),
    'birth throttle missing turn_provider substituted selectedProvider: "' + r3miss + '"');

  // 7. while preselected + valid token + pending manual attempt (before explicit action),
  // manual completion stays hidden and "Use a different account" is offered; pressing it reveals
  // start + cancel (and hides #fb-signin-other), after which birth quota keeps daemon text only.
  say({ type: 'providers', providers: [
    { name: 'Claude (Pro/Max)', endpoint: 'https://api.anthropic.test', models: ['c1'], default_model: 'c1', preselect: true, can_sign_in: true, credential: 'claude-code',
      credential_info: { kind: 'claude-code', plan: 'max', expires_at: '2099-01-01T00:00:00Z' },
      signin: { status: 'pending', manual: true, url: 'https://authority.example/auth' } },
    { name: 'OpenAI', endpoint: 'https://api.openai.test', models: ['g1'], default_model: 'g1', can_sign_in: true, credential: 'codex',
      credential_info: { kind: 'codex', expires_at: '2099-01-01T00:00:00Z' } },
    { name: 'Anthropic', endpoint: 'https://api.anthropic.test', models: ['c1'], default_model: 'c1', can_sign_in: false, has_key: true },
  ]});
  await tick();
  check(!!document.getElementById('fb-signin-other') && !document.getElementById('fb-signin-cancel') && !document.querySelector('[data-signin-complete-form]'),
    'preselected valid+pending expected hidden manual completion and visible #fb-signin-other');
  document.getElementById('fb-signin-other').click();
  await tick();
  check(!!document.getElementById('fb-signin-start') && !!document.getElementById('fb-signin-cancel') && !document.getElementById('fb-signin-other'),
    'pending birth row after clicking Use a different account expected start+cancel without #fb-signin-other');
  say({ type: 'error', message: 'genesis failed: API returned 429: insufficient_quota', turn_failure: 'provider_quota_limited', turn_reason: 'Too Many Requests', turn_provider: 'Claude (Pro/Max)' });
  await tick();
  const rPending = result();
  check(rPending === 'genesis failed: API returned 429: insufficient_quota' && !rPending.includes('Use a different account'),
    'birth quota during pending sign-in pointed to hidden "Use a different account" button: "' + rPending + '"');

  report(problems.length ? 'FAIL:\n  - ' + problems.join('\n  - ') : 'OK');
}
run().catch(e => report('FAIL: ' + ((e && e.message) || e)));
`

func TestBirthValidTokenOffersSwitchAndHidesStartOnPreselect(t *testing.T) {
	t.Run("valid_token_preselected_and_explicit", func(t *testing.T) {
		runPageInEngines(t, birthAccountSwitchPage, substrateModules(t))
	})
	t.Run("valid_token_preselected_with_skip_off", func(t *testing.T) {
		runPageInEngines(t, birthPreselectSkipOffValidTokenPage, substrateModules(t))
	})
	t.Run("preselected_without_token_keeps_both_hidden", func(t *testing.T) {
		runPageInEngines(t, birthPreselectNoTokenPage, substrateModules(t))
	})
}

func TestSignInProgressShowsBrowserSessionNote(t *testing.T) {
	runPageInEngines(t, signInProgressNotePage, substrateModules(t))
}

func TestTurnAndBirthRateLimitVsQuotaCopyAndProviderBinding(t *testing.T) {
	t.Run("chat_quota_vs_throttle_and_provider_binding", func(t *testing.T) {
		runStatusMeasurement(t, statusFakeSocketJS, chatQuotaAndProviderBindingJS)
	})
	t.Run("birth_quota_vs_throttle_and_provider_binding", func(t *testing.T) {
		runStatusMeasurement(t, statusFakeSocketJS, birthQuotaAndThrottleJS)
	})
}
