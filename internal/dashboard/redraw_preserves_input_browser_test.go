package dashboard

import (
	"encoding/json"
	"strings"
	"testing"
)

const redrawPrebootJS = `
(function () {
  const sockets = [];
  window.__wsSockets = sockets;
  class FakeSocket {
    constructor(url) {
      this.url = url;
      this.readyState = 0;
      this.sent = [];
      sockets.push(this);
    }
    send(raw) {
      try { this.sent.push(JSON.parse(raw)); } catch (_) { this.sent.push(raw); }
    }
    close() {
      this.readyState = 3;
      if (this.onclose) this.onclose({});
    }
    open() {
      this.readyState = 1;
      if (this.onopen) this.onopen({});
    }
    say(msg) {
      if (this.onmessage) this.onmessage({ data: JSON.stringify(msg) });
    }
  }
  FakeSocket.CONNECTING = 0;
  FakeSocket.OPEN = 1;
  FakeSocket.CLOSING = 2;
  FakeSocket.CLOSED = 3;
  window.WebSocket = FakeSocket;

  // Controllable Notification stub for async wireNotify post-acknowledgement checks.
  window.__notifyGate = {
    permission: 'default',
    resolve: null,
    pending: 0,
  };
  window.Notification = class FakeNotification {
    static get permission() { return window.__notifyGate.permission; }
    static requestPermission() {
      window.__notifyGate.pending++;
      return new Promise(res => {
        window.__notifyGate.resolve = p => {
          window.__notifyGate.permission = p;
          res(p);
        };
      });
    }
    constructor() {}
    close() {}
  };

  // Deterministic clipboard capture across headless engines.
  window.__copied = [];
  try {
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: {
        writeText(text) {
          window.__copied.push(String(text));
          return Promise.resolve();
        },
      },
    });
  } catch (_) {}
})();
`

const redrawOracleJS = `
import { report, until } from '/__harness.js';
import { S } from '/state.js';

export { report, until, S };

export function baseConfig(rev = 0) {
  return {
    secrets_ok: true,
    llm: {
      provider: 'fixture',
      model: 'base',
      resolved_provider: 'fixture',
      resolved_model: 'live-model-' + rev,
      timeout_seconds: 120 + rev,
      probe_timeout_seconds: 20,
      thinking_effort: 'medium',
      effort_choice: { levels: ['low', 'medium', 'high'], in_force: 'medium', checked: [] },
    },
    prompt: { max_tokens: 1000 + rev, recent_turns: 5 + rev },
    dashboard: {
      host: '127.0.0.1',
      port: 8180 + rev,
      tls: false,
      require_token: true,
      settings: [{ key: 'dashboard.port', value: String(8180 + rev), set: true }],
    },
    database: {
      preferred: 'sqlite',
      active: 'sqlite',
      dictionary_bytes: 1024 + rev,
    },
    witness: {
      url: 'https://witness.example',
      interval_events: 10 + rev,
      request_bytes_usual: 65536,
      request_bytes_max: 0,
    },
    identity: {
      db_format: 'sqlite',
      db_active_format: 'sqlite',
      db_dictionary_bytes: 1024 + rev,
    },
    logs: {
      dir: '/var/log/aii',
      max_backups: 3 + rev,
      compress_days: 7,
      max_bytes: 1048576,
      max_total_bytes: 10485760,
    },
    updates: {
      auto_install: false,
      check_interval_hours: 6 + rev,
      settings: [{ key: 'updates.check_interval_hours', value: 6 + rev, usual: 6, unit: 'hours', min: 1, max: 168 }],
    },
    cognition: {
      morning_brief_at: '08:00',
      morning_brief_default: '08:00',
      input_budget: 40000 + rev * 100,
      input_budget_source: 'derived',
      conditions: [{ facility: 'reflect', kind: 'ok', said: 'pass-' + rev, at: '2026-11-28T10:00:00Z' }],
      settings: [
        { key: 'agency.rhythm_seconds', value: 600 + rev, usual: 600, unit: 'seconds', min: 60, max: 3600 },
        { key: 'llm.timeout_seconds', value: 120 + rev, usual: 120, unit: 'seconds', min: 10, max: 600, per_model: 'model', overrides: [] },
        { key: 'updates.check_interval_hours', value: 6 + rev, usual: 6, unit: 'hours', min: 1, max: 168 },
      ],
    },
    plugins: {
      permission_level: 'ask',
      catalog_url: 'https://catalog.example/index.json',
      catalog_refresh_hours: 12 + rev,
      runtime_max_depth: 4 + rev,
      runtime_max_files: 64,
      runtime_kept: 8,
    },
    speech: {
      stt: { provider: 'acme-speech', model: 'whisper-1', language: 'en' },
      tts: { provider: 'acme-speech', model: 'tts-1', voice: 'nova', language: 'en', monthly_characters: 10 + rev },
      echo_mode: 'auto',
      speakers_mode: 'any',
      services: [
        { name: 'acme-speech', label: 'Acme Speech', api_type: 'openai', key_stored: false, speech: { stt: true, tts: true } },
        { name: 'beta-speech', label: 'Beta Speech', api_type: 'openai', key_stored: false, speech: { stt: true, tts: true } },
      ],
    },
    public_name: {
      name: 'aria.aiii.id',
      state: 'active',
      route: 'direct',
      route_addresses_mode: 'list',
      route_addresses: ['192.168.1.10'],
      available_addresses: ['192.168.1.10', '10.0.0.5'],
      notice: 'route-rev-' + rev,
    },
    contacts: [
      { name: 'Alice', channel: 'email', address: 'alice@example.com' },
      { name: 'Bob-rev-' + rev, channel: 'sms', address: '+15550100' },
    ],
    contact_channels: ['email', 'sms', 'signal'],
    backup_keep: 10 + rev,
    backup_verify_daily: true,
  };
}

export function baseProviders(rev = 0) {
  return [
    {
      name: 'fixture',
      default: true,
      api_type: 'openai',
      base_url: 'https://api.example/v1',
      models: ['base', 'draft', 'deep'],
      default_model: 'base',
      chat: true,
      thinking_efforts: ['low', 'medium', 'high'],
      note: 'prov-rev-' + rev,
    },
    {
      name: 'backup',
      default: false,
      api_type: 'anthropic',
      base_url: 'https://backup.example/v1',
      models: ['sonnet', 'haiku'],
      default_model: 'sonnet',
      chat: true,
      thinking_efforts: ['low', 'high'],
    },
  ];
}

export function attachFixtureFile(input, filename = 'escrow-fixture.age', content = 'escrow-fixture-bytes') {
  const dt = new DataTransfer();
  dt.items.add(new File([content], filename, { type: 'application/octet-stream' }));
  input.files = dt.files;
  return Boolean(input.files && input.files.length === 1 && input.files[0].name === filename);
}

export async function bootApp({ born = true, hash = '#/chat' } = {}) {
  if (hash) location.hash = hash;
  await until(() => window.__wsSockets.length > 0, 5000);
  const sock = window.__wsSockets[0];
  sock.open();
  if (born) {
    sock.say({
      type: 'status',
      stats: {
        born: true,
        name: 'Aria',
        ledger_seq: 42,
        uptime: '1h 0m',
        version: '0.2.3-test',
        build: 'dev',
        belief_count: 3,
        experience_count: 3,
        reflection_count: 1,
        intention_count: 1,
        lifetime_ticks: 10,
      },
    });
    sock.say({ type: 'continuity', continuity: { mode: 'ok', ledger_seq: 42, anchored_seq: 40, witnessed_at: '2026-11-28T16:00:00Z', witness_url: 'https://witness.example' } });
    sock.say({ type: 'providers', providers: baseProviders(0) });
    sock.say({ type: 'config', config: baseConfig(0) });
  } else {
    sock.say({ type: 'status', stats: { born: false, name: '' } });
    sock.say({ type: 'providers', providers: baseProviders(0) });
  }
  return sock;
}

export async function go(hash, waitSel) {
  location.hash = hash;
  await until(
    () => document.querySelector(waitSel) && ![...document.querySelectorAll('link[rel="stylesheet"]')].some(l => !l.sheet),
    6000
  );
  await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
  return document.querySelector(waitSel);
}

function elemLabel(el) {
  if (!el) return 'null';
  return (el.tagName || '#node') + (el.id ? '#' + el.id : '');
}

// Removal-observing redraw oracle.
// Observes from root.parentNode (or document.body) so replacement of root
// itself is caught too, and collects BOTH asynchronous callback records AND
// synchronous takeRecords() so awaiting a frame never drops microtask-delivered
// MutationObserver records.
export async function checkRedraw(failures, name, opts) {
  const { root, target, menu, frames, expectFocus, checkState, checkSibling, checkAction } = opts;
  if (!root || !target) {
    failures.push(name + ': missing required root or target before frames');
    return;
  }
  const orig = target;
  if (expectFocus && document.activeElement !== orig) {
    const clientRects = typeof orig.getClientRects === 'function' ? orig.getClientRects().length : -1;
    const pendingSheets = [...document.querySelectorAll('link[rel="stylesheet"]')].filter(l => !l.sheet).map(l => l.getAttribute('href'));
    failures.push(
      name + ' [rig precondition]: focus did not land on ' + elemLabel(orig) +
      ' before frames (activeElement=' + elemLabel(document.activeElement) +
      ', hasFocus=' + document.hasFocus() +
      ', clientRects=' + clientRects +
      ', pendingSheets=' + JSON.stringify(pendingSheets) + ')'
    );
    return;
  }
  const observeRoot = root.parentNode || document.body;
  const ancestors = new Set();
  for (let cur = orig; cur && cur !== observeRoot; cur = cur.parentNode) ancestors.add(cur);

  const removals = [];
  const readds = [];
  let stepLabel = 'init';
  const processRootRecords = list => {
    for (const r of list) {
      for (const n of r.removedNodes) {
        if (n === orig || ancestors.has(n) || (n.contains && n.contains(orig))) {
          removals.push(stepLabel + ':' + (n.nodeName || '#node') + (n.id ? '#' + n.id : ''));
        }
      }
      for (const n of r.addedNodes) {
        if (n === orig || (n.contains && n.contains(orig))) {
          readds.push(stepLabel + ':' + (n.nodeName || '#node') + (n.id ? '#' + n.id : ''));
        }
      }
    }
  };
  const rootWatch = new MutationObserver(processRootRecords);
  rootWatch.observe(observeRoot, { childList: true, subtree: true });

  let menuMutations = 0;
  let menuWatch = null;
  if (menu) {
    const processMenuRecords = list => { menuMutations += list.length; };
    menuWatch = new MutationObserver(processMenuRecords);
    menuWatch.observe(menu, { childList: true, subtree: true, characterData: true });
  }

  const flush = () => {
    processRootRecords(rootWatch.takeRecords());
    if (menuWatch) menuMutations += menuWatch.takeRecords().length;
  };

  for (let i = 0; i < frames.length; i++) {
    stepLabel = 'step' + (i + 1);
    await frames[i](i + 1);
    flush();
  }
  // Allow any trailing microtask delivery to flush before disconnecting.
  await Promise.resolve();
  flush();
  rootWatch.disconnect();
  if (menuWatch) menuWatch.disconnect();

  if (removals.length > 0 || readds.length > 0) {
    failures.push(name + ' [I1 detach]: removed=[' + removals.join(',') + '] readded=[' + readds.join(',') + ']');
  } else if (!orig.isConnected || !observeRoot.contains(orig)) {
    failures.push(name + ' [I1 disconnected]: original node left observed root');
  }
  if (menu && menuMutations > 0) {
    failures.push(name + ' [I2 menu rewrite]: ' + menuMutations + ' mutations on unchanged options');
  }
  if (checkState) {
    const err = checkState(orig);
    if (err) failures.push(name + ' [I3 state]: ' + err);
  }
  if (checkSibling) {
    const err = checkSibling(root);
    if (err) failures.push(name + ' [I4 sibling]: ' + err);
  }
  if (checkAction) {
    const err = await checkAction(orig);
    if (err) failures.push(name + ' [I5 action]: ' + err);
  }
}

export function finish(failures) {
  if (failures.length === 0) {
    report('OK');
  } else {
    report('FAIL: ' + failures.join(' | '));
  }
}
`

