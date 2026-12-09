package dashboard

import "testing"

const birthPreselectValidPendingJS = `import { report, until } from '/__harness.js';
const problems = [];
const check = (ok, why) => { if (!ok) problems.push(why); };
const tick = () => new Promise(r => setTimeout(r, 40));
const sockets = window.__sockets;
const live = () => sockets.at(-1);
const say = f => live().say(f);
const sent = () => (window.__sent || []);

async function run() {
  await until(() => sockets.length > 0);
  sockets[0].open(); await tick();
  say({ type: 'status', stats: { born: false } });
  await until(() => document.getElementById('fb-birth')?.onclick, 6000);
  say({ type: 'providers', providers: [
    { name: 'Claude (Pro/Max)', endpoint: 'https://api.anthropic.test', models: ['c1'], default_model: 'c1', preselect: true, can_sign_in: true, credential: 'claude-code',
      credential_info: { kind: 'claude-code', plan: 'max', expires_at: '2099-01-01T00:00:00Z' },
      signin: { status: 'pending', manual: true, url: 'https://authority.example/auth-pending-d526', prompt: 'Paste the code' } },
    { name: 'OpenAI', endpoint: 'https://api.openai.test', models: ['g1'], default_model: 'g1', can_sign_in: true, credential: 'codex' },
  ]});
  await tick();

  // 1. Before any explicit action: manual completion and cancel MUST stay hidden,
  //    while "Use a different account" (#fb-signin-other) is visible.
  const otherBtn = document.getElementById('fb-signin-other');
  const startBtn = document.getElementById('fb-signin-start');
  const cancelBtn = document.getElementById('fb-signin-cancel');
  const manualForm = document.querySelector('form[data-signin-complete]');
  const signinText = (document.getElementById('fb-signin')?.textContent || '').trim();
  check(!!otherBtn && otherBtn.textContent.trim() === 'Use a different account',
    'expected visible "Use a different account" (#fb-signin-other) on preselect+valid+pending, got: ' + JSON.stringify(signinText));
  check(!manualForm && !cancelBtn && !startBtn && !signinText.includes('auth-pending-d526'),
    'manual completion was exposed before explicit action on preselect+valid+pending: ' + JSON.stringify(signinText));

  const beforeSent = sent().filter(m => m.type === 'provider_signin').length;

  // 2. Explicit reveal via either "Use a different account" OR selecting the provider.
  if (REVEAL_VIA === 'use-different-account') {
    if (otherBtn) otherBtn.click();
  } else {
    const recRadio = document.querySelector('input[name="fb-model-choice"][value="rec"]');
    check(!!recRadio, 'missing preselected rec radio');
    if (recRadio) recRadio.click();
  }
  await tick();

  const afterSent = sent().filter(m => m.type === 'provider_signin').length;
  check(afterSent === beforeSent,
    'pending manual attempt was dropped/restarted (sent ' + (afterSent - beforeSent) + ' provider_signin frames)');

  const revealedForm = document.querySelector('form[data-signin-complete]');
  const revealedCancel = document.getElementById('fb-signin-cancel');
  const revealedLink = document.querySelector('#fb-signin a[href="https://authority.example/auth-pending-d526"]');
  check(!!revealedForm && !!revealedCancel && !!revealedLink,
    'pending manual attempt was not re-offered after ' + REVEAL_VIA + ': html=' + JSON.stringify(document.getElementById('fb-signin')?.innerHTML || ''));

  report(problems.length ? 'FAIL:\n  - ' + problems.join('\n  - ') : 'OK');
}
run().catch(e => report('FAIL: ' + ((e && e.message) || e)));
`

func TestBirthPreselectValidTokenHidesPendingManualUntilExplicit(t *testing.T) {
	for _, via := range []string{"use-different-account", "select-provider"} {
		t.Run(via, func(t *testing.T) {
			runStatusMeasurement(t, statusFakeSocketJS, "const REVEAL_VIA = '"+via+"';\n"+birthPreselectValidPendingJS)
		})
	}
}
