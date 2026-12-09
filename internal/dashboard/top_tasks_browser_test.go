package dashboard

import (
	"strings"
	"testing"
)

const topTasksJS = `
import { S } from '/state.js';
import { report, until } from '/__harness.js';
const NAME = 'Mira';
const norm = s => (s || '').replace(/\s+/g, ' ').trim();
const shown = el => { if (!el || !el.getClientRects().length) return false; const c = getComputedStyle(el); return c.visibility !== 'hidden' && c.display !== 'none'; };
const tick = () => new Promise(r => setTimeout(r, 40));
const sockets = window.__sockets, sent = window.__sent;
const say = f => sockets[0].say(f);

// ── the scripted host: the frames a person's page would have, for an identity with something in it ──
const now = new Date().toISOString();
const stats = { name: NAME, born: true, version: 'test', build: 'test', ledger_seq: 112, lifetime_ticks: 1, belief_count: 1, intention_count: 0, experience_count: 1, reflection_count: 0 };
const providers = [{ name: 'Example AI', chat: true, models: ['m1', 'm2'], default_model: 'm1', status: 'ok', endpoint: 'https://api.example.test/v1' }];
const config = { llm: { provider: 'Example AI', model: 'm1', resolved_provider: 'Example AI', resolved_model: 'm1', timeout_seconds: 120, probe_timeout_seconds: 45,
    effort_choice: { levels: ['low', 'high'], in_force: 'high', checked: [] } },
  speech: {}, prompt: { max_tokens: 8000, recent_turns: 20 }, witness: {}, logs: {}, agency: {}, plugins: {}, updates: {}, cognition: { settings: [] }, restart_required: [],
  dashboard: { host: '127.0.0.1', port: 8181, tls: false, require_token: false }, secrets_ok: true };
const identity = { beliefs: [{ id: 'b1', statement: 'Long reports are read whole.', confidence: 0.8, formed_at: now }], intentions: [], experiences: [{ id: 'e1', content: 'A quiet morning.', recorded_at: now }], retired: [], retired_more: 0, brief: 'Water the plants.', charter: '', synthesis: '',
  note: { text: 'Good morning. I shipped the parser.', written_at: now, unchecked: 0, not_succeeded: [], not_succeeded_more: 0, claims: [{ sentence: 'I shipped the parser.', entries: ['12'], outcomes: [] }] } };
const work = { live: [], queued: 0, alarms: [], delivered: [{ id: 'd1', description: 'The grant letter', project: 'p1', delivered_at: now, result: 'Done.' }] };
const projects = [{ id: 'p1', name: 'Grants', cwd: '/tmp/grants', state: 'open', updated_at: now }];
const words = (n, role, content) => ({ id: 'w' + n, sequence: String(n), kind: 'message', role, content, turn_id: 't' + n, recorded_at: now, details: {} });
const held = [words(1, 'operator', 'Hello'), words(2, 'resident', 'Good morning. The draft is done.')];
const answer = { config: { config }, providers: { providers }, identity: { identity }, work: { work }, projects: { projects }, asks: { asks: [] }, continuity: { continuity: { mode: 'normal', ledger_seq: 112 } },
  sections: { sections: [] }, spend: { spend: { zone: 'UTC', today: now.slice(0, 10), days: [] } }, steering: { steering: [] }, workspace: { workspace: {} }, logs: { logs: [] }, speech_lists: {}, ui_theme: {}, ui_layout: {}, sandbox: { sandbox: { roots: [], enabled: true } }, tools: { tools: [{ name: 'shell', description: 'run a command', enabled: true }] } };
const answered = new Set();
function host() {
  for (const q of [...sent]) {
    if (!q.request_id || answered.has(q.request_id)) continue;
    answered.add(q.request_id);
    if (q.type === 'query' && q.query === 'interaction') {
      const source = q.interaction_query.source, fingerprint = 'fp-' + q.request_id;
      say({ type: 'interaction_page', request_id: q.request_id, interaction_window: { fingerprint, has_older: false, has_newer: false },
        interaction_page: { version: 1, source, identity: 'i1', incarnation: source, fingerprint, cursor: '', rows: source === 'recorded' ? held : [] } });
    } else if (q.type === 'query' && answer[q.query]) say(Object.assign({ type: q.query, request_id: q.request_id }, answer[q.query]));
  }
}
const settle = async (n = 6) => { for (let i = 0; i < n; i++) { host(); await tick(); } };

// ── a press: of something on the screen, by what it is called ──
const PRESSABLE = 'a, button, summary, [role="menuitem"], [role="menuitemradio"], [role="tab"], select';
const nameOf = el => norm(el.getAttribute('aria-label')) || norm(el.textContent) || norm(el.title);
const onScreen = () => [...document.querySelectorAll(PRESSABLE)].filter(shown);
const find = what => onScreen().find(el => what instanceof RegExp ? what.test(nameOf(el)) : nameOf(el) === what);
const land = async () => { document.body.click(); S.go('chat'); await settle(3); };
// A tap as a person makes it on a control that reads the pointer: pressed, then released.
const tap = el => { for (const type of ['pointerdown', 'pointerup']) el.dispatchEvent(new PointerEvent(type, { bubbles: true, cancelable: true })); };
// A microphone for a rig that has none: getUserMedia answers with a real stream, an AudioContext's own.
// opened says the page asked it for that stream: a pressed control alone does not show a microphone was used.
const micStandIn = (() => {
  let original = null, ctx = null, opens = 0;
  return {
    on() { opens = 0; ctx = new AudioContext(); const dest = ctx.createMediaStreamDestination(); original = navigator.mediaDevices.getUserMedia; navigator.mediaDevices.getUserMedia = async () => { opens++; return dest.stream; }; },
    off() { navigator.mediaDevices.getUserMedia = original; if (ctx) ctx.close(); ctx = null; },
    opened: () => opens > 0,
  };
})();

const P = 'Add a project or file';
const settings = (where, says) => ({ route: ['Settings', where], says });
const SEES = 'What ' + NAME + ' sees';
// presses is the count on today's page, and trace the trace's own where today's is higher; route
// is the way, in presses, and where the task is itself a press (Quote, a theme, a level) that
// press is the route's last and check sees what it did; control is what the task is for, or says
// the words the page has come to, read from the screen. press is the route's last press where the
// control reads the pointer and not a click. absent says why a way the trace gives is not on today's
// page; unpressed, why a task's own press is not made here.
const TASKS = [
  { task: 'Say something to them', presses: 0, route: [], control: '#msg-input' },
  { task: 'Answer their question', presses: 0, route: [], before: () => say({ type: 'asks', asks: [{ id: 'a1', kind: 'clarify', from: 'identity', text: 'Which week?' }] }), after: () => say({ type: 'asks', asks: [] }), control: '#views .c-ask' },
  { task: 'Stop an answer', presses: 0, route: [], before: () => say({ type: 'response', stream: true }), control: '#send-btn[data-state="answering"]', after: () => say({ type: 'response', response: 'Done.', turn_id: 't9' }) },
  { task: 'Attach a file', presses: 1, route: [P], control: '#plus-files' },
  // The rig has no microphone, so the row stands one in, as mic_browser_test and the voice journey do (B11/D2,
  // mic's own gesture, a press and a release.
  { task: 'Talk by voice', presses: 1, route: [/^Interactive — tap to talk/], press: tap, check: () => { const m = document.getElementById('mic'); return micStandIn.opened() && m.classList.contains('live') && m.getAttribute('aria-pressed') === 'true'; },
    before: () => { micStandIn.on(); say({ type: 'status', stats: { ...stats, voice_state: 'cloud' } }); },
    after: () => { tap(document.getElementById('mic')); micStandIn.off(); say({ type: 'status', stats }); } },
  { task: 'Set the thinking level for a turn', presses: 3, route: [P, /^Thinking:/, /^low/i], check: () => sent.some(f => f.type === 'effort_set' && f.effort === 'low') },
  { task: 'Open the page on a phone', presses: 2, ...settings('Phone and other devices', /on your phone/) },
  { task: 'Change the model', presses: 2, ...settings('Model', /The model Mira thinks with/), control: '#cfg-model' },
  { task: 'Change the model, from the reply box', presses: 2, route: [P, /^Model: /], control: '#cfg-model' },
  { task: 'Is everything all right?', presses: 1, route: ['Settings'], says: /Everything is working/ },
  { task: 'Read the record', presses: 2, route: [/^About /, 'Record'], control: '#record-stack' },
  { task: 'Recall by a cue, in the beliefs', presses: 2, route: [/^About /, 'Beliefs'], control: '#mem-search' },
  { task: 'Recall by a cue, in the experiences', presses: 2, route: [/^About /, 'Experiences'], says: /Kind/ },
  { task: 'See why they believe something', presses: 2, route: ['A note from Mira', '#12'], at: '#/identity/record/12' },
  { task: 'See why they believe something, from About', presses: 3, trace: 2, route: [/^About /, 'Beliefs', 'Why?'], control: '[aria-expanded="true"]' },
  // The reply box holds a draft: the quote goes on a line after it, and the draft is kept.
  { task: 'Tell them you think a belief is wrong, from the note', presses: 2, route: ['A note from Mira', 'Quote to ' + NAME], before: () => { document.getElementById('msg-input').value = 'A draft of mine.'; }, check: () => document.getElementById('msg-input').value === 'A draft of mine.\n' + NAME + ', about "I shipped the parser.": ', after: () => { document.getElementById('msg-input').value = ''; } },
  { task: 'Tell them you think a belief is wrong, from About', presses: 3, route: [/^About /, 'Beliefs', 'Quote to ' + NAME], check: () => document.getElementById('msg-input').value.includes('Long reports are read whole.'), after: () => { document.getElementById('msg-input').value = ''; } },
  { task: 'Read the morning brief', presses: 2, route: [/^About /, 'Who they are'], says: /Their notes to themselves/ },
  { task: 'Resume a project', presses: 2, route: ['Projects', /Grants/], control: '#proj-work' },
  { task: 'Grade a delivered result, from the project', presses: 3, route: ['Projects', /Grants/], control: '#projects-delivered' },
  { task: 'Grade a delivered result, from About', presses: 2, route: [/^About /, 'Who they are'], says: /Working on/ },
  { task: 'Install or update a plugin', presses: 2, ...settings('Plugins and permissions', /Plugins · /) },
  // A10 (343b9fdb3) draws the folders and the tool switches on Plugins and permissions itself.
  { task: 'Folders', presses: 2, route: ['Settings', 'Plugins and permissions'], says: /Add a folder/ },
  { task: 'Tool switches', presses: 2, route: ['Settings', 'Plugins and permissions'], control: '[data-tool="shell"]' },
  { task: 'Messages, contacts, held mail', presses: 2, ...settings('People and messages', /Messages|Contacts|People/) },
  { task: 'Send my notices to me off the dashboard', presses: 2, ...settings('People and messages', /notices|Notices/) },
  { task: 'Backups and restore', presses: 2, ...settings('Backups', /[Ss]napshot|Backups/) },
  { task: 'Update, restart, uninstall', presses: 2, ...settings('App', /Update|Restart/) },
  { task: 'Theme', presses: 2, ...settings('App', /[Tt]heme/) },
  { task: 'Theme, from the top bar', presses: 1, route: ['Switch to the dark theme'], check: () => document.documentElement.getAttribute('data-theme') === 'dark', after: () => find('Switch to the light theme')?.click() },
  { task: 'The route and addresses', presses: 2, ...settings('Access', /The route and addresses/) },
  { task: 'What the model was sent', presses: 3, route: ['Settings', 'Technical', SEES], says: new RegExp(SEES) },
  ...[['Verification', /Verification/], ['Reflection', /Reflection/], ['Logs', /Logs/], ['Storage', /Storage/], ['Turn and tool limits', /Turn and tool limits/], ['Settings in force', /Settings in force/], ['Layout', /Layout/]].map(([panel, says]) =>
    ({ task: 'Technical: ' + panel, presses: 3, route: ['Settings', 'Technical', panel], says })),
];

async function walk(t) {
  if (t.absent) return '';
  await land();
  if (t.before) { t.before(); await settle(3); }
  let done = 0;
  for (const step of t.route) {
    // A step waits for its door as the last one waits for its result: a lazily loaded view can take longer than
    // one settle on a loaded host (2026-12-06: Technical's panel, in one browser, once, in a full-race gate's browser stage).
    let el = find(step);
    for (let i = 0; !el && i < 40; i++) { await settle(1); el = find(step); }
    if (!el) return 'no ' + step + ' on the screen after ' + done + ' presses; the screen offers: ' + onScreen().map(nameOf).filter(Boolean).slice(0, 40).join(' | ');
    if (t.press && done === t.route.length - 1) t.press(el); else el.click();
    done++;
    await settle();
  }
  const here = () => (!t.control || shown(document.querySelector(t.control))) && (!t.says || t.says.test(norm(document.querySelector('#views').innerText))) && (!t.at || location.hash === t.at) && (!t.check || t.check());
  const reached = await (async () => { for (let i = 0; i < 40; i++) { if (here()) return true; await settle(1); } return false; })();
  if (t.after) { t.after(); await settle(2); }
  if (t.route.length > t.presses) return 'takes ' + t.route.length + ' presses, and the trace says ' + t.presses;
  return reached ? '' : (t.check ? 'what the last press does was not seen' : (t.control || t.says || t.at) + ' is not on the screen') + ' after ' + done + ' presses; the page reads: ' + norm(document.querySelector('#views').innerText).slice(0, 160) + '; hash ' + location.hash;
}

// The straight route: Search is one key, and finds a task by the words the trace gives it.
async function searches() {
  const out = [];
  for (const [words, finds] of [['change the model', 'Change the model'], ['phone', 'Use on your phone'], ['status', 'Status'], ['plugin', 'Plugins and permissions'], ['theme', 'Change the theme']]) {
    await land();
    const open = find('Search or jump to (Ctrl K)');
    if (!open) { out.push('Search is not on the screen'); break; }
    open.click(); await settle(2);
    const box = document.querySelector('.c-menu input');
    if (!box) { out.push('Search did not open'); break; }
    box.value = words; box.dispatchEvent(new Event('input', { bubbles: true })); await settle(2);
    const rows = [...document.querySelectorAll('.c-menu__row')].filter(shown).map(r => norm(r.textContent));
    if (!rows.some(r => r.includes(finds))) out.push('Search for ' + words + ' does not offer ' + finds + ': ' + rows.join(' | '));
    box.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })); await settle(1);
  }
  return out;
}

async function run() {
  await until(() => sockets.length > 0);
  sockets[0].open(); await tick();
  say({ type: 'status', stats }); say({ type: 'continuity', continuity: { mode: 'normal', ledger_seq: 112 } }); say({ type: 'config', config }); say({ type: 'providers', providers }); say({ type: 'identity', identity }); say({ type: 'work', work }); say({ type: 'projects', projects });
  say({ type: 'sandbox', sandbox: { enabled: true, base: '/home/mira', roots: [{ path: '/home/mira/work' }], extra_roots: [] } }); say({ type: 'tools', tools: answer.tools.tools });
  say({ type: 'interaction_changed' });
  await settle(10);
  const failed = [], tasksFailed = [];
  // A born identity lands on the conversation by itself, before any task resets the page there.
  if (S.view !== 'chat' || !shown(document.getElementById('msg-input'))) failed.push('the page does not land on the conversation: view ' + S.view + ', hash ' + location.hash);
  for (const t of TASKS) { const why = await walk(t); if (why) tasksFailed.push(t.task + ': ' + why); }
  failed.push(...await searches());
  const list = (what, rows) => what + ': ' + (rows.length ? '\n  - ' + rows.join('\n  - ') : 'none');
  const higher = TASKS.filter(t => t.trace !== undefined && !t.absent).map(t => t.task + ': ' + t.presses + ' presses here, ' + t.trace + ' in the trace');
  const absent = TASKS.filter(t => t.absent).map(t => t.task + ': ' + t.absent);
  const unpressed = TASKS.filter(t => t.unpressed).map(t => t.task + ': ' + t.unpressed);
  const walked = TASKS.filter(t => !t.absent).length;
  // The count is of the tasks walked; the landing and the searches are said beside it, not counted in it.
  report(failed.length || tasksFailed.length ? 'FAIL: ' + tasksFailed.length + ' of ' + walked + ' tasks' + (failed.length ? ', and ' + failed.length + ' more' : '') + ':\n  - ' + [...tasksFailed, ...failed].join('\n  - ')
    : 'OK\nlanded on the conversation; ' + walked + ' tasks reached\n' + list('higher than the trace', higher) + '\n' + list('a way the trace gives that today\'s page has not', absent) + '\n' + list('reached, its own press not made here', unpressed));
}
run().catch(e => report('FAIL: the run stopped: ' + ((e && e.message) || e)));
`