func redrawTestPage(t *testing.T) string {
	t.Helper()
	raw, err := staticFS.ReadFile("static/index.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(raw)
	const bootAnchor = `<script src="./theme-boot.js"></script>`
	if !strings.Contains(html, bootAnchor) {
		t.Fatalf("static/index.html missing %q", bootAnchor)
	}
	html = strings.Replace(html, bootAnchor, `<script src="/__redraw_preboot.js"></script>`+"\n"+bootAnchor, 1)
	const endAnchor = `</body>`
	if !strings.Contains(html, endAnchor) {
		t.Fatalf("static/index.html missing %q", endAnchor)
	}
	html = strings.Replace(html, endAnchor, `<script type="module" src="/__redraw_driver.js"></script>`+"\n"+endAnchor, 1)
	return html
}

func redrawTestModules(t *testing.T, driverJS string) map[string][]byte {
	t.Helper()
	recordRows, _ := json.Marshal(map[string]any{
		"rows": []map[string]any{
			{"seq": 1, "type": "identity.birth", "time": "2026-11-01T10:00:00Z", "actor": "os", "head": map[string]any{"name": "Aria"}},
			{"seq": 41, "type": "belief.upsert", "time": "2026-11-28T09:00:00Z", "actor": "identity", "head": map[string]any{"statement": "clarity matters"}},
			{"seq": 42, "type": "experience.create", "time": "2026-11-28T10:00:00Z", "actor": "identity", "head": map[string]any{"content": "tested redraw"}},
		},
		"more": false,
	})
	inForceBody, _ := json.Marshal(map[string]any{
		"settings": []map[string]any{
			{"key": "agency.rhythm_seconds", "value": "600", "usual": "600", "stated": false},
			{"key": "prompt.max_tokens", "value": "2000", "usual": "1000", "stated": true},
			{"key": "witness_server.interval_events", "value": "10", "usual": "10", "stated": false},
		},
		"file_unread": "",
	})
	return map[string][]byte{
		"/__redraw_preboot.js": []byte(redrawPrebootJS),
		"/__redraw_oracle.js":  []byte(redrawOracleJS),
		"/__redraw_driver.js":  []byte(driverJS),
		"/custom.js":           []byte("export {};\n"),
		"/theme.css":           []byte(""),
		"/layout.css":          []byte(""),
		"/fonts/fonts.css":     []byte(""),
		"/custom.css":          []byte(""),
		"/record?before=2":     recordRows,
		"/record":              recordRows,
		"/settings-in-force":   inForceBody,
	}
}

func TestRedrawOracleCatchesDetachReinsertAndMenuRewrite(t *testing.T) {
	const page = `<!doctype html><html><body>
<div id="host">
  <section id="root">
    <div id="wrap"><input id="inp" type="text" value="draft"></div>
    <input id="hidden-inp" type="text" style="display:none">
    <select id="sel"><option value="a">A</option><option value="b">B</option></select>
    <p id="sib">rev-0</p>
  </section>
</div>
<script type="module" src="/__redraw_driver.js"></script>
</body></html>`

	const driver = `
import { checkRedraw, finish } from '/__redraw_oracle.js';

(async () => {
  const problems = [];
  const root = document.getElementById('root');
  const wrap = document.getElementById('wrap');
  const inp = document.getElementById('inp');
  const sel = document.getElementById('sel');
  const sib = document.getElementById('sib');

  // Control A: detach and reinsert the ancestor synchronously + restore focus -> MUST fail I1.
  inp.focus();
  const detachFails = [];
  await checkRedraw(detachFails, 'ctl-detach', {
    root,
    target: inp,
    frames: [() => {
      wrap.remove();
      root.prepend(wrap);
      inp.focus();
      sib.textContent = 'rev-detach';
    }],
  });
  if (!detachFails.some(f => f.includes('[I1 detach]'))) {
    problems.push('oracle missed synchronous detach-and-reinsert of focused ancestor: ' + JSON.stringify(detachFails));
  }

  // Control A2: replace root itself with a twin containing the same control -> MUST fail I1.
  inp.focus();
  const rootReplaceFails = [];
  await checkRedraw(rootReplaceFails, 'ctl-root-replace', {
    root,
    target: inp,
    frames: [() => {
      const host = document.getElementById('host');
      root.remove();
      host.appendChild(root);
      inp.focus();
    }],
  });
  if (!rootReplaceFails.some(f => f.includes('[I1 detach]'))) {
    problems.push('oracle missed removal/reinsertion of root itself: ' + JSON.stringify(rootReplaceFails));
  }

  // Control B: rebuild identical <option> children on unchanged <select> -> MUST fail I2.
  sel.focus();
  const menuFails = [];
  await checkRedraw(menuFails, 'ctl-menu', {
    root,
    target: sel,
    menu: sel,
    frames: [() => {
      const a = document.createElement('option'); a.value = 'a'; a.textContent = 'A';
      const b = document.createElement('option'); b.value = 'b'; b.textContent = 'B';
      sel.replaceChildren(a, b);
    }],
  });
  if (!menuFails.some(f => f.includes('[I2 menu rewrite]'))) {
    problems.push('oracle missed unchanged menu option rebuild: ' + JSON.stringify(menuFails));
  }

  // Control C: untouched focused input & select while sibling updates -> MUST pass.
  inp.focus();
  const cleanFails = [];
  await checkRedraw(cleanFails, 'ctl-clean', {
    root,
    target: inp,
    menu: sel,
    expectFocus: true,
    frames: [() => { sib.textContent = 'rev-clean'; }],
    checkState: el => document.activeElement !== el ? 'focus lost' : '',
    checkSibling: r => r.querySelector('#sib').textContent !== 'rev-clean' ? 'sibling did not update' : '',
  });
  if (cleanFails.length !== 0) {
    problems.push('oracle flagged untouched control: ' + JSON.stringify(cleanFails));
  }

  inp.blur();
  let precondFramesRan = 0;
  const precondFails = [];
  await checkRedraw(precondFails, 'ctl-precond', {
    root,
    target: inp,
    expectFocus: true,
    frames: [() => { precondFramesRan++; }],
    checkState: el => document.activeElement !== el ? 'focus lost' : '',
  });
  if (!precondFails.some(f => f.includes('[rig precondition]') && /clientRects=[1-9]\d*/.test(f)) || precondFramesRan !== 0) {
    problems.push('oracle missed pre-frame focus precondition with clientRects>0: frames=' + precondFramesRan + ' fails=' + JSON.stringify(precondFails));
  }

  const hiddenInp = document.getElementById('hidden-inp');
  hiddenInp.focus();
  let hiddenFramesRan = 0;
  const hiddenPrecondFails = [];
  await checkRedraw(hiddenPrecondFails, 'ctl-precond-hidden', {
    root,
    target: hiddenInp,
    expectFocus: true,
    frames: [() => { hiddenFramesRan++; }],
    checkState: el => document.activeElement !== el ? 'focus lost' : '',
  });
  if (!hiddenPrecondFails.some(f => f.includes('[rig precondition]') && f.includes('clientRects=0')) || hiddenFramesRan !== 0) {
    problems.push('oracle missed unrendered focus precondition with clientRects=0: frames=' + hiddenFramesRan + ' fails=' + JSON.stringify(hiddenPrecondFails));
  }

  finish(problems);
})().catch(e => finish(['uncaught: ' + ((e && e.message) || String(e))]));
`
	runPageInEngines(t, page, map[string][]byte{
		"/__redraw_oracle.js": []byte(redrawOracleJS),
		"/__redraw_driver.js": []byte(driver),
	})
}

func TestRedrawPreservesInputChatAndProjects(t *testing.T) {
	const driver = `
import { bootApp, baseConfig, baseProviders, go, checkRedraw, finish, until } from '/__redraw_oracle.js';

const failures = [];
(async () => {
  const sock = await bootApp({ born: true, hash: '#/chat' });
  const chatRoot = document.getElementById('view-chat');

  // 1a. #/chat: #chat-provider and #chat-model <select> under 5 config/providers frames.
  await until(() => document.getElementById('chat-provider'), 5000);
  const provSel = document.getElementById('chat-provider');
  const modelSel = document.getElementById('chat-model');
  if (!provSel || !modelSel) {
    failures.push('chat/#chat-provider-and-model: missing required #chat-provider or #chat-model');
  } else {
    provSel.focus();
    provSel.value = 'backup';
    provSel.dispatchEvent(new Event('change', { bubbles: true }));
    await checkRedraw(failures, 'chat/#chat-provider-and-model', {
      root: chatRoot,
      target: provSel,
      menu: modelSel,
      frames: Array.from({ length: 5 }, (_, i) => () => {
        sock.say({ type: 'providers', providers: baseProviders(i + 1) });
        sock.say({ type: 'config', config: baseConfig(i + 1) });
      }),
      checkState: el => {
        if (document.activeElement !== el) return 'focus lost';
        if (el.value !== 'backup') return 'value lost: ' + el.value;
      },
      checkSibling: () => {
        const pm = document.getElementById('plus-model-name');
        if (!pm || !pm.textContent.includes('live-model-5')) {
          return '#plus-model-name did not reflect frame 5 live-model-5: got ' + (pm && pm.textContent);
        }
      },
    });
  }

  // 1b. #/chat: #effort-menu open menu under 5 config frames (mandatory setup).
  const effortBtn = document.getElementById('effort-btn');
  const effortMenu = document.getElementById('effort-menu');
  if (!effortBtn || !effortMenu) {
    failures.push('chat/#effort-menu: missing required #effort-btn or #effort-menu');
  } else {
    document.getElementById('plus-menu').hidden = false;
    effortMenu.hidden = false;
    await until(() => effortMenu.querySelector('[data-level]'), 3000);
    const item = effortMenu.querySelector('[data-level="high"]') || effortMenu.querySelector('[data-level]');
    if (!item) {
      failures.push('chat/#effort-menu: missing required [data-level] option');
    } else {
      item.focus();
      await checkRedraw(failures, 'chat/#effort-menu', {
        root: chatRoot,
        target: item,
        frames: Array.from({ length: 5 }, (_, i) => () => {
          sock.say({ type: 'config', config: baseConfig(10 + i) });
        }),
        checkState: el => document.activeElement !== el ? 'focus lost on effort menu item' : '',
        checkSibling: () => {
          const pm = document.getElementById('plus-model-name');
          if (!pm || !pm.textContent.includes('live-model-14')) {
            return '#plus-model-name did not reflect frame 5 live-model-14: got ' + (pm && pm.textContent);
          }
        },
      });
    }
  }

  // 1c. #/chat: the note's link in the chat head, focused, under 5 identity/work/config frames (main's
  // The note itself lives at #/note, tested separately.
  sock.say({ type: 'identity', identity: { note: { text: 'Initial morning note', written_at: '2026-11-28T08:00:00Z' } } });
  await until(() => document.querySelector('a.chat-head__note-link'), 4000);
  const noteLink = document.querySelector('a.chat-head__note-link');
  if (noteLink) noteLink.focus();
  const noteLinkFocus = el => document.activeElement !== el ? 'focus left the note link' : '';
  await checkRedraw(failures, 'chat/note-link', {
    root: chatRoot,
    target: noteLink,
    expectFocus: true,
    checkState: noteLinkFocus,
    frames: Array.from({ length: 5 }, (_, i) => () => {
      sock.say({ type: 'identity', identity: { note: { text: 'Initial morning note', written_at: '2026-11-28T08:00:00Z' }, brief: 'b-' + i } });
      sock.say({ type: 'config', config: baseConfig(15 + i) });
    }),
    checkSibling: () => {
      const pm = document.getElementById('plus-model-name');
      if (!pm || !pm.textContent.includes('live-model-19')) {
        return '#plus-model-name did not update to live-model-19';
      }
    },
  });

  // 1c control: a frame that moves focus off the link, which stays connected, is caught.
  if (noteLink) {
    const caught = [];
    await checkRedraw(caught, 'control/note-link', { root: chatRoot, target: noteLink, expectFocus: true, checkState: noteLinkFocus,
      frames: [() => { noteLink.blur(); }] });
    if (!noteLink.isConnected || !caught.some(f => f.includes('focus left the note link'))) failures.push('chat/note-link control: a focus moved off the connected link was not caught: ' + JSON.stringify(caught));
  }

  // 1d. #/chat: open .c-ask__input under 5 asks frames.
  sock.say({ type: 'asks', asks: [{ id: 'ask-1', kind: 'question', text: 'Which branch?', options: ['main'] }] });
  await until(() => document.querySelector('.c-ask__other, .c-ask__input'), 4000);
  const otherBtn = document.querySelector('.c-ask__other');
  if (otherBtn) otherBtn.click();
  await until(() => document.querySelector('.c-ask__input'), 3000);
  const askInput = document.querySelector('.c-ask__input');
  askInput.focus();
  askInput.value = 'release-023';
  askInput.setSelectionRange(7, 7);
  await checkRedraw(failures, 'chat/.c-ask__input', {
    root: chatRoot,
    target: askInput,
    frames: Array.from({ length: 5 }, (_, i) => () => {
      sock.say({ type: 'asks', asks: [
        { id: 'ask-1', kind: 'question', text: 'Which branch?', options: ['main'] },
        { id: 'ask-extra-' + i, kind: 'question', text: 'Extra question ' + i, options: ['ok'] },
      ] });
    }),
    checkState: el => {
      if (document.activeElement !== el) return 'focus lost';
      if (el.value !== 'release-023' || el.selectionStart !== 7) return 'draft/caret lost: ' + el.value;
    },
    checkSibling: root => !root.textContent.includes('Extra question 4') ? 'sibling ask did not land' : '',
  });

  // 2. #/projects: #focus-edit, #ct-parent <select>, and .grade-input (all mandatory).
  const projFrame = rev => ({
    type: 'projects',
    projects: [
      { id: 'p-1', name: 'Alpha rev-' + rev, state: 'open', active: true, description: 'Initial', focus: 'Focus', contract: { outcome: 'Ship it', parent: 'p-2' } },
      { id: 'p-2', name: 'Parent Project', state: 'open', active: false, description: 'Parent' },
    ],
  });
  const workFrame = rev => ({
    type: 'work',
    work: {
      active: [],
      delivered: [{ id: 'del-1', project: 'p-1', description: 'Delivered item rev-' + rev, completed_at: '2026-11-28T11:00:00Z' }],
    },
  });
  sock.say(projFrame(0));
  sock.say(workFrame(0));
  await go('#/projects/p-1', '#focus-edit');
  sock.say({ type: 'workspace', workspace: { project: { id: 'p-1' }, files: [{ path: 'README.md', size: 120 }] } });
  const projRoot = document.getElementById('view-projects');

  // 2a. #focus-edit: I1 + I3 + I4 (sibling title updates while editing!) + I5.
  const focusEdit = document.getElementById('focus-edit');
  focusEdit.focus();
  focusEdit.value = 'Draft focus edit';
  focusEdit.dispatchEvent(new Event('input', { bubbles: true }));
  focusEdit.setSelectionRange(5, 5);
  await checkRedraw(failures, 'projects/#focus-edit', {
    root: projRoot,
    target: focusEdit,
    frames: Array.from({ length: 5 }, (_, i) => () => {
      sock.say(projFrame(i + 1));
      sock.say(workFrame(i + 1));
    }),
    checkState: el => {
      if (document.activeElement !== el) return 'focus lost';
      if (el.value !== 'Draft focus edit' || el.selectionStart !== 5) return 'draft/caret lost: ' + el.value;
    },
    checkSibling: root => !root.textContent.includes('Alpha rev-5') ? 'sibling project title frozen while editing (I4)' : '',
    checkAction: () => {
      const before = sock.sent.filter(f => f.type === 'project').length;
      document.getElementById('focus-save')?.click();
      const added = sock.sent.filter(f => f.type === 'project').length - before;
      if (added !== 1) return 'expected 1 focus save send, got ' + added;
    },
  });

  // 2b. #ct-parent <select>: mandatory.
  const ctParent = document.getElementById('ct-parent');
  if (!ctParent) {
    failures.push('projects/#ct-parent: missing required #ct-parent select');
  } else {
    ctParent.focus();
    ctParent.value = 'p-2';
    await checkRedraw(failures, 'projects/#ct-parent', {
      root: projRoot,
      target: ctParent,
      menu: ctParent,
      frames: Array.from({ length: 5 }, (_, i) => () => {
        sock.say(projFrame(10 + i));
        sock.say(workFrame(10 + i));
      }),
      checkState: el => document.activeElement !== el ? 'focus lost' : (el.value !== 'p-2' ? 'value lost' : ''),
      checkSibling: root => !root.textContent.includes('Alpha rev-14') ? 'sibling project title did not update' : '',
    });
  }

  // 2c. .grade-input in #projects-delivered: mandatory (partial/unserved open the comment box).
  const gradeBtn = document.querySelector('#projects-delivered [data-grade="partial"]');
  if (!gradeBtn) {
    failures.push('projects/.grade-input: missing required #projects-delivered [data-grade="partial"] button');
  } else {
    gradeBtn.click();
    await until(() => document.querySelector('#projects-delivered .grade-input'), 3000);
    const gradeInput = document.querySelector('#projects-delivered .grade-input');
    gradeInput.focus();
    gradeInput.value = 'Looks good, check edge';
    gradeInput.dispatchEvent(new Event('input', { bubbles: true }));
    gradeInput.setSelectionRange(10, 10);
    await checkRedraw(failures, 'projects/.grade-input', {
      root: projRoot,
      target: gradeInput,
      frames: Array.from({ length: 5 }, (_, i) => () => {
        sock.say(projFrame(20 + i));
        sock.say(workFrame(20 + i));
      }),
      checkState: el => {
        if (document.activeElement !== el) return 'focus lost';
        if (el.value !== 'Looks good, check edge' || el.selectionStart !== 10) return 'grade draft/caret lost';
      },
      checkSibling: root => {
        const row = root.querySelector('#projects-delivered [data-work="del-1"] b');
        if (!row || !row.textContent.includes('Delivered item rev-24')) {
          return 'delivered description in [data-work="del-1"] did not update: got ' + (row && row.textContent);
        }
      },
    });
  }

  finish(failures);
})().catch(e => { failures.push('uncaught: ' + ((e && e.message) || String(e))); finish(failures); });
`
	runPageInEngines(t, redrawTestPage(t), redrawTestModules(t, driver))
}

func TestRedrawPreservesInputIdentityViews(t *testing.T) {
	const driver = `
import { bootApp, go, checkRedraw, finish, until } from '/__redraw_oracle.js';

const failures = [];
(async () => {
  const sock = await bootApp({ born: true, hash: '#/identity/who' });

  const idFrame = rev => ({
    type: 'identity',
    identity: {
      brief: 'Morning brief text',
      synthesis: 'Portrait rev-' + rev,
      beliefs: [
        { id: 'b-1', statement: 'Keep clarity stable rev-' + rev, category: 'core', source: 'reflection', updated_at: '2026-11-28T10:00:00Z' },
        { id: 'b-2', statement: 'Second belief', category: 'ops', source: 'conversation', updated_at: '2026-11-28T09:00:00Z' },
      ],
      meaning: { choice: 'provider', source: 'provider', provider_model: 'text-embedding-3-small', basis: 'cos', floor: 0.72, plugins: [] },
      relationships: [
        { id: 'rel-1', name: 'Partner rev-' + rev, role: 'peer', record: 41, charter: 'Work honestly', approval: { state: 'said', excerpt: 'yes', record: 41, turn: 1 } },
      ],
      experiences: [
        { id: 'exp-1', category: 'note', who: 'them', content: 'First entry v' + rev, created_at: '2026-11-28T08:00:00Z', created_seq: 40, unmetabolized: false },
        { id: 'exp-2', category: 'note', who: 'you', content: 'Target entry v' + rev, created_at: '2026-11-28T09:00:00Z', created_seq: 41, unmetabolized: true },
        { id: 'exp-3', category: 'work', who: 'os', content: 'Third entry v' + rev, created_at: '2026-11-28T10:00:00Z', created_seq: 42, unmetabolized: false },
      ],
    },
  });
  sock.say(idFrame(0));
  sock.say({ type: 'work', work: { alarms: [{ id: 'al-1', message: 'Check status', due_at: Date.now() + 3600000 }] } });

  // 3. #/identity/who: open <details class="who__brief"> under 5 identity/work frames.
  await go('#/identity/who', 'details.who__brief');
  const briefDet = document.querySelector('details.who__brief');
  briefDet.open = true;
  await checkRedraw(failures, 'identity/who/brief-details', {
    root: document.getElementById('view-identity'),
    target: briefDet,
    frames: Array.from({ length: 5 }, (_, i) => () => {
      sock.say(idFrame(i + 1));
      sock.say({ type: 'work', work: { alarms: [{ id: 'al-1', message: 'Check status', due_at: Date.now() + 3600000 + i * 1000 }] } });
    }),
    checkState: el => !el.open ? 'who__brief closed' : '',
    checkSibling: root => !root.textContent.includes('Portrait rev-5') ? 'portrait sibling did not update' : '',
  });

  // 4. #/identity/between: focused relationship link under 5 identity/continuity frames.
  await go('#/identity/between', '[data-relationship="rel-1"] a');
  const relLink = document.querySelector('[data-relationship="rel-1"] a');
  relLink.focus();
  await checkRedraw(failures, 'identity/between/link', {
    root: document.getElementById('view-between'),
    target: relLink,
    frames: Array.from({ length: 5 }, (_, i) => () => {
      sock.say(idFrame(10 + i));
      sock.say({ type: 'continuity', continuity: { mode: 'ok', ledger_seq: 50 + i, anchored_seq: 40, witnessed_at: '2026-11-28T16:00:00Z' } });
    }),
    checkState: el => document.activeElement !== el ? 'focus lost on relationship link' : '',
    checkSibling: root => !root.textContent.includes('Partner rev-14') ? 'relationship name did not update' : '',
  });

  // 5. #/identity/beliefs: #mem-search and #mem-source <select> (mandatory).
  await go('#/identity/beliefs', '#mem-search');
  const memRoot = document.getElementById('view-memory');
  const memSearch = document.getElementById('mem-search');
  memSearch.focus();
  memSearch.value = 'clarity';
  memSearch.dispatchEvent(new Event('input', { bubbles: true }));
  memSearch.setSelectionRange(4, 4);
  await checkRedraw(failures, 'identity/beliefs/#mem-search', {
    root: memRoot,
    target: memSearch,
    frames: Array.from({ length: 5 }, (_, i) => () => {
      sock.say(idFrame(20 + i));
      sock.say({ type: 'recall', query: 'clarity', message: 'recall-rev-' + (20 + i) });
    }),
    checkState: el => {
      if (document.activeElement !== el) return 'focus lost';
      if (el.value !== 'clarity' || el.selectionStart !== 4) return 'value/caret lost';
    },
    checkSibling: root => !root.textContent.includes('Keep clarity stable rev-24') ? 'belief list did not update' : '',
  });

  const memSource = document.getElementById('mem-source');
  if (!memSource) {
    failures.push('identity/beliefs/#mem-source: missing required #mem-source select');
  } else {
    memSource.focus();
    await checkRedraw(failures, 'identity/beliefs/#mem-source', {
      root: memRoot,
      target: memSource,
      menu: memSource,
      frames: Array.from({ length: 5 }, (_, i) => () => { sock.say(idFrame(30 + i)); }),
      checkState: el => document.activeElement !== el ? 'focus lost on #mem-source' : '',
      checkSibling: root => !root.textContent.includes('Keep clarity stable rev-34') ? 'belief list did not update' : '',
    });
  }

  // 6. #/identity/experiences: filter <select>, behavioral I5 on retained kept checkbox,
  //    AND keyed stationary-anchor reordering + mutated-content Copy.
  await go('#/identity/experiences', '.experiences__filters input[type="checkbox"]');
  const expRoot = document.getElementById('view-experiences');
  const expFilterSel = expRoot.querySelector('.experiences__filters select');
  const expKeptBox = expRoot.querySelector('.experiences__filters input[type="checkbox"]');
  expFilterSel.focus();
  await checkRedraw(failures, 'identity/experiences/filter-select', {
    root: expRoot,
    target: expFilterSel,
    menu: expFilterSel,
    frames: Array.from({ length: 5 }, (_, i) => () => { sock.say(idFrame(40 + i)); }),
    checkState: el => document.activeElement !== el ? 'focus lost on filter select' : '',
    checkSibling: root => !root.textContent.includes('First entry v44') ? 'experience text did not update' : '',
  });

  // Behavioral I5 on retained kept checkbox: toggling it after 5 redraws must actually filter.
  await checkRedraw(failures, 'identity/experiences/kept-checkbox-I5', {
    root: expRoot,
    target: expKeptBox,
    frames: Array.from({ length: 5 }, (_, i) => () => { sock.say(idFrame(50 + i)); }),
    checkSibling: root => !root.textContent.includes('First entry v54') ? 'experience text did not update' : '',
    checkAction: el => {
      el.checked = true;
      el.dispatchEvent(new Event('change', { bubbles: true }));
      const shown = [...expRoot.querySelectorAll('[data-experience-id]')].map(n => n.dataset.experienceId);
      el.checked = false;
      el.dispatchEvent(new Event('change', { bubbles: true }));
      if (shown.length !== 1 || shown[0] !== 'exp-2') {
        return 'toggling retained kept checkbox did not filter to unmetabolized exp-2: got ' + JSON.stringify(shown);
      }
    },
  });

  // Keyed stationary-anchor reordering + behavioral Copy on UPDATED content.
  const exp2Li = expRoot.querySelector('[data-experience-id="exp-2"]');
  const exp2Toggle = exp2Li && exp2Li.querySelector('.experience__actions button');
  if (!exp2Toggle) {
    failures.push('identity/experiences/keyed-reorder-and-copy: missing exp-2 toggle button');
  } else {
    exp2Toggle.focus();
    await checkRedraw(failures, 'identity/experiences/keyed-reorder-and-copy', {
      root: expRoot,
      target: exp2Toggle,
      frames: [
        () => {
          sock.say({
            type: 'identity',
            identity: {
              experiences: [
                { id: 'exp-3', category: 'work', who: 'os', content: 'Third reordered', created_at: '2026-11-28T10:00:00Z', created_seq: 42, unmetabolized: false },
                { id: 'exp-0', category: 'note', who: 'them', content: 'Inserted above', created_at: '2026-11-28T11:00:00Z', created_seq: 43, unmetabolized: false },
                { id: 'exp-2', category: 'note', who: 'you', content: 'UPDATED-CONTENT-EXP-2', created_at: '2026-11-28T09:00:00Z', created_seq: 41, unmetabolized: true },
                { id: 'exp-1', category: 'note', who: 'them', content: 'First moved below', created_at: '2026-11-28T08:00:00Z', created_seq: 40, unmetabolized: false },
              ],
            },
          });
        },
      ],
      checkState: el => document.activeElement !== el ? 'focus lost on stationary keyed anchor exp-2' : '',
      checkSibling: root => {
        const order = [...root.querySelectorAll('[data-experience-id]')].map(n => n.dataset.experienceId).join(',');
        if (order !== 'exp-3,exp-0,exp-2,exp-1') return 'reordered rows wrong: ' + order;
      },
      checkAction: async el => {
        el.click();
        await until(() => expRoot.querySelector('[data-experience-id="exp-2"] .experience__open'), 3000);
        const copyBtn = expRoot.querySelector('[data-experience-id="exp-2"] .experience__open button');
        if (!copyBtn) return 'missing Copy button inside opened exp-2';
        window.__copied = [];
        copyBtn.click();
        await until(() => window.__copied.length > 0 && Boolean(expRoot.querySelector('[data-experience-id="exp-2"] .experience__open .experience__said')?.textContent.trim()), 2000);
        if (window.__copied.length !== 1 || window.__copied[0] !== 'UPDATED-CONTENT-EXP-2') {
          return 'Copy used stale content or stacked listeners: ' + JSON.stringify(window.__copied);
        }
        const said = expRoot.querySelector('[data-experience-id="exp-2"] .experience__open .experience__said');
        if (!said || !said.isConnected || !said.textContent.trim()) {
          return 'Copy did not write status into connected .experience__said beside button';
        }
      },
    });
  }

  // 7. #/identity/record: .record__search under 5 status rename frames (mandatory sibling check).
  await go('#/identity/record', '.record__search');
  const recSearch = document.querySelector('.record__search');
  recSearch.focus();
  recSearch.value = 'belief';
  recSearch.dispatchEvent(new Event('input', { bubbles: true }));
  recSearch.setSelectionRange(3, 3);
  await checkRedraw(failures, 'identity/record/.record__search', {
    root: document.getElementById('view-record'),
    target: recSearch,
    frames: Array.from({ length: 5 }, (_, i) => () => {
      sock.say({ type: 'status', stats: { born: true, name: 'AriaRec-' + i, ledger_seq: 60 + i } });
    }),
    checkState: el => {
      if (document.activeElement !== el) return 'focus lost';
      if (el.value !== 'belief' || el.selectionStart !== 3) return 'value/caret lost';
    },
    checkSibling: () => {
      if (!document.body.textContent.includes('AriaRec-4')) return 'renamed identity AriaRec-4 did not land';
    },
  });

  finish(failures);
})().catch(e => { failures.push('uncaught: ' + ((e && e.message) || String(e))); finish(failures); });
`
	runPageInEngines(t, redrawTestPage(t), redrawTestModules(t, driver))
}

func TestRedrawPreservesInputSettingsCore(t *testing.T) {
	const driver = `
import { bootApp, baseConfig, baseProviders, go, checkRedraw, finish, until } from '/__redraw_oracle.js';

const failures = [];
(async () => {
  const sock = await bootApp({ born: true, hash: '#/settings/status' });

  // 8. #/settings/status: open <details class="status__details">.
  await go('#/settings/status', 'details.status__details');
  const statusDet = document.querySelector('details.status__details');
  statusDet.open = true;
  await checkRedraw(failures, 'settings/status/details', {
    root: document.getElementById('view-status'),
    target: statusDet,
    frames: Array.from({ length: 5 }, (_, i) => () => {
      sock.say({ type: 'status', stats: { born: true, name: 'Aria', ledger_seq: 100 + i, uptime: '2h ' + i + 'm', belief_count: 3 + i } });
      sock.say({ type: 'continuity', continuity: { mode: 'ok', ledger_seq: 100 + i, anchored_seq: 90 } });
    }),
    checkState: el => !el.open ? 'status details closed' : '',
    checkSibling: root => !root.textContent.includes('104') ? 'ledger_seq sibling did not update' : '',
  });

  // 9. #/settings/phone: #cfg-open-own + open <details data-open-own>.
  await go('#/settings/phone', '[data-open-how]');
  const howDet = document.querySelector('[data-open-how]');
  howDet.open = true;
  howDet.dispatchEvent(new Event('toggle'));
  await until(() => document.querySelector('[data-open-own]'), 3000);
  const ownDet = document.querySelector('[data-open-own]');
  ownDet.open = true;
  ownDet.dispatchEvent(new Event('toggle'));
  await until(() => document.getElementById('cfg-open-own'), 3000);
  const ownInput = document.getElementById('cfg-open-own');
  ownInput.focus();
  ownInput.value = 'MY-CODE-42';
  ownInput.dispatchEvent(new Event('input', { bubbles: true }));
  ownInput.setSelectionRange(7, 7);
  await checkRedraw(failures, 'settings/phone/#cfg-open-own', {
    root: document.getElementById('view-phone'),
    target: ownInput,
    frames: Array.from({ length: 5 }, (_, i) => () => {
      sock.say({ type: 'status', stats: { born: true, name: 'AriaPhone-' + i, ledger_seq: 110 + i } });
      sock.say({ type: 'config', config: baseConfig(10 + i) });
    }),
    checkState: el => {
      if (document.activeElement !== el) return 'focus lost';
      if (el.value !== 'MY-CODE-42' || el.selectionStart !== 7) return 'typed code/caret lost: ' + el.value;
    },
    checkSibling: root => !root.textContent.includes('AriaPhone-4') ? 'phone heading did not update to AriaPhone-4' : '',
  });

  // 10. #/settings/model: #cfg-provider and #spend-days.
  await go('#/settings/model', '#cfg-provider');
  const stRoot = document.getElementById('settings-stack');
  const cfgProv = document.getElementById('cfg-provider');
  cfgProv.focus();
  await checkRedraw(failures, 'settings/model/#cfg-provider', {
    root: stRoot,
    target: cfgProv,
    menu: cfgProv,
    frames: Array.from({ length: 5 }, (_, i) => () => {
      sock.say({ type: 'config', config: baseConfig(20 + i) });
      sock.say({ type: 'providers', providers: baseProviders(20 + i) });
    }),
    checkState: el => document.activeElement !== el ? 'focus lost on #cfg-provider' : '',
    checkSibling: root => !root.textContent.includes('live-model-24') ? 'resolved model did not update' : '',
  });

  sock.say({ type: 'spend', spend: { days: 7, total_usd: 1.23, daily: [{ day: '2026-11-28', usd: 1.23 }] } });
  await until(() => document.getElementById('spend-days'), 3000);
  const spendDays = document.getElementById('spend-days');
  spendDays.focus();
  await checkRedraw(failures, 'settings/model/#spend-days', {
    root: stRoot,
    target: spendDays,
    menu: spendDays,
    frames: Array.from({ length: 5 }, (_, i) => () => {
      sock.say({ type: 'config', config: baseConfig(30 + i) });
      sock.say({ type: 'spend', spend: { days: 7, total_usd: 2.0 + i, daily: [{ day: '2026-11-28', usd: 2.0 + i }] } });
    }),
    checkState: el => document.activeElement !== el ? 'focus lost on #spend-days' : '',
    checkSibling: root => !root.textContent.includes('live-model-34') ? 'sibling did not update' : '',
  });

  // 11. #/settings/voice: #sp-provider-stt <select> + #sp-key-stt (both mandatory, with unique sibling check).
  await go('#/settings/voice', '#sp-provider-stt');
  const sttProv = document.getElementById('sp-provider-stt');
  sttProv.focus();
  await checkRedraw(failures, 'settings/voice/#sp-provider-stt', {
    root: stRoot,
    target: sttProv,
    menu: sttProv,
    expectFocus: true,
    frames: Array.from({ length: 5 }, (_, i) => () => {
      sock.say({ type: 'config', config: baseConfig(40 + i) });
      sock.say({ type: 'speech_lists', speech_lists: { direction: 'stt', provider: 'acme-speech', models: [{ id: 'whisper-1', label: 'Whisper 1' }], languages: [{ id: 'en', label: 'English' }] } });
    }),
    checkState: el => document.activeElement !== el ? 'focus lost on #sp-provider-stt' : '',
    checkSibling: root => {
      const ceil = root.querySelector('#sp-ceiling-tts');
      if (!ceil || ceil.value !== '54') return '#sp-ceiling-tts sibling did not update to 54: got ' + (ceil && ceil.value);
    },
  });

  const spKey = document.getElementById('sp-key-stt');
  if (!spKey || spKey.closest('[hidden]')) {
    failures.push('settings/voice/#sp-key-stt: missing or hidden required #sp-key-stt input');
  } else {
    spKey.focus();
    spKey.value = 'sk-draft-voice';
    spKey.dispatchEvent(new Event('input', { bubbles: true }));
    spKey.setSelectionRange(6, 6);
    await checkRedraw(failures, 'settings/voice/#sp-key-stt', {
      root: stRoot,
      target: spKey,
      expectFocus: true,
      frames: Array.from({ length: 5 }, (_, i) => () => { sock.say({ type: 'config', config: baseConfig(50 + i) }); }),
      checkState: el => {
        if (document.activeElement !== el) return 'focus lost on #sp-key-stt';
        if (el.value !== 'sk-draft-voice' || el.selectionStart !== 6) return 'voice key draft/caret lost';
      },
      checkSibling: root => {
        const ceil = root.querySelector('#sp-ceiling-tts');
        if (!ceil || ceil.value !== '64') return '#sp-ceiling-tts sibling did not update to 64: got ' + (ceil && ceil.value);
      },
    });
  }

  // 12. #/settings/permissions: #sbx-add and #cfg-plevel (both mandatory).
  sock.say({ type: 'tools', tools: [{ name: 'shell', enabled: true, description: 'Run commands' }] });
  sock.say({ type: 'sandbox', sandbox: { root: '/work/a', extra_roots: [], off: false } });
  await go('#/settings/permissions', '#sbx-add');
  const plRoot = document.getElementById('plugins-stack');

  const sbxAdd = document.getElementById('sbx-add');
  sbxAdd.focus();
  sbxAdd.value = '/work/draft-dir';
  sbxAdd.dispatchEvent(new Event('input', { bubbles: true }));
  sbxAdd.setSelectionRange(8, 8);
  await checkRedraw(failures, 'settings/permissions/#sbx-add', {
    root: plRoot,
    target: sbxAdd,
    frames: Array.from({ length: 5 }, (_, i) => () => {
      sock.say({ type: 'sandbox', sandbox: { root: '/work/a', extra_roots: ['/work/live-' + i], off: false } });
      sock.say({ type: 'config', config: baseConfig(60 + i) });
    }),
    checkState: el => {
      if (document.activeElement !== el) return 'focus lost';
      if (el.value !== '/work/draft-dir' || el.selectionStart !== 8) return 'sbx-add draft/caret lost';
    },
    checkSibling: root => !root.textContent.includes('/work/live-4') ? 'sandbox roots did not update' : '',
  });

  const plevel = document.getElementById('cfg-plevel');
  if (!plevel) {
    failures.push('settings/permissions/#cfg-plevel: missing required #cfg-plevel select');
  } else {
    plevel.focus();
    await checkRedraw(failures, 'settings/permissions/#cfg-plevel', {
      root: plRoot,
      target: plevel,
      menu: plevel,
      frames: Array.from({ length: 5 }, (_, i) => () => {
        sock.say({ type: 'config', config: baseConfig(70 + i) });
        sock.say({ type: 'tools', tools: [{ name: 'shell', enabled: true, description: 'Run commands rev-' + i }] });
      }),
      checkState: el => document.activeElement !== el ? 'focus lost on #cfg-plevel' : '',
      checkSibling: root => !root.textContent.includes('Run commands rev-4') ? 'tool description sibling did not update' : '',
    });
  }

  finish(failures);
})().catch(e => { failures.push('uncaught: ' + ((e && e.message) || String(e))); finish(failures); });
`
	runPageInEngines(t, redrawTestPage(t), redrawTestModules(t, driver))
}

func TestRedrawPreservesInputSettingsOpsAndHeldMail(t *testing.T) {
	const driver = `
import { bootApp, baseConfig, attachFixtureFile, go, checkRedraw, finish, until } from '/__redraw_oracle.js';

const failures = [];
(async () => {
  const sock = await bootApp({ born: true, hash: '#/settings/people' });
  const stRoot = document.getElementById('settings-stack');

  // 13a. #/settings/people: contact editor [data-contact-name] + <datalist id="contact-channels">.
  await go('#/settings/people', '[data-contact-edit]');
  document.querySelector('[data-contact-edit]').click();
  await until(() => document.querySelector('[data-contact-name]'), 3000);
  const cName = document.querySelector('[data-contact-name]');
  cName.focus();
  cName.value = 'Alice Draft';
  cName.dispatchEvent(new Event('input', { bubbles: true }));
  cName.setSelectionRange(6, 6);
  const chanList = document.getElementById('contact-channels');
  if (!chanList) {
    failures.push('settings/people/[data-contact-name]: missing required #contact-channels datalist');
  } else {
    await checkRedraw(failures, 'settings/people/[data-contact-name]', {
      root: stRoot,
      target: cName,
      menu: chanList,
      frames: Array.from({ length: 5 }, (_, i) => () => {
        sock.say({ type: 'status', stats: { born: true, name: 'AriaPeople-' + i, ledger_seq: 120 + i } });
        sock.say({ type: 'config', config: baseConfig(10 + i) });
      }),
      checkState: el => {
        if (document.activeElement !== el) return 'focus lost';
        if (el.value !== 'Alice Draft' || el.selectionStart !== 6) return 'contact name draft/caret lost';
      },
      checkSibling: root => !root.textContent.includes('AriaPeople-4') ? 'sibling people intro AriaPeople-4 did not update' : '',
    });
  }

  // 13b. #/settings/people HELD MAIL TUPLE/DIGEST/INDEPENDENT-REORDER CONTROL:
  //      A choice is bound to the originally observed (ID, digest, recipient, channel).
  const routeX = { name: 'Alice', channel: 'email' };
  const routeY = { name: 'Bob', channel: 'sms' };
  const msgA1 = { id: 'hm-A', sha256: 'digest-A-v1', recipient: 'Alice', reason: 'route changed', preview: 'PAYLOAD-ALPHA-V1' };
  const msgA2 = { id: 'hm-A', sha256: 'digest-A-v2', recipient: 'Alice', reason: 'route changed', preview: 'PAYLOAD-ALPHA-MUTATED-V2' };
  const msgB1 = { id: 'hm-B', sha256: 'digest-B-v1', recipient: 'Bob', reason: 'route changed', preview: 'PAYLOAD-BETA-V1' };

  const deliverHeldMail = (messages, routes) => {
    const refreshBtn = document.querySelector('[data-mail-refresh]');
    if (!refreshBtn) throw new Error('missing [data-mail-refresh]');
    refreshBtn.click();
    const req = sock.sent.filter(f => f.type === 'query' && f.query === 'held_mail').at(-1);
    sock.say({ type: 'held_mail', request_id: req.request_id, mail_repair: { messages, routes } });
  };
  const findSectionByPreview = snippet =>
    [...document.querySelectorAll('[data-held-message]')].find(s => s.textContent.includes(snippet)) || null;
  const pickOptionByLabel = (sel, needle) => {
    const opt = [...sel.options].find(o => o.textContent.includes(needle));
    if (!opt) throw new Error('missing option containing ' + needle);
    sel.value = opt.value;
    sel.dispatchEvent(new Event('change', { bubbles: true }));
    return opt.value;
  };
  const ackLatestRepair = (messages, routes) => {
    const last = sock.sent.filter(f => f.type === 'repair_mail').at(-1);
    if (last) sock.say({ type: 'held_mail', request_id: last.request_id, mail_repair: { messages, routes } });
  };

  const unsentDet = document.querySelector('[data-unsent]');
  unsentDet.open = true;
  unsentDet.dispatchEvent(new Event('toggle'));

  // Helper for reorder cases: vary messages-only, routes-only, and both independently.
  const runReorderCase = async (label, nextMessages, nextRoutes) => {
    deliverHeldMail([msgA1, msgB1], [routeX, routeY]);
    await until(() => findSectionByPreview('PAYLOAD-ALPHA-V1'), 3000);
    const secA = findSectionByPreview('PAYLOAD-ALPHA-V1');
    const selA = secA.querySelector('select[data-mail-route]');
    selA.focus();
    pickOptionByLabel(selA, 'Alice');
    await checkRedraw(failures, label, {
      root: stRoot,
      target: selA,
      frames: [() => { deliverHeldMail(nextMessages, nextRoutes); }],
      checkState: el => {
        const chosen = el.selectedOptions[0] ? el.selectedOptions[0].textContent : '';
        if (!chosen.includes('Alice')) return 'lost Alice choice: got ' + chosen;
      },
      checkAction: () => {
        const before = sock.sent.filter(f => f.type === 'repair_mail').length;
        const curSecA = findSectionByPreview('PAYLOAD-ALPHA-V1');
        curSecA.querySelector('[data-mail-repair]').click();
        const sent = sock.sent.filter(f => f.type === 'repair_mail').slice(before);
        if (sent.length !== 1) return 'expected 1 repair_mail frame, got ' + sent.length;
        const m = sent[0].mail_repair || {};
        if (m.id !== 'hm-A' || m.sha256 !== 'digest-A-v1' || m.recipient !== 'Alice' || m.channel !== 'email') {
          return 'wrong repair_mail tuple: ' + JSON.stringify(m);
        }
        ackLatestRepair([msgA1, msgB1], [routeX, routeY]);
      },
    });
  };

  // Case 1a: messages reordered alone ([B, A], routes unchanged [X, Y]).
  await runReorderCase('settings/people/held-mail-reorder-messages-only', [msgB1, msgA1], [routeX, routeY]);
  // Case 1b: routes reordered alone (messages unchanged [A, B], routes [Y, X]).
  await runReorderCase('settings/people/held-mail-reorder-routes-only', [msgA1, msgB1], [routeY, routeX]);
  // Case 1c: both messages and routes reordered ([B, A], [Y, X]).
  await runReorderCase('settings/people/held-mail-reorder-both', [msgB1, msgA1], [routeY, routeX]);

  // Case 2: Same ID hm-A, CHANGED digest (digest-A-v1 -> digest-A-v2):
  //   (a) stale Queue press emits ZERO repair_mail frames;
  //   (b) a fresh valid selection on digest-A-v2 DOES send its exact tuple once!
  deliverHeldMail([msgA1, msgB1], [routeX, routeY]);
  await until(() => findSectionByPreview('PAYLOAD-ALPHA-V1'), 3000);
  pickOptionByLabel(findSectionByPreview('PAYLOAD-ALPHA-V1').querySelector('select[data-mail-route]'), 'Alice');
  deliverHeldMail([msgA2, msgB1], [routeX, routeY]);
  await until(() => findSectionByPreview('PAYLOAD-ALPHA-MUTATED-V2'), 3000);
  {
    const secA2 = findSectionByPreview('PAYLOAD-ALPHA-MUTATED-V2');
    const before = sock.sent.filter(f => f.type === 'repair_mail').length;
    secA2.querySelector('[data-mail-repair]').click();
    const staleSent = sock.sent.filter(f => f.type === 'repair_mail').slice(before);
    if (staleSent.length !== 0) {
      failures.push('settings/people/held-mail-digest-change: silently sent repair_mail for mutated digest: ' + JSON.stringify(staleSent));
      ackLatestRepair([msgA2, msgB1], [routeX, routeY]);
    } else {
      // Fresh valid selection must succeed and carry digest-A-v2 once.
      pickOptionByLabel(secA2.querySelector('select[data-mail-route]'), 'Alice');
      const b2 = sock.sent.filter(f => f.type === 'repair_mail').length;
      secA2.querySelector('[data-mail-repair]').click();
      const freshSent = sock.sent.filter(f => f.type === 'repair_mail').slice(b2);
      const m = freshSent[0]?.mail_repair || {};
      if (freshSent.length !== 1 || m.id !== 'hm-A' || m.sha256 !== 'digest-A-v2' || m.recipient !== 'Alice' || m.channel !== 'email') {
        failures.push('settings/people/held-mail-digest-change-fresh: expected 1 fresh repair_mail with digest-A-v2, got ' + JSON.stringify(freshSent));
      }
      ackLatestRepair([msgA1, msgB1], [routeX, routeY]);
    }
  }

  // Case 3: Selected routeX disappears from routes:
  //   (a) stale Queue press emits ZERO repair_mail frames;
  //   (b) fresh selection of remaining routeY DOES send its exact tuple once!
  deliverHeldMail([msgA1, msgB1], [routeX, routeY]);
  await until(() => findSectionByPreview('PAYLOAD-ALPHA-V1'), 3000);
  pickOptionByLabel(findSectionByPreview('PAYLOAD-ALPHA-V1').querySelector('select[data-mail-route]'), 'Alice');
  deliverHeldMail([msgA1, msgB1], [routeY]);
  {
    const secA = findSectionByPreview('PAYLOAD-ALPHA-V1');
    const before = sock.sent.filter(f => f.type === 'repair_mail').length;
    secA.querySelector('[data-mail-repair]').click();
    const staleSent = sock.sent.filter(f => f.type === 'repair_mail').slice(before);
    if (staleSent.length !== 0) {
      failures.push('settings/people/held-mail-route-gone: sent repair_mail after chosen route disappeared: ' + JSON.stringify(staleSent));
      ackLatestRepair([msgA1, msgB1], [routeY]);
    } else {
      pickOptionByLabel(secA.querySelector('select[data-mail-route]'), 'Bob');
      const b2 = sock.sent.filter(f => f.type === 'repair_mail').length;
      secA.querySelector('[data-mail-repair]').click();
      const freshSent = sock.sent.filter(f => f.type === 'repair_mail').slice(b2);
      const m = freshSent[0]?.mail_repair || {};
      if (freshSent.length !== 1 || m.id !== 'hm-A' || m.sha256 !== 'digest-A-v1' || m.recipient !== 'Bob' || m.channel !== 'sms') {
        failures.push('settings/people/held-mail-route-gone-fresh: expected 1 fresh repair_mail to Bob/sms, got ' + JSON.stringify(freshSent));
      }
      ackLatestRepair([msgA1, msgB1], [routeX, routeY]);
    }
  }

  // Case 4: Selected message A disappears -> remaining message B must NOT inherit A's choice!
  deliverHeldMail([msgA1, msgB1], [routeX, routeY]);
  await until(() => findSectionByPreview('PAYLOAD-ALPHA-V1'), 3000);
  pickOptionByLabel(findSectionByPreview('PAYLOAD-ALPHA-V1').querySelector('select[data-mail-route]'), 'Alice');
  deliverHeldMail([msgB1], [routeX, routeY]);
  {
    const secB = findSectionByPreview('PAYLOAD-BETA-V1');
    const selB = secB.querySelector('select[data-mail-route]');
    const before = sock.sent.filter(f => f.type === 'repair_mail').length;
    secB.querySelector('[data-mail-repair]').click();
    const emitted = sock.sent.filter(f => f.type === 'repair_mail').slice(before);
    if (selB.value !== '' || emitted.length !== 0) {
      failures.push('settings/people/held-mail-message-gone: message B inherited choice (' + selB.value + ') or sent ' + emitted.length + ' frames');
    }
  }

  // 14. #/settings/access: #cfg-route <select>, #cfg-dhost, <details data-settings-read> (all mandatory).
  await go('#/settings/access', '[data-route-more]');
  const routeMore = document.querySelector('[data-route-more]');
  if (routeMore) {
    routeMore.open = true;
    routeMore.dispatchEvent(new Event('toggle'));
  }
  await until(() => document.getElementById('cfg-dhost'), 3000);
  const routeSel = document.getElementById('cfg-route');
  const dhost = document.getElementById('cfg-dhost');
  const readDet = document.querySelector('[data-settings-read]');
  if (!routeSel || !readDet) {
    failures.push('settings/access/#cfg-dhost: missing required #cfg-route or [data-settings-read]');
  } else {
    readDet.open = true;
    dhost.focus();
    dhost.value = '0.0.0.0';
    dhost.dispatchEvent(new Event('input', { bubbles: true }));
    dhost.setSelectionRange(4, 4);
    await checkRedraw(failures, 'settings/access/#cfg-dhost', {
      root: stRoot,
      target: dhost,
      menu: routeSel,
      frames: Array.from({ length: 5 }, (_, i) => () => {
        sock.say({ type: 'config', config: baseConfig(20 + i) });
      }),
      checkState: el => {
        if (document.activeElement !== el) return 'focus lost';
        if (el.value !== '0.0.0.0' || el.selectionStart !== 4) return 'dhost draft/caret lost';
        if (!readDet.open) return 'data-settings-read closed';
      },
      checkSibling: root => !root.textContent.includes('8204') ? 'dashboard port sibling did not update' : '',
    });
  }

  // 15. #/settings/backups: real File selection on #bk-file + <details class="backups__details">.
  const bkFrame = rev => ({
    type: 'backups',
    backups: {
      action: 'status',
      view: {
        secrets_ok: true,
        backup_keep: 10 + rev,
        enabled: true,
        next_pass: '2026-11-29T00:00:00Z',
        chain: 'chain-rev-' + rev,
        escrow_checked_at: '2026-11-28T09:00:00Z',
        escrow_covers: true,
        snapshots: [],
      },
    },
  });
  const bkAskBefore = sock.sent.filter(f => f.type === 'backups' && f.backups?.action === 'status').length;
  location.hash = '#/settings/backups';
  await until(() => sock.sent.filter(f => f.type === 'backups' && f.backups?.action === 'status').length > bkAskBefore, 3000);
  sock.say(bkFrame(0));
  await until(() => document.getElementById('bk-keep') && document.querySelector('details.backups__details'), 3000);
  const openCheckBtn = document.querySelector('[data-escrow-open="check"]');
  if (!openCheckBtn) {
    failures.push('settings/backups/#bk-file: missing required [data-escrow-open="check"] button');
  } else {
    openCheckBtn.click();
    await until(() => document.getElementById('bk-file'), 3000);
    const bkFile = document.getElementById('bk-file');
    const bkDet = document.querySelector('details.backups__details');
    bkDet.open = true;
    if (!attachFixtureFile(bkFile, 'backup-escrow.age')) {
      failures.push('settings/backups/#bk-file: could not populate fixture File');
    } else {
      await checkRedraw(failures, 'settings/backups/#bk-file', {
        root: stRoot,
        target: bkFile,
        frames: Array.from({ length: 5 }, (_, i) => () => {
          sock.say(bkFrame(i + 1));
          sock.say({ type: 'config', config: baseConfig(30 + i) });
        }),
        checkState: el => {
          if (!el.files || el.files.length !== 1 || el.files[0].name !== 'backup-escrow.age') {
            return 'selected File on #bk-file was cleared across redraws';
          }
          if (!bkDet.open) return 'backups__details closed';
        },
        checkSibling: root => !root.textContent.includes('chain-rev-5') ? 'backups chain sibling did not update' : '',
      });
    }
  }

  // 16a. #/settings/app: [data-mark-look] <input type="range"> mid-drag + <details class="settings-app__details">.
  await go('#/settings/app', '[data-mark-look]');
  const range = document.querySelector('[data-mark-look]');
  const appDet = document.querySelector('details.settings-app__details');
  if (!appDet) {
    failures.push('settings/app/range-mid-drag: missing required details.settings-app__details');
  } else {
    appDet.open = true;
    range.focus();
    range.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, pointerId: 1 }));
    range.value = '0.75';
    range.dispatchEvent(new Event('input', { bubbles: true }));
    await checkRedraw(failures, 'settings/app/range-mid-drag', {
      root: stRoot,
      target: range,
      frames: Array.from({ length: 5 }, (_, i) => () => {
        sock.say({ type: 'config', config: baseConfig(40 + i) });
        sock.say({ type: 'update_check', update: { current_version: '0.2.3-r' + i, enabled: true } });
      }),
      checkState: el => {
        if (el.value !== '0.75') return 'range value clobbered during drag: ' + el.value;
        if (!appDet.open) return 'settings-app__details closed';
      },
      checkSibling: root => !root.textContent.includes('0.2.3-r4') ? 'update_check version did not land' : '',
    });
    range.dispatchEvent(new PointerEvent('pointerup', { bubbles: true, pointerId: 1 }));
  }

  // 16b. #/settings/app: wireNotify async post-acknowledgement control (mandatory).
  const notifyCard = document.querySelector('[data-notify-card]');
  const notifySwitch = notifyCard && notifyCard.querySelector('[data-notify-asks]');
  if (!notifySwitch) {
    failures.push('settings/app/wireNotify-post-ack: missing [data-notify-asks]');
  } else if (notifySwitch.disabled) {
    failures.push('settings/app/wireNotify-post-ack: [data-notify-asks] unexpectedly disabled (isSecureContext=' + window.isSecureContext + ')');
  } else {
    notifySwitch.focus();
    await checkRedraw(failures, 'settings/app/wireNotify-post-ack', {
      root: notifyCard,
      target: notifySwitch,
      frames: [
        async () => {
          notifySwitch.checked = true;
          notifySwitch.dispatchEvent(new Event('change', { bubbles: true }));
          await until(() => window.__notifyGate.resolve, 2000);
          window.__notifyGate.resolve('granted');
          await new Promise(r => setTimeout(r, 30));
        },
      ],
      checkState: el => {
        if (document.activeElement !== el) return 'focus lost after wireNotify settled';
        if (el.disabled) return 'notify switch stuck disabled after settlement';
        if (!el.checked) return 'notify switch did not settle on';
      },
    });
  }

  finish(failures);
})().catch(e => { failures.push('uncaught: ' + ((e && e.message) || String(e))); finish(failures); });
`
	runPageInEngines(t, redrawTestPage(t), redrawTestModules(t, driver))
}

func TestRedrawPreservesInputTechnicalAndFirstRun(t *testing.T) {
	const techDriver = `
import { bootApp, baseConfig, baseProviders, go, checkRedraw, finish, until } from '/__redraw_oracle.js';

const failures = [];
(async () => {
  const sock = await bootApp({ born: true, hash: '#/settings/technical/verification' });
  const techStack = () => document.getElementById('technical-stack');

  // 17a. Technical -> Verification: #cfg-wurl under 5 continuity ticks.
  await go('#/settings/technical/verification', '#cfg-wurl');
  const wurl = document.getElementById('cfg-wurl');
  wurl.focus();
  wurl.value = 'https://witness-draft.example';
  wurl.dispatchEvent(new Event('input', { bubbles: true }));
  wurl.setSelectionRange(15, 15);
  await checkRedraw(failures, 'technical/verification/#cfg-wurl', {
    root: techStack(),
    target: wurl,
    frames: Array.from({ length: 5 }, (_, i) => () => {
      sock.say({ type: 'continuity', continuity: { mode: 'ok', ledger_seq: 80 + i, anchored_seq: 70 + i, witnessed_at: new Date(Date.now() - (i + 1) * 60000).toISOString(), witness_url: 'https://witness.example' } });
    }),
    checkState: el => {
      if (document.activeElement !== el) return 'focus lost';
      if (el.value !== 'https://witness-draft.example' || el.selectionStart !== 15) return 'wurl draft/caret lost';
    },
    checkSibling: root => !root.textContent.includes('74') ? 'anchored_seq sibling did not update' : '',
  });

  // 17b. Technical -> Storage: #cfg-db-format <select> under 5 config frames.
  await go('#/settings/technical/storage', '#cfg-db-format');
  const dbFmt = document.getElementById('cfg-db-format');
  dbFmt.focus();
  await checkRedraw(failures, 'technical/storage/#cfg-db-format', {
    root: techStack(),
    target: dbFmt,
    menu: dbFmt,
    frames: Array.from({ length: 5 }, (_, i) => () => {
      sock.say({ type: 'config', config: baseConfig(10 + i) });
    }),
    checkState: el => document.activeElement !== el ? 'focus lost on #cfg-db-format' : '',
    checkSibling: root => {
      const b = root.querySelector('#db-dictionary-bytes');
      if (!b || (!b.textContent.includes('1,038') && !b.textContent.includes('1038'))) {
        return '#db-dictionary-bytes did not update to 1038: got ' + (b && b.textContent);
      }
    },
  });

  // 17c. Technical -> Limits: #lim-add-p-* <select> + #cfg-ptokens sibling update.
  await go('#/settings/technical/limits', '[id^="lim-add-p-"]');
  const limP = document.querySelector('[id^="lim-add-p-"]');
  const limDet = limP.closest('details');
  if (limDet) {
    limDet.open = true;
    limDet.dispatchEvent(new Event('toggle'));
  }
  limP.focus();
  await checkRedraw(failures, 'technical/limits/#lim-add-p', {
    root: techStack(),
    target: limP,
    menu: limP,
    frames: Array.from({ length: 5 }, (_, i) => () => {
      sock.say({ type: 'config', config: baseConfig(20 + i) });
      sock.say({ type: 'providers', providers: baseProviders(20 + i) });
    }),
    checkState: el => document.activeElement !== el ? 'focus lost on #lim-add-p' : '',
    checkSibling: root => {
      const pt = root.querySelector('#cfg-ptokens');
      if (!pt || pt.value !== '1024') return '#cfg-ptokens sibling did not update to 1024: got ' + (pt && pt.value);
    },
  });

  // 17d. Technical -> Reflection: #cog-brief-at <input type="time">.
  await go('#/settings/technical/reflection', '#cog-brief-at');
  const briefAt = document.getElementById('cog-brief-at');
  briefAt.focus();
  briefAt.value = '09:30';
  briefAt.dispatchEvent(new Event('input', { bubbles: true }));
  await checkRedraw(failures, 'technical/reflection/#cog-brief-at', {
    root: techStack(),
    target: briefAt,
    frames: Array.from({ length: 5 }, (_, i) => () => {
      sock.say({ type: 'config', config: baseConfig(30 + i) });
    }),
    checkState: el => {
      if (document.activeElement !== el) return 'focus lost';
      if (el.value !== '09:30') return 'time value lost: ' + el.value;
    },
    checkSibling: root => !root.textContent.includes('pass-34') ? 'cognition condition sibling did not update' : '',
  });

  // 17e. Technical -> Logs: open details.technical-logs__older shelf + current file size 100 -> 150 bytes.
  const logsAskBefore = sock.sent.filter(f => f.type === 'query' && f.query === 'logs').length;
  await go('#/settings/technical/logs', '#technical-stack .technical-logs');
  await until(() => sock.sent.filter(f => f.type === 'query' && f.query === 'logs').length > logsAskBefore, 3000);
  sock.say({ type: 'logs', logs_list: [{ name: 'aii.log', size: 100, current: true }, { name: 'aii.1.log', size: 50 }] });
  await until(() => document.querySelector('#technical-stack details.technical-logs__older'), 3000);
  const logDet = document.querySelector('#technical-stack details.technical-logs__older');
  if (!logDet) {
    failures.push('technical/logs/shelf-details: missing details.technical-logs__older shelf');
  } else if (!techStack().textContent.includes('100 bytes') || techStack().textContent.includes('150 bytes')) {
    failures.push('technical/logs/shelf-details: initial current file size did not start at 100 bytes');
  } else {
    logDet.open = true;
    await checkRedraw(failures, 'technical/logs/shelf-details', {
      root: techStack(),
      target: logDet,
      frames: Array.from({ length: 5 }, (_, i) => () => {
        sock.say({ type: 'logs', logs_list: [{ name: 'aii.log', size: 100 + (i + 1) * 10, current: true }, { name: 'aii.1.log', size: 50 }] });
      }),
      checkState: el => !el.open ? 'logs shelf details closed' : '',
      checkSibling: root => (!root.textContent.includes('150 bytes') || root.textContent.includes('100 bytes')) ? 'log file size sibling did not move from 100 bytes to 150 bytes' : '',
    });
  }

  // 17f. Technical -> In force: row <details data-force-more> under 5 config frames.
  await go('#/settings/technical/inforce', '[data-force-more]');
  const forceMore = document.querySelector('[data-force-more]');
  if (!forceMore) {
    failures.push('technical/inforce/[data-force-more]: missing [data-force-more]');
  } else {
    forceMore.open = true;
    forceMore.dispatchEvent(new Event('toggle'));
    await checkRedraw(failures, 'technical/inforce/[data-force-more]', {
      root: techStack(),
      target: forceMore,
      frames: Array.from({ length: 5 }, (_, i) => () => {
        const cfg = baseConfig(40 + i);
        cfg.cognition.settings = [
          { key: 'agency.rhythm_seconds', value: 600, usual: 600, unit: 'uRev' + i },
          ...Array.from({ length: 3 + i }, (_, k) => ({ key: 'k.' + k, value: k, usual: 0 })),
        ];
        sock.say({ type: 'config', config: cfg });
      }),
      checkState: el => !el.open ? 'inforce details closed' : '',
      checkSibling: root => !root.textContent.includes('uRev4') ? 'inforce sibling unit uRev4 did not update' : '',
    });
  }

  finish(failures);
})().catch(e => { failures.push('uncaught: ' + ((e && e.message) || String(e))); finish(failures); });
`
	t.Run("technical", func(t *testing.T) {
		runPageInEngines(t, redrawTestPage(t), redrawTestModules(t, techDriver))
	})

	const firstRunDriver = `
import { bootApp, baseProviders, attachFixtureFile, checkRedraw, finish, until } from '/__redraw_oracle.js';

const failures = [];
(async () => {
  const sock = await bootApp({ born: false, hash: '#/chat' });

  // 18a. First Run — Birth: #fb-provider <select> and #fb-model <select> under 5 providers/models frames.
  await until(() => document.getElementById('fb-provider'), 5000);
  const fbRoot = document.getElementById('firstboot');
  if (!fbRoot) {
    failures.push('firstrun: missing required #firstboot root');
    finish(failures);
    return;
  }
  const fbProv = document.getElementById('fb-provider');
  fbProv.value = '0';
  fbProv.dispatchEvent(new Event('change', { bubbles: true }));
  await until(() => document.getElementById('fb-model') && document.getElementById('fb-model').options.length > 0, 3000);

  fbProv.focus();
  await checkRedraw(failures, 'firstrun/birth/#fb-provider', {
    root: fbRoot,
    target: fbProv,
    menu: fbProv,
    frames: Array.from({ length: 5 }, (_, i) => () => {
      const ps = baseProviders(i + 1);
      ps[0].status_reason = 'probe-rev-' + i;
      sock.say({ type: 'providers', providers: ps });
    }),
    checkState: el => document.activeElement !== el ? 'focus lost on #fb-provider' : '',
    checkSibling: root => {
      const why = root.querySelector('#fb-cred-why');
      if (!why || !why.textContent.includes('probe-rev-4')) return '#fb-cred-why did not update with probe-rev-4: got ' + (why && why.textContent);
    },
  });

  // Reset provider models to stable set for #fb-model menu check, varying a sibling provider's name.
  sock.say({ type: 'providers', providers: baseProviders(0) });
  const moreBtn = document.getElementById('fb-model-more');
  if (moreBtn && !moreBtn.hidden) moreBtn.click();
  const fbModel = document.getElementById('fb-model');
  fbModel.focus();
  await checkRedraw(failures, 'firstrun/birth/#fb-model', {
    root: fbRoot,
    target: fbModel,
    menu: fbModel,
    frames: Array.from({ length: 5 }, (_, i) => () => {
      sock.say({ type: 'models', provider: 'fixture', model_list: ['base', 'draft', 'deep'] });
      const ps = baseProviders(10 + i);
      ps[1].name = 'backup-v' + i;
      sock.say({ type: 'providers', providers: ps });
    }),
    checkState: el => document.activeElement !== el ? 'focus lost on #fb-model' : '',
    checkSibling: root => !root.textContent.includes('backup-v4') ? 'sibling provider backup-v4 did not update' : '',
  });

  // 18b. First Run — Restore: #fbr-pass and real File selection on #fbr-escrow under 5 restore_new frames.
  // Verify [data-begun] starts absent and appears once the final hello carries begun.
  const openRestoreBtn = document.getElementById('fb-restore-open');
  if (!openRestoreBtn) {
    failures.push('firstrun/restore: missing required #fb-restore-open button');
  } else {
    openRestoreBtn.click();
    await until(() => document.getElementById('fbr-pass') && document.getElementById('fbr-escrow'), 4000);
    sock.say({ type: 'restore_new', restore_new: { action: 'hello', secrets_ok: true, begun: null } });
    if (document.querySelector('[data-begun]')) {
      failures.push('firstrun/restore/#fbr-pass: [data-begun] unexpectedly present before begun frame');
    } else {
      const fbrPass = document.getElementById('fbr-pass');
      fbrPass.focus();
      fbrPass.value = 'secret-passphrase';
      fbrPass.dispatchEvent(new Event('input', { bubbles: true }));
      fbrPass.setSelectionRange(6, 6);
      await checkRedraw(failures, 'firstrun/restore/#fbr-pass', {
        root: fbRoot,
        target: fbrPass,
        frames: Array.from({ length: 5 }, (_, i) => () => {
          sock.say({ type: 'restore_new', restore_new: { action: 'hello', secrets_ok: true, begun: i === 4 ? { identity: 'AriaRestore', received: [] } : null } });
        }),
        checkState: el => {
          if (document.activeElement !== el) return 'focus lost on #fbr-pass';
          if (el.value !== 'secret-passphrase' || el.selectionStart !== 6) return 'passphrase/caret lost';
        },
        checkSibling: root => !root.querySelector('[data-begun]') ? '[data-begun] warning did not appear on final hello frame' : '',
      });
    }

    // Reset begun to absent before #fbr-escrow File retention check.
    sock.say({ type: 'restore_new', restore_new: { action: 'hello', secrets_ok: true, begun: null } });
    if (document.querySelector('[data-begun]')) {
      failures.push('firstrun/restore/#fbr-escrow: [data-begun] failed to clear before File retention check');
    } else {
      const fbrEscrow = document.getElementById('fbr-escrow');
      if (!attachFixtureFile(fbrEscrow, 'restore-escrow.age')) {
        failures.push('firstrun/restore/#fbr-escrow: could not populate fixture File');
      } else {
        await checkRedraw(failures, 'firstrun/restore/#fbr-escrow', {
          root: fbRoot,
          target: fbrEscrow,
          frames: Array.from({ length: 5 }, (_, i) => () => {
            sock.say({ type: 'restore_new', restore_new: { action: 'hello', secrets_ok: true, begun: i === 4 ? { identity: 'AriaFile', received: [] } : null } });
          }),
          checkState: el => {
            if (!el.files || el.files.length !== 1 || el.files[0].name !== 'restore-escrow.age') {
              return 'selected File on #fbr-escrow was cleared across redraws';
            }
          },
          checkSibling: root => !root.querySelector('[data-begun]') ? '[data-begun] warning did not appear on final hello frame' : '',
        });
      }
    }
  }

  finish(failures);
})().catch(e => { failures.push('uncaught: ' + ((e && e.message) || String(e))); finish(failures); });
`
	t.Run("first_run", func(t *testing.T) {
		runPageInEngines(t, redrawTestPage(t), redrawTestModules(t, firstRunDriver))
	})
}
