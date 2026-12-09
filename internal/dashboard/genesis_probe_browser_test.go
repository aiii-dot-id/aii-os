package dashboard

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
)

func TestSlowBirthAnswersForegroundProbeAndPreservesGreetingOrder(t *testing.T) {
	runDashboardInEachEngine(t, func(t *testing.T) *Server {
		entered := make(chan struct{})
		release := make(chan struct{})
		var enterOnce, releaseOnce sync.Once
		var turnActiveCalls atomic.Int32
		var wsAdmissions atomic.Int32
		var genesisCalls atomic.Int32
		var s *Server

		live := &WSHandler{
			GetStats: func() (*StatsResponse, error) {
				return &StatsResponse{Born: true, Name: "BornFixture"}, nil
			},
			GetConfig: func() *ConfigState {
				return &ConfigState{Genesis: GenesisConfigState{}}
			},
			GetProviders: func() ProviderDirectory {
				return ProviderDirectory{Providers: []ProviderInfo{
					{Name: "OpenAI", Endpoint: "https://api.openai.test/v1", Models: []string{"o-small"}, DefaultModel: "o-small", Chat: true, Preselect: true, HasKey: true},
				}}
			},
		}

		first := &WSHandler{
			GetStats: func() (*StatsResponse, error) {
				return &StatsResponse{Born: false}, nil
			},
			GetConfig: func() *ConfigState {
				return &ConfigState{Genesis: GenesisConfigState{}}
			},
			GetProviders: func() ProviderDirectory {

				if turnActiveCalls.Load() >= 2 {
					<-entered
					releaseOnce.Do(func() { close(release) })
				}
				return ProviderDirectory{Providers: []ProviderInfo{
					{Name: "OpenAI", Endpoint: "https://api.openai.test/v1", Models: []string{"o-small"}, DefaultModel: "o-small", Chat: true, Preselect: true, HasKey: true},
				}}
			},
			DiscoverModels: func(provider, baseURL, apiKey string) ([]string, bool, error) {
				return []string{"o-small"}, false, nil
			},
			TurnActive: func() bool {
				turnActiveCalls.Add(1)
				return false
			},
			HandleGenesis: func(ctx context.Context, req *GenesisRequest) (string, error) {
				genesisCalls.Add(1)
				enterOnce.Do(func() { close(entered) })
				select {
				case <-release:
				case <-ctx.Done():
					return "", ctx.Err()
				}
				s.SwapHandler(live)
				return "First words after foreground probe.", nil
			},
		}

		s = New("127.0.0.1", 0, first)
		s.wsAdmitHook = func() { wsAdmissions.Add(1) }
		t.Cleanup(func() {
			releaseOnce.Do(func() { close(release) })
			_ = s.Shutdown(context.Background())
			if got := wsAdmissions.Load(); got != 1 {
				t.Errorf("server admitted %d WebSocket connection(s) during slow birth; want 1 (healthy connection must not be retired)", got)
			}
			if got := genesisCalls.Load(); got != 1 {
				t.Errorf("HandleGenesis entered %d time(s); want 1", got)
			}
		})
		return s
	}, "/", `
const report = text => fetch('/__result', { method: 'POST', body: text, keepalive: true });
const fail = m => report('FAIL: ' + m);
const until = (fn, ms = 10000, label = 'condition') => new Promise((resolve, reject) => {
  const end = Date.now() + ms;
  const tick = () => {
    try {
      if (fn()) return resolve();
    } catch (e) {
      return reject(e);
    }
    if (Date.now() > end) return reject(new Error('timed out waiting for ' + label));
    setTimeout(tick, 20);
  };
  tick();
});

// Observe ws.js's 8000ms foreground probe timer without altering real timer behavior.
const origSetTimeout = window.setTimeout.bind(window);
const origClearTimeout = window.clearTimeout.bind(window);
const probeTimers = new Map();
let probeTimerCount = 0;
let probeTimerCleared = 0;
window.setTimeout = (fn, delay, ...args) => {
  const id = origSetTimeout(fn, delay, ...args);
  if (delay === 8000) {
    probeTimerCount++;
    probeTimers.set(id, { id, fn, args });
  }
  return id;
};
window.clearTimeout = id => {
  if (probeTimers.delete(id)) probeTimerCleared++;
  return origClearTimeout(id);
};

(async () => {
  const { S } = await import('/state.js');
  const { send, query } = await import('/ws.js');

  // Wait for firstboot screen to mount with the fixture provider preselected and Begin enabled.
  await until(() => {
    const fb = document.getElementById('firstboot');
    const btn = document.getElementById('fb-birth');
    return fb && fb.classList.contains('on') && btn && !btn.disabled;
  }, 10000, 'firstboot Begin enabled');

  // Observe every status frame and the birth greeting response directly on ws.js's hooks.
  let statusCount = 0;
  const prevRecordNamed = S.recordNamed;
  S.recordNamed = () => {
    statusCount++;
    if (prevRecordNamed) prevRecordNamed();
  };
  let greetingAt = null;
  const prevTurnEnded = S.turnEnded;
  S.turnEnded = () => {
    greetingAt = {
      identityExists: !!S.identityExists,
      name: (S.stats && S.stats.name) || '',
      firstbootOn: document.getElementById('firstboot').classList.contains('on'),
    };
    if (prevTurnEnded) prevTurnEnded();
  };

  const btn = document.getElementById('fb-birth');
  const statusBeforeBirth = statusCount;
  btn.click();
  await until(() => btn.disabled && btn.textContent === 'Beginning…', 5000, 'Beginning state');

  // Simulate returning to foreground while HandleGenesis is still blocked on the server.
  let vis = 'hidden';
  Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => vis });
  document.dispatchEvent(new Event('visibilitychange'));
  vis = 'visible';
  document.dispatchEvent(new Event('visibilitychange'));

  await until(() => probeTimerCount >= 1, 5000, 'foreground probe timer armed');

  // Wait up to 2000ms for the real server to answer the probe and ws.js to clear its 8000ms timer.
  const probeDeadline = Date.now() + 2000;
  while (probeTimerCleared < 1 && Date.now() < probeDeadline) {
    await new Promise(r => origSetTimeout(r, 25));
  }
  if (probeTimerCleared < 1) {
    // Trigger the pending 8000ms expiry callback immediately to demonstrate the exact retirement fault.
    for (const t of [...probeTimers.values()]) {
      probeTimers.delete(t.id);
      origClearTimeout(t.id);
      t.fn(...t.args);
    }
    const resultText = (document.getElementById('fb-result') || { textContent: '' }).textContent;
    return fail('foreground probe went unanswered during slow birth; 8000ms timer retired healthy socket (connected=' + S.connected + ', fb-result=' + JSON.stringify(resultText) + ')');
  }

  // Wait for the post-probe status readback (born=false) to arrive and confirm birth UI stayed intact.
  await until(() => statusCount > statusBeforeBirth, 5000, 'post-probe status readback');
  if (!S.connected) {
    return fail('socket did not stay connected across foreground probe');
  }
  if (!btn.disabled || btn.textContent !== 'Beginning…') {
    return fail('post-probe readback disrupted Beginning state: disabled=' + btn.disabled + ' text=' + JSON.stringify(btn.textContent));
  }
  const midResult = (document.getElementById('fb-result') || { textContent: '' }).textContent;
  if (/dropped|Reload/i.test(midResult)) {
    return fail('unexpected disconnect message shown while probe succeeded: ' + midResult);
  }

  // the server refuses the duplicate with its own request_id, and the originating page must
  // keep "Beginning…" and #fb-birth disabled rather than letting beginAgain reset the form.
  const statusBeforeDup = statusCount;
  const dupID = send({
    type: 'genesis',
    genesis: { provider: 'OpenAI', model: 'o-small', api_key: 'test-key-value', endpoint: 'https://api.openai.test/v1' },
  });
  if (!dupID) return fail('could not send same-socket duplicate genesis frame');
  // Follow with a status query on the same FIFO socket so we know the duplicate refusal was already processed.
  query('status');
  await until(() => statusCount > statusBeforeDup, 5000, 'post-duplicate status readback');
  if (!btn.disabled || btn.textContent !== 'Beginning…') {
    return fail('same-socket duplicate refusal reset Beginning state: disabled=' + btn.disabled + ' text=' + JSON.stringify(btn.textContent) + ' result=' + JSON.stringify((document.getElementById('fb-result') || { textContent: '' }).textContent));
  }
  if (/already in progress/i.test((document.getElementById('fb-result') || { textContent: '' }).textContent)) {
    return fail('same-socket duplicate refusal overwrote fb-result during active birth');
  }

  // Signal the fixture server to release HandleGenesis and verify status arrives strictly before greeting.
  query('providers');
  await until(() => greetingAt !== null, 10000, 'birth greeting response');

  if (!greetingAt.identityExists || greetingAt.name !== 'BornFixture' || greetingAt.firstbootOn) {
    return fail('status did not land before greeting response on the same connection: ' + JSON.stringify(greetingAt));
  }
  if (!S.connected || !S.identityExists || document.getElementById('firstboot').classList.contains('on')) {
    return fail('birth did not complete cleanly on the original connection: connected=' + S.connected + ' identityExists=' + S.identityExists);
  }
  report('OK');
})().catch(e => fail((e && e.message) || String(e)));
`)
}