func topTasksPage(t *testing.T) (string, map[string][]byte) {
	t.Helper()
	read := func(p string) []byte {
		b, err := staticFS.ReadFile("static/" + p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		return b
	}
	frame := string(read("index.html"))
	const first = `<script src="./theme-boot.js"></script>`
	if !strings.Contains(frame, first) || !strings.Contains(frame, "</body>") {
		t.Fatal("index.html no longer has the shape this test loads it by")
	}
	page := strings.Replace(frame, first, `<script src="/__socket.js"></script>`+first, 1)
	page = strings.Replace(page, "</body>", `<script type="module" src="/__measure.js"></script></body>`, 1)
	return page, map[string][]byte{"/__socket.js": []byte(statusFakeSocketJS), "/__measure.js": []byte(topTasksJS), "/theme.css": read("theme.css"), "/layout.css": read("layout.css"), "/custom.css": read("custom.css")}
}

const topTasksStartJS = `
import { report, until } from '/__harness.js';
const sockets = window.__sockets;
async function run() {
  await until(() => sockets.length > 0);
  sockets[0].open();
  sockets[0].say({ type: 'status', stats: { name: '', born: false, version: 'test', build: 'test', ledger_seq: 0, lifetime_ticks: 0, belief_count: 0, intention_count: 0, experience_count: 0, reflection_count: 0 } });
  sockets[0].say({ type: 'providers', providers: [{ name: 'Example AI', chat: true, models: ['m1'], default_model: 'm1', status: 'ok', default: true }] });
  await until(() => { const b = document.getElementById('fb-birth'); return b && b.getClientRects().length; }, 8000);
  const begin = document.getElementById('fb-birth');
  report(begin && begin.getClientRects().length ? 'OK' : 'FAIL: with none born, Begin is not on the first screen: ' + document.getElementById('views').innerText.slice(0, 200));
}
run().catch(e => report('FAIL: the run stopped: ' + ((e && e.message) || e)));
`

func TestTopTasksFromWhereThePageLands(t *testing.T) {
	page, modules := topTasksPage(t)
	headers := map[string]string{"Content-Security-Policy": uiCSP}
	t.Run("desktop", func(t *testing.T) { runPageInEnginesAtSizeWithHeaders(t, page, modules, headers, 1280, 900) })
	t.Run("phone", func(t *testing.T) { runPageInEnginesAtSizeWithHeaders(t, page, modules, headers, 390, 844) })
	t.Run("start an identity", func(t *testing.T) {
		start := map[string][]byte{}
		for k, v := range modules {
			start[k] = v
		}
		start["/__measure.js"] = []byte(topTasksStartJS)
		runPageInEnginesAtSizeWithHeaders(t, page, start, headers, 1280, 900)
	})
}
