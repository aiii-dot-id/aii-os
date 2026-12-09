package dashboard

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
)

const viewsNeededHeadJS = `import { report, until } from '/__harness.js';
import { S } from '/state.js';
const sockets = window.__sockets;
const problems = [];
const check = (ok, what) => { if (!ok) problems.push(what); };
const fetched = path => performance.getEntriesByType('resource').some(e => new URL(e.name).pathname === path);
const before = href => { const l = document.querySelector('link[href="./' + href + '"]'), c = document.querySelector('link[href="./custom.css"]'); return !!(l && c && (l.compareDocumentPosition(c) & Node.DOCUMENT_POSITION_FOLLOWING)); };
// What About draws from: an identity with nothing in it yet.
const IDENTITY = { beliefs: [], intentions: [], experiences: [], synthesis: '', brief: '', charter: '' };
const stats = (name, born = true) => ({ born, name, version: 'test', build: 'test', ledger_seq: 9, lifetime_ticks: 1, belief_count: 0, intention_count: 0, experience_count: 0, reflection_count: 0 });
`

const viewsNeededOpenJS = viewsNeededHeadJS + `async function run() {
  await until(() => sockets.length > 0);
  sockets[0].open();
  sockets[0].say({ type: 'status', stats: stats('Mira') }); sockets[0].say({ type: 'identity', identity: IDENTITY });
  await until(() => S.view === 'home', 4000);
  // waits by design: an absence is read, after Home has had the time to
  // fetch what it would.
  await new Promise(r => setTimeout(r, 300));
  const early = ['/views/identity.js', '/views/memory.js', '/views/settings/status.js', '/views/firstrun/start.js', '/views/identity/who.css', '/views/settings/status.css', '/views/firstrun/start.css'].filter(fetched);
  check(!early.length, 'Home fetched what it does not draw: ' + early.join(', '));

  location.hash = '#/identity';
  // About is offered once all its modules and sheets have loaded, so the
  // wait is for each thing read below, not for the first of them.
  const aboutOffered = () => typeof S.later?.renderIdentity === 'function' && typeof S.later?.renderMemory === 'function';
  await until(() => fetched('/views/identity.js') && fetched('/views/identity/who.css') && before('views/identity/who.css') && aboutOffered(), 6000).catch(() => {});
  check(fetched('/views/identity.js') && fetched('/views/identity/who.css'), 'About was not fetched with its sheet when it was opened');
  check(before('views/identity/who.css'), "About's sheet is not placed before custom.css");
  check(aboutOffered(), 'what About exports was not offered to the socket');
  await until(() => document.querySelector('.who__part'), 3000).catch(() => {});
  const part = document.querySelector('.who__part');
  check(part && getComputedStyle(part).display === 'flex', 'About was not drawn styled');

  location.hash = '#/settings/status';
  await until(() => document.getElementById('status-heading'), 6000).catch(() => {});
  check(fetched('/views/settings/status.js') && fetched('/views/settings/status.css') && before('views/settings/status.css'), 'Status was not fetched with its sheet, before custom.css, when it was opened');
  check(typeof S.later.renderStatus === 'function', 'what Status exports was not offered to the socket');
  const heading = document.getElementById('status-heading');
  check(heading && getComputedStyle(heading).fontWeight === '600', 'Status was not drawn styled');
  check(!fetched('/views/firstrun/start.js'), 'a page with an identity fetched first run');
  report(problems.length ? 'FAIL: ' + problems.join('\n  - ') : 'OK');
}
run().catch(e => report('FAIL: the run stopped: ' + ((e && e.message) || e) + (problems.length ? '\n  - ' + problems.join('\n  - ') : '')));
`

const viewsNeededFirstRunJS = viewsNeededHeadJS + `async function run() {
  await until(() => sockets.length > 0);
  sockets[0].open();
  sockets[0].say({ type: 'providers', providers: [{ name: 'Alpha Cloud', chat: true, models: ['a-1'] }, { name: 'Beta Local', chat: true, models: ['b-1'] }] });
  sockets[0].say({ type: 'status', stats: stats('', false) });
  await until(() => document.getElementById('fb-provider') && document.getElementById('fb-provider').options.length > 1, 6000).catch(() => {});
  check(fetched('/views/firstrun/start.js') && fetched('/views/firstrun/start.css') && before('views/firstrun/start.css'), 'first run was not fetched with its sheet, before custom.css, when no identity was found');
  const names = [...((document.getElementById('fb-provider') || {}).options || [])].map(o => o.textContent);
  check(names.includes('Alpha Cloud') && names.includes('Beta Local'), 'first run did not draw the services the page held before it arrived: ' + names.join(', '));
  check(!fetched('/views/identity.js') && !fetched('/views/settings/status.js'), 'first run fetched About or Status');
  report(problems.length ? 'FAIL: ' + problems.join('\n  - ') : 'OK');
}
run().catch(e => report('FAIL: the run stopped: ' + ((e && e.message) || e) + (problems.length ? '\n  - ' + problems.join('\n  - ') : '')));
`

const viewsNeededBrokenJS = viewsNeededHeadJS + `async function run() {
  await until(() => sockets.length > 0);
  sockets[0].open();
  sockets[0].say({ type: 'status', stats: stats('', false) });
  await until(() => document.getElementById('boot-failure'), 6000).catch(() => {});
  const boot = document.getElementById('boot-failure');
  check(boot && boot.textContent.includes('This page could not load.'), 'a first run that did not arrive was not said: ' + (boot && boot.textContent));
  sockets[0].say({ type: 'status', stats: stats('', false) });
  // waits by design: an absence is read, after the next frame has had the
  // time to ask for first run again and be refused again.
  await new Promise(r => setTimeout(r, 300));
  check(document.querySelectorAll('#boot-failure').length === 1, 'the first run that did not arrive was said more than once');
  document.dispatchEvent(new KeyboardEvent('keydown', { key: 'k', ctrlKey: true, bubbles: true }));
  await until(() => document.getElementById('part-failure'), 6000).catch(() => {});
  const part = document.getElementById('part-failure');
  check(part && part.textContent.includes('Search did not open.'), 'a Search that did not arrive was not said: ' + (part && part.textContent));
  report(problems.length ? 'FAIL: ' + problems.join('\n  - ') : 'OK');
}
run().catch(e => report('FAIL: the run stopped: ' + ((e && e.message) || e) + (problems.length ? '\n  - ' + problems.join('\n  - ') : '')));
`

func TestAboutStatusAndFirstRunAreFetchedWhenFirstNeeded(t *testing.T) {
	t.Run("About and Status, opened", func(t *testing.T) {
		runRealPage(t, statusFakeSocketJS, viewsNeededOpenJS, homeStyles)
	})
	t.Run("first run, with no identity", func(t *testing.T) {
		runRealPage(t, statusFakeSocketJS, viewsNeededFirstRunJS, homeStyles)
	})
	t.Run("first run and Search, when they do not arrive", func(t *testing.T) {
		broken := []byte("throw new Error('a copy from another build');\n")
		runRealPageServing(t, statusFakeSocketJS, viewsNeededBrokenJS, homeStyles, map[string][]byte{"/views/firstrun/start.js": broken, "/shell/menu.js": broken})
	})
}

const viewsSheetSharedJS = viewsNeededHeadJS + `let release = null;
new MutationObserver(ms => { for (const m of ms) for (const n of m.addedNodes) {
  if (n.tagName === 'LINK' && n.getAttribute('href') === './components/filter/filter.css' && n.onload) {
    const loaded = n.onload; n.onload = () => { release = () => loaded.call(n); };
  }
} }).observe(document.head, { childList: true });
async function run() {
  await until(() => sockets.length > 0);
  sockets[0].open();
  sockets[0].say({ type: 'status', stats: stats('Mira') }); sockets[0].say({ type: 'identity', identity: IDENTITY });
  await until(() => S.view === 'home', 4000);
  location.hash = '#/record';
  await until(() => document.querySelector('link[href="./components/filter/filter.css"]'), 6000).catch(() => {});
  location.hash = '#/identity';
  await until(() => release && fetched('/views/identity.js') && fetched('/views/identity/who.css') && fetched('/views/identity/beliefs.css'), 6000).catch(() => {});
  // waits by design: an absence is read, after About's own modules and
  // sheets have arrived and only the shared sheet's load is held.
  await new Promise(r => setTimeout(r, 300));
  check(release, 'the shared sheet was not loading when About was opened');
  check(!document.querySelector('.who__part') && typeof S.later?.renderIdentity !== 'function', 'About was drawn before a sheet it shares with the Record had loaded');
  if (release) release();
  await until(() => document.querySelector('.who__part'), 6000).catch(() => {});
  const part = document.querySelector('.who__part');
  check(part && getComputedStyle(part).display === 'flex' && typeof S.later?.renderIdentity === 'function', 'About was not drawn once the shared sheet had loaded');
  report(problems.length ? 'FAIL: ' + problems.join('\n  - ') : 'OK');
}
run().catch(e => report('FAIL: the run stopped: ' + ((e && e.message) || e) + (problems.length ? '\n  - ' + problems.join('\n  - ') : '')));
`

const viewsSheetFailedJS = viewsNeededHeadJS + `let asked = 0;
new MutationObserver(ms => { for (const m of ms) for (const n of m.addedNodes) {
  if (n.tagName === 'LINK' && n.getAttribute('href') === './views/identity/who.css' && !asked++) n.dispatchEvent(new Event('error'));
} }).observe(document.head, { childList: true });
const linked = () => document.querySelectorAll('link[href="./views/identity/who.css"]').length;
async function run() {
  await until(() => sockets.length > 0);
  sockets[0].open();
  sockets[0].say({ type: 'status', stats: stats('Mira') }); sockets[0].say({ type: 'identity', identity: IDENTITY });
  await until(() => S.view === 'home', 4000);
  location.hash = '#/identity';
  await until(() => document.getElementById('part-failure'), 6000).catch(() => {});
  const bar = document.getElementById('part-failure');
  check(bar && bar.textContent.includes('did not open.'), 'a sheet that did not load was not said: ' + (bar && bar.textContent));
  check(!document.querySelector('.who__part'), 'About was drawn without a sheet that did not load');
  check(linked() === 0, 'the sheet that did not load was left in the page');
  location.hash = '#/home';
  await until(() => S.view === 'home', 4000);
  location.hash = '#/identity';
  await until(() => document.querySelector('.who__part'), 6000).catch(() => {});
  const part = document.querySelector('.who__part');
  check(asked === 2, 'the sheet was not asked for again when About was opened again: asked ' + asked + ' times');
  check(part && getComputedStyle(part).display === 'flex', 'About was not drawn styled when it was opened again');
  check(linked() === 1, 'the sheet is in the page ' + linked() + ' times, not once');
  report(problems.length ? 'FAIL: ' + problems.join('\n  - ') : 'OK');
}
run().catch(e => report('FAIL: the run stopped: ' + ((e && e.message) || e) + (problems.length ? '\n  - ' + problems.join('\n  - ') : '')));
`

const viewsRedrawHeadJS = viewsNeededHeadJS + `let release = null, failing = '', asked = 0;
const holding = href => new MutationObserver(ms => { for (const m of ms) for (const n of m.addedNodes) {
  if (n.tagName !== 'LINK' || n.getAttribute('href') !== './' + href) continue;
  if (failing && !asked++) { n.dispatchEvent(new Event('error')); continue; }
  if (!failing && n.onload) { const loaded = n.onload; n.onload = () => { release = () => loaded.call(n); }; }
} }).observe(document.head, { childList: true });
const experience = words => ({ type: 'identity', identity: { beliefs: [], intentions: [], retired: [], experiences: [{ id: 'x1', content: words, category: 'work', created_at: '2026-11-01T07:00:00Z' }] } });
const start = async () => {
  await until(() => sockets.length > 0);
  sockets[0].open();
  sockets[0].say({ type: 'status', stats: stats('Mira') }); sockets[0].say({ type: 'identity', identity: IDENTITY });
  await until(() => S.view === 'home', 4000);
};
// waits by design: an absence is read, after the frame has been dispatched.
const settle = () => new Promise(r => setTimeout(r, 300));
const finish = () => report(problems.length ? 'FAIL: ' + problems.join('\n  - ') : 'OK');
const failed = e => report('FAIL: the run stopped: ' + ((e && e.message) || e) + (problems.length ? '\n  - ' + problems.join('\n  - ') : ''));
`

const viewsRedrawHeldJS = viewsRedrawHeadJS + `holding('views/identity/experiences.css');
async function run() {
  await start();
  location.hash = '#/identity/experiences';
  await until(() => release && S.renderExperiences, 6000).catch(() => {});
  check(release && S.renderExperiences, 'rig: the module has not run with its sheet held');
  const stack = document.getElementById('experiences-stack');
  sockets[0].say(experience('The first words.'));
  await settle();
  check(!stack.children.length, 'a frame drew Experiences before its sheet had loaded: ' + stack.textContent);
  sockets[0].say(experience('The latest words.'));
  await settle();
  check(!stack.children.length, 'a second frame drew Experiences before its sheet had loaded: ' + stack.textContent);
  if (release) release();
  await until(() => /The latest words/.test(stack.textContent), 6000).catch(() => {});
  check(/The latest words/.test(stack.textContent) && !/The first words/.test(stack.textContent), 'the latest frame was not drawn once the sheet had loaded: ' + stack.textContent);
  sockets[0].say(experience('Words after it.'));
  await until(() => /Words after it/.test(stack.textContent), 6000).catch(() => {});
  check(/Words after it/.test(stack.textContent), 'a frame after the sheet had loaded did not draw: ' + stack.textContent);
  finish();
}
run().catch(failed);
`

const viewsTechnicalHeldJS = viewsRedrawHeadJS + `holding('views/settings/technical/technical.css');
async function run() {
  await start();
  location.hash = '#/settings/technical/verification';
  await until(() => release && S.renderTechnical, 6000).catch(() => {});
  check(release && S.renderTechnical, 'rig: Technical has not run with its sheet held');
  const stack = document.getElementById('technical-stack');
  sockets[0].say({ type: 'config', config: { witness: { url: 'https://witness.test', interval_events: 100 }, logs: { dir: 'log' }, restart_required: [] } });
  await settle();
  check(!stack.children.length, 'a frame drew Technical before its sheet had loaded: ' + stack.textContent);
  location.hash = '#/settings/technical/logs';
  await settle();
  check(!stack.children.length, 'an address within it drew Technical before its sheet had loaded: ' + stack.textContent);
  if (release) release();
  const title = () => (document.querySelector('.technical__title') || {}).textContent;
  await until(() => title() === 'Logs', 6000).catch(() => {});
  check(title() === 'Logs', 'the panel last asked for was not drawn once the sheet had loaded: ' + title());
  finish();
}
run().catch(failed);
`

const viewsStatusHeldJS = viewsRedrawHeadJS + `holding('views/settings/status.css');
async function run() {
  await start();
  location.hash = '#/settings/status';
  await until(() => release && S.renderStatus, 6000).catch(() => {});
  check(release && S.renderStatus, 'rig: Status has not run with its sheet held');
  const stack = document.getElementById('status-stack');
  sockets[0].say({ type: 'status', stats: stats('Mira') }); sockets[0].say({ type: 'identity', identity: IDENTITY });
  await settle();
  check(!stack.children.length, 'a frame drew Status before its sheet had loaded: ' + stack.textContent);
  if (release) release();
  await until(() => stack.children.length, 6000).catch(() => {});
  check(stack.children.length, 'Status was not drawn once its sheet had loaded');
  finish();
}
run().catch(failed);
`

const viewsRedrawFailedJS = viewsRedrawHeadJS + `failing = 'yes'; holding('views/identity/experiences.css');
async function run() {
  await start();
  location.hash = '#/identity/experiences';
  await until(() => document.getElementById('part-failure'), 6000).catch(() => {});
  check(document.getElementById('part-failure'), 'a sheet that did not load was not said');
  // A sheet's failure can come before the modules have run: the redraw must be
  // installed, or the frame below would have nothing to go through.
  await until(() => S.renderExperiences, 6000).catch(() => {});
  check(S.renderExperiences, 'rig: the module has not run');
  const stack = document.getElementById('experiences-stack');
  sockets[0].say(experience('Words too soon.'));
  await settle();
  check(!stack.children.length, 'a frame drew Experiences after its sheet had failed: ' + stack.textContent);
  location.hash = '#/home';
  await until(() => S.view === 'home', 4000);
  location.hash = '#/identity/experiences';
  await until(() => /Words too soon/.test(stack.textContent), 6000).catch(() => {});
  check(asked === 2, 'the sheet was not asked for again: asked ' + asked + ' times');
  check(/Words too soon/.test(stack.textContent), 'opened again, Experiences did not draw what the page holds: ' + stack.textContent);
  sockets[0].say(experience('Words after it.'));
  await until(() => /Words after it/.test(stack.textContent), 6000).catch(() => {});
  check(/Words after it/.test(stack.textContent), 'a frame after the sheet came did not draw: ' + stack.textContent);
  finish();
}
run().catch(failed);
`

const viewsRedrawBackupsJS = viewsRedrawHeadJS + `holding('views/identity/who.css');
async function run() {
  await start();
  location.hash = '#/settings/all';
  await until(() => S.later?.applyBackups, 6000).catch(() => {});
  check(S.later?.applyBackups, 'rig: Settings has not offered Backups');
  location.hash = '#/identity';
  await until(() => release && S.renderIdentityView, 6000).catch(() => {});
  check(release && S.renderIdentityView, 'rig: About has not run with its sheet held');
  const stack = document.getElementById('identity-stack');
  sockets[0].say({ type: 'backups', backups: { action: 'status', view: { enabled: true, snapshots: [] } } });
  await settle();
  check(!stack.children.length, 'a Backups frame drew About before its sheet had loaded: ' + stack.textContent);
  if (release) release();
  await until(() => stack.children.length, 6000).catch(() => {});
  check(stack.children.length, 'About was not drawn once its sheet had loaded');
  finish();
}
run().catch(failed);
`

const viewsProjectsHeadJS = viewsRedrawHeadJS + `holding('views/projects.css');
const projectsFrame = name => ({ type: 'projects', projects: [{ id: 'p1', name, state: 'open', dir: '/p/one' }] });
const projectsView = () => document.getElementById('view-projects');
`

const viewsProjectsHeldJS = viewsProjectsHeadJS + `async function run() {
  await start();
  location.hash = '#/projects';
  await until(() => release && S.gradeAnswered, 6000).catch(() => {});
  check(release && S.gradeAnswered, 'rig: Projects has not run with its sheet held');
  sockets[0].say(projectsFrame('The first name'));
  await settle();
  check(!/The first name/.test(projectsView().textContent), 'a frame drew Projects before its sheet had loaded: ' + projectsView().textContent);
  check(!S.later?.renderProjects, 'Projects was offered to the socket before its sheet had loaded');
  if (release) release();
  await until(() => /The first name/.test(projectsView().textContent), 6000).catch(() => {});
  check(/The first name/.test(projectsView().textContent), 'Projects was not drawn once its sheet had loaded: ' + projectsView().textContent);
  sockets[0].say(projectsFrame('A later name'));
  await until(() => /A later name/.test(projectsView().textContent), 6000).catch(() => {});
  check(/A later name/.test(projectsView().textContent), 'a frame after the sheet had loaded did not draw: ' + projectsView().textContent);
  finish();
}
run().catch(failed);
`

const viewsProjectsFailedJS = viewsProjectsHeadJS + `failing = 'yes';
async function run() {
  await start();
  location.hash = '#/projects';
  await until(() => document.getElementById('part-failure'), 6000).catch(() => {});
  check(document.getElementById('part-failure'), 'a sheet that did not load was not said');
  await until(() => S.gradeAnswered, 6000).catch(() => {});
  check(S.gradeAnswered, 'rig: Projects has not run');
  sockets[0].say(projectsFrame('Words too soon'));
  await settle();
  check(!/Words too soon/.test(projectsView().textContent), 'a frame drew Projects after its sheet had failed: ' + projectsView().textContent);
  location.hash = '#/home';
  await until(() => S.view === 'home', 4000);
  location.hash = '#/projects';
  await until(() => /Words too soon/.test(projectsView().textContent), 6000).catch(() => {});
  check(asked === 2, 'the sheet was not asked for again: asked ' + asked + ' times');
  check(/Words too soon/.test(projectsView().textContent), 'opened again, Projects did not draw what the page holds: ' + projectsView().textContent);
  finish();
}
run().catch(failed);
`

const viewsSettingsHeadJS = viewsRedrawHeadJS + `const settingsConfig = { type: 'config', config: { llm: {}, speech: { stt: {}, tts: {}, services: [] }, prompt: {}, witness: {}, logs: {}, agency: {}, plugins: {}, identity: {}, public_name: {}, contacts: [], channels: [], restart_required: [], dashboard: { host: '127.0.0.1', port: 1, tls: false } } };
const settingsStack = () => document.getElementById('settings-stack');
`

const viewsSettingsHeldJS = viewsSettingsHeadJS + `holding(HELD);
async function run() {
  await start();
  sockets[0].say(settingsConfig);
  location.hash = PAGE;
  await until(() => release, 6000).catch(() => {});
  check(release, 'rig: the sheet was not asked for with Settings');
  await until(() => S.settingsSection, 6000).catch(() => {});
  check(S.settingsSection, 'rig: Settings has not run with its sheet held');
  sockets[0].say(settingsConfig);
  S.renderMessages?.();
  await settle();
  check(!settingsStack().children.length, 'a frame drew Settings before its sheet had loaded: ' + settingsStack().textContent);
  check(!S.later?.renderSettings, 'Settings was offered to the socket before its sheet had loaded');
  if (release) release();
  await until(() => settingsStack().querySelector(PART), 6000).catch(() => {});
  const part = settingsStack().querySelector(PART);
  check(part, 'Settings was not drawn once its sheet had loaded: ' + settingsStack().textContent);
  check(part && getComputedStyle(part).display === 'flex', 'Settings was drawn without ' + HELD);
  const link = document.querySelector('link[href="./' + HELD + '"]'), last = document.querySelector('link[href="./custom.css"]');
  check(link && last && (link.compareDocumentPosition(last) & Node.DOCUMENT_POSITION_FOLLOWING), 'the sheet does not stand before custom.css');
  finish();
}
run().catch(failed);
`

const viewsSettingsSearchFirstJS = viewsSettingsHeadJS + `holding('views/settings/people.css');
async function run() {
  await start();
  sockets[0].say(settingsConfig);
  await import('/views/settings.js');
  check(S.renderMessages && S.openSettings, 'rig: Search\'s fetch did not install the redraws');
  check(!settingsStack().children.length, 'rig: fetching the module drew Settings');
  location.hash = '#/settings/messages';
  await until(() => release, 6000).catch(() => {});
  check(release, 'rig: the sheet was not asked for with Settings');
  await settle();
  S.renderMessages();
  S.renderNoticeRoute();
  await settle();
  check(!settingsStack().children.length, 'a redraw the module installed drew Settings before its sheet had loaded: ' + settingsStack().textContent);
  if (release) release();
  await until(() => settingsStack().querySelector('.settings-people'), 6000).catch(() => {});
  check(settingsStack().querySelector('.settings-people'), 'Settings was not drawn once its sheet had loaded');
  finish();
}
run().catch(failed);
`

const viewsSettingsFailedJS = viewsSettingsHeadJS + `failing = 'yes';
holding('views/settings/people.css');
const linked = () => document.querySelectorAll('link[href="./views/settings/people.css"]').length;
async function run() {
  await start();
  sockets[0].say(settingsConfig);
  location.hash = '#/settings/messages';
  await until(() => document.getElementById('part-failure'), 6000).catch(() => {});
  const bar = document.getElementById('part-failure');
  check(bar && bar.textContent.includes('did not open.'), 'a sheet that did not load was not said: ' + (bar && bar.textContent));
  sockets[0].say(settingsConfig);
  await settle();
  check(!settingsStack().children.length, 'a frame drew Settings after its sheet had failed: ' + settingsStack().textContent);
  check(linked() === 0, 'the sheet that did not load was left in the page');
  location.hash = '#/home';
  await until(() => S.view === 'home', 4000);
  location.hash = '#/settings/messages';
  await until(() => settingsStack().querySelector('.settings-people'), 6000).catch(() => {});
  check(asked === 2, 'the sheet was not asked for again: asked ' + asked + ' times');
  const part = settingsStack().querySelector('.settings-people');
  check(part && getComputedStyle(part).display === 'flex', 'opened again, Settings was not drawn with its sheet: ' + settingsStack().textContent);
  check(linked() === 1, 'the sheet is in the page ' + linked() + ' times, not once');
  finish();
}
run().catch(failed);
`

const viewsPluginsHeadJS = viewsRedrawHeadJS + `holding('views/settings/permissions.css');
const pluginsFrame = title => ({ type: 'config', config: { plugins: { autoload: 'T1', catalog: [], pending: [], skips: [], stored: [],
  installed: [{ id: 'org.example.one', title, version: '1.0.0', tier: 'T1', kind: 'plugin', mode: 'wasm', variant: 'wasm', settings: [], grants: {} }] } } });
const pluginsView = () => document.getElementById('view-plugins');
// An actual change of the pages: the plugin's own page placed among the main
// tabs, through the socket's layout and sections frames (sections-frames.js
// then tells Plugins through S.framePagesChanged).
const slots = { 'main-tabs': ['one-page'] };
const pagesChange = () => {
  sockets[0].say({ type: 'layout', layout: { profiles: { desktop: slots, mobile: slots, phone: slots, tablet: slots } } });
  sockets[0].say({ type: 'sections', sections: [{ id: 'one-page', title: 'One page', slot: 'main-tabs', entry: 'index.html', plugin: 'org.example.one' }] });
};
const mounted = () => S.framePagesOf && S.framePagesOf('org.example.one').length > 0;
`

const viewsPluginsHeldJS = viewsPluginsHeadJS + `async function run() {
  await start();
  location.hash = '#/settings/permissions';
  await until(() => release && S.revokeAnswered, 6000).catch(() => {});
  check(release && S.revokeAnswered, 'rig: Plugins has not run with its sheet held');
  sockets[0].say(pluginsFrame('The first title'));
  await settle();
  check(!/The first title/.test(pluginsView().textContent), 'a configuration drew Plugins before its sheet had loaded: ' + pluginsView().textContent);
  check(!S.later?.renderPlugins, 'Plugins was offered to the socket before its sheet had loaded');
  pagesChange();
  await until(mounted, 6000).catch(() => {});
  check(mounted(), 'rig: the plugin\'s page was not mounted');
  await settle();
  check(!/The first title/.test(pluginsView().textContent), 'a change of the pages drew Plugins before its sheet had loaded: ' + pluginsView().textContent);
  if (release) release();
  await until(() => /The first title/.test(pluginsView().textContent), 6000).catch(() => {});
  check(/The first title/.test(pluginsView().textContent), 'Plugins was not drawn once its sheet had loaded: ' + pluginsView().textContent);
  check(pluginsView().querySelector('[data-open-frame="one-page"]'), 'the pages as they then stood were not drawn once the sheet had loaded');
  sockets[0].say(pluginsFrame('A later title'));
  await until(() => /A later title/.test(pluginsView().textContent), 6000).catch(() => {});
  check(/A later title/.test(pluginsView().textContent), 'a configuration after the sheet had loaded did not draw: ' + pluginsView().textContent);
  finish();
}
run().catch(failed);
`

const viewsPluginsFailedJS = viewsPluginsHeadJS + `failing = 'yes';
async function run() {
  await start();
  location.hash = '#/settings/permissions';
  await until(() => document.getElementById('part-failure'), 6000).catch(() => {});
  check(document.getElementById('part-failure'), 'a sheet that did not load was not said');
  await until(() => S.revokeAnswered, 6000).catch(() => {});
  check(S.revokeAnswered, 'rig: Plugins has not run');
  sockets[0].say(pluginsFrame('Words too soon'));
  await settle();
  check(!/Words too soon/.test(pluginsView().textContent), 'a configuration drew Plugins after its sheet had failed: ' + pluginsView().textContent);
  pagesChange();
  await until(mounted, 6000).catch(() => {});
  check(mounted(), 'rig: the plugin\'s page was not mounted');
  await settle();
  check(!/Words too soon/.test(pluginsView().textContent), 'a change of the pages drew Plugins after its sheet had failed: ' + pluginsView().textContent);
  location.hash = '#/home';
  await until(() => S.view === 'home', 4000);
  location.hash = '#/settings/permissions';
  await until(() => /Words too soon/.test(pluginsView().textContent), 6000).catch(() => {});
  check(asked === 2, 'the sheet was not asked for again: asked ' + asked + ' times');
  check(/Words too soon/.test(pluginsView().textContent), 'opened again, Plugins did not draw what the page holds: ' + pluginsView().textContent);
  check(pluginsView().querySelector('[data-open-frame="one-page"]'), 'opened again, Plugins did not draw the pages as they stand');
  finish();
}
run().catch(failed);
`

func TestAViewsRedrawsWaitForItsSheets(t *testing.T) {

	for _, held := range []struct{ name, sheet, page, part string }{
		{"Access's", "views/settings/access.css", "#/settings/messages", ".settings-people"},
		{"People's", "views/settings/people.css", "#/settings/messages", ".settings-people"},
		{"App's", "views/settings/app.css", "#/settings/app", ".settings-app"},
	} {
		t.Run("Settings, a frame while "+held.name+" sheet is held", func(t *testing.T) {
			runRealPage(t, statusFakeSocketJS, "const HELD = '"+held.sheet+"', PAGE = '"+held.page+"', PART = '"+held.part+"';\n"+viewsSettingsHeldJS, homeStyles)
		})
	}
	t.Run("Settings, a redraw while its sheet is held after Search fetched its module", func(t *testing.T) {
		runRealPage(t, statusFakeSocketJS, viewsSettingsSearchFirstJS, homeStyles)
	})
	t.Run("Settings, a frame after its sheet failed, then opened again", func(t *testing.T) {
		runRealPage(t, statusFakeSocketJS, viewsSettingsFailedJS, homeStyles)
	})
	t.Run("Experiences, a frame while its sheet is held", func(t *testing.T) {
		runRealPage(t, statusFakeSocketJS, viewsRedrawHeldJS, homeStyles)
	})
	t.Run("Experiences, a frame after its sheet failed, then opened again", func(t *testing.T) {
		runRealPage(t, statusFakeSocketJS, viewsRedrawFailedJS, homeStyles)
	})
	t.Run("About after Settings, a Backups frame while its sheet is held", func(t *testing.T) {
		runRealPage(t, statusFakeSocketJS, viewsRedrawBackupsJS, homeStyles)
	})
	t.Run("Technical, a frame and an address while its sheet is held", func(t *testing.T) {
		runRealPage(t, statusFakeSocketJS, viewsTechnicalHeldJS, homeStyles)
	})
	t.Run("Status, a frame while its sheet is held", func(t *testing.T) {
		runRealPage(t, statusFakeSocketJS, viewsStatusHeldJS, homeStyles)
	})
	t.Run("Projects, a frame while its sheet is held", func(t *testing.T) {
		runRealPage(t, statusFakeSocketJS, viewsProjectsHeldJS, homeStyles)
	})
	t.Run("Projects, a frame after its sheet failed, then opened again", func(t *testing.T) {
		runRealPage(t, statusFakeSocketJS, viewsProjectsFailedJS, homeStyles)
	})
	t.Run("Plugins, a configuration while its sheet is held", func(t *testing.T) {
		runRealPage(t, statusFakeSocketJS, viewsPluginsHeldJS, homeStyles)
	})
	t.Run("Plugins, a configuration after its sheet failed, then opened again", func(t *testing.T) {
		runRealPage(t, statusFakeSocketJS, viewsPluginsFailedJS, homeStyles)
	})
}

func TestEveryRedrawALazyViewInstallsWaitsForItsSheets(t *testing.T) {
	views, err := staticFS.ReadFile("static/views.js")
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, file := range []string{"views/identity.js", "views/memory.js", "views/identity/who.js", "views/identity/between.js", "views/identity/experiences.js", "views/identity/beliefs.js", "views/identity/beliefs-show.js", "views/identity/trail.js", "views/settings/status.js", "views/settings/technical/technical.js", "views/projects.js", "views/delivered.js", "views/plugins.js", "views/plugins/card.js", "views/plugins/catalog.js", "views/plugins/stored.js", "views/plugins/accounts.js"} {
		src, err := staticFS.ReadFile("static/" + file)
		if err != nil {
			t.Fatal(err)
		}

		for _, m := range regexp.MustCompile(`(?m)^S\.(render\w+) = |^S\.(\w+) = .*\brender\w*\(`).FindAllSubmatch(src, -1) {
			if len(m[1]) == 0 {
				m[1] = m[2]
			}
			found++
			if !bytes.Contains(views, []byte("'"+string(m[1])+"'")) {
				t.Errorf("%s installs S.%s, which no bundle in views.js holds until its sheets are in", file, m[1])
			}
		}
	}
	if found == 0 {
		t.Fatal("rig: no redraw found")
	}
}

func TestAViewsSheetIsReadyOnlyOnceItHasLoaded(t *testing.T) {
	t.Run("shared with a view still loading it", func(t *testing.T) {
		runRealPage(t, statusFakeSocketJS, viewsSheetSharedJS, homeStyles)
	})
	t.Run("that did not load, then opened again", func(t *testing.T) {
		runRealPage(t, statusFakeSocketJS, viewsSheetFailedJS, homeStyles)
	})
}

const partFailureRetryViewsJS = viewsNeededHeadJS + `let asked = 0;
new MutationObserver(ms => { for (const m of ms) for (const n of m.addedNodes) {
  if (n.tagName === 'LINK' && n.getAttribute('href') === './views/identity/who.css' && !asked++) n.dispatchEvent(new Event('error'));
} }).observe(document.head, { childList: true });
async function run() {
  await until(() => sockets.length > 0);
  sockets[0].open();
  sockets[0].say({ type: 'status', stats: stats('Mira') });
  sockets[0].say({ type: 'identity', identity: IDENTITY });
  await until(() => S.connected && S.identityExists && S.view === 'chat', 4000);

  location.hash = '#/identity';
  await until(() => document.getElementById('part-failure'), 6000).catch(() => {});
  const bar = document.getElementById('part-failure');
  check(bar && bar.textContent.includes('Identity did not open.'), 'failed About did not show #part-failure: ' + (bar && bar.textContent));

  // Opening an unrelated healthy view must not clear About's alert.
  location.hash = '#/settings/status';
  await until(() => {
    const el = document.getElementById('view-status');
    return S.view === 'status' && el && el.classList.contains('on') && !el.inert && el.getAttribute('aria-hidden') === 'false' && document.getElementById('status-heading');
  }, 6000).catch(() => {});
  const statusView = document.getElementById('view-status');
  check(S.view === 'status' && statusView && statusView.classList.contains('on') && !statusView.inert && statusView.getAttribute('aria-hidden') === 'false' && document.getElementById('status-heading'), 'unrelated Status did not finish drawing as active view');
  const barStill = document.getElementById('part-failure');
  check(barStill && barStill.textContent.includes('Identity did not open.'), 'opening unrelated Status cleared or changed About\'s #part-failure: ' + (barStill && barStill.textContent));

  // Reopening About retries the failed bundle, draws styled, and clears #part-failure.
  location.hash = '#/identity';
  await until(() => document.querySelector('.who__part') && !document.getElementById('part-failure'), 6000).catch(() => {});
  check(asked === 2, 'About sheet was not retried: asked=' + asked);
  check(document.querySelector('.who__part'), 'About did not draw on retry');
  check(!document.getElementById('part-failure'), 'stale #part-failure remained after About opened on retry');
  report(problems.length ? 'FAIL: ' + problems.join('\n  - ') : 'OK');
}
run().catch(e => report('FAIL: the run stopped: ' + ((e && e.message) || e) + (problems.length ? '\n  - ' + problems.join('\n  - ') : '')));
`

const partFailureLaterPanelReportedJS = viewsNeededHeadJS + `let whoAsked = 0, menuAsked = 0, failMenu = true;
new MutationObserver(ms => { for (const m of ms) for (const n of m.addedNodes) {
  if (n.tagName === 'LINK' && n.getAttribute('href') === './views/identity/who.css' && !whoAsked++) n.dispatchEvent(new Event('error'));
  if (n.tagName === 'LINK' && n.getAttribute('href') === './shell/menu.css') { menuAsked++; if (failMenu) n.dispatchEvent(new Event('error')); }
} }).observe(document.head, { childList: true });
async function run() {
  await until(() => sockets.length > 0);
  sockets[0].open();
  sockets[0].say({ type: 'status', stats: stats('Mira') });
  sockets[0].say({ type: 'identity', identity: IDENTITY });
  await until(() => S.connected && S.identityExists && S.view === 'chat', 4000);

  // First panel (Identity) fails; leave its #part-failure notice shown.
  location.hash = '#/identity';
  await until(() => document.getElementById('part-failure')?.textContent.includes('Identity did not open.'), 6000).catch(() => {});
  check(document.getElementById('part-failure')?.textContent.includes('Identity did not open.'), 'first failure (Identity) not shown');

  // Without dismissing Identity's alert, fail a second panel (Search): it must be reported.
  document.dispatchEvent(new KeyboardEvent('keydown', { key: 'k', ctrlKey: true, bubbles: true }));
  await until(() => document.getElementById('part-failure')?.textContent.includes('Search did not open.'), 6000).catch(() => {});
  const second = document.getElementById('part-failure');
  check(second && second.textContent.includes('Search did not open.'), 'later failure (Search) was suppressed while earlier notice stayed shown: ' + (second && second.textContent));

  // Retrying Search opens Search and clears its notice.
  failMenu = false;
  const beforeRetry = menuAsked;
  document.dispatchEvent(new KeyboardEvent('keydown', { key: 'k', ctrlKey: true, bubbles: true }));
  await until(() => document.querySelector('dialog.c-menu[open]') && !document.getElementById('part-failure'), 6000).catch(() => {});
  check(menuAsked === beforeRetry + 1, 'Search sheet was not retried: before=' + beforeRetry + ' after=' + menuAsked);
  check(document.querySelector('dialog.c-menu[open]'), 'Search dialog did not open on retry');
  check(!document.getElementById('part-failure'), 'stale #part-failure remained after Search opened on retry');
  report(problems.length ? 'FAIL: ' + problems.join('\n  - ') : 'OK');
}
run().catch(e => report('FAIL: the run stopped: ' + ((e && e.message) || e) + (problems.length ? '\n  - ' + problems.join('\n  - ') : '')));
`

const partFailureRetrySearchDriverJS = shellDriver + `
import { S } from '/state.js';
const sockets = window.__sockets;
const problems = [];
const check = (ok, what) => { if (!ok) problems.push(what); };
let asked = 0, failMenu = true;
new MutationObserver(ms => { for (const m of ms) for (const n of m.addedNodes) {
  if (n.tagName === 'LINK' && n.getAttribute('href') === './shell/menu.css') { asked++; if (failMenu) n.dispatchEvent(new Event('error')); }
} }).observe(document.head, { childList: true });
(async () => {
  await until(() => sockets && sockets.length > 0, 6000);
  sockets[0].open();
  sockets[0].say({ type: 'status', stats: { born: true, name: 'Mira', version: 'test', build: 'test', ledger_seq: 9, lifetime_ticks: 1, belief_count: 0, intention_count: 0, experience_count: 0, reflection_count: 0 } });
  sockets[0].say({ type: 'identity', identity: { beliefs: [], intentions: [], experiences: [], retired: [] } });
  await until(() => S.connected && S.identityExists && S.view === 'chat', 4000);

  document.dispatchEvent(new KeyboardEvent('keydown', { key: 'k', ctrlKey: true, bubbles: true }));
  await until(() => document.getElementById('part-failure'), 6000);
  const bar = document.getElementById('part-failure');
  check(bar && bar.textContent.includes('Search did not open.'), 'failed Search did not show #part-failure: ' + (bar && bar.textContent));

  failMenu = false;
  const beforeRetry = asked;
  document.dispatchEvent(new KeyboardEvent('keydown', { key: 'k', ctrlKey: true, bubbles: true }));
  await until(() => document.querySelector('dialog.c-menu[open]') && !document.getElementById('part-failure'), 6000);
  check(asked === beforeRetry + 1, 'Search sheet was not retried: before=' + beforeRetry + ' after=' + asked);
  check(document.querySelector('dialog.c-menu[open]'), 'Search dialog did not open on retry');
  check(!document.getElementById('part-failure'), 'stale #part-failure remained after Search opened on retry');
  report(problems.length ? 'FAIL: ' + problems.join('\n  - ') : 'OK');
})().catch(e => fail((e && e.message) || String(e)));
`

const partFailureRetrySearchModuleDriverJS = shellDriver + `
import { S } from '/state.js';
const sockets = window.__sockets;
const problems = [];
const check = (ok, what) => { if (!ok) problems.push(what); };
(async () => {
  await until(() => sockets && sockets.length > 0, 6000);
  sockets[0].open();
  sockets[0].say({ type: 'status', stats: { born: true, name: 'Mira', version: 'test', build: 'test', ledger_seq: 9, lifetime_ticks: 1, belief_count: 0, intention_count: 0, experience_count: 0, reflection_count: 0 } });
  sockets[0].say({ type: 'identity', identity: { beliefs: [], intentions: [], experiences: [], retired: [] } });
  await until(() => S.connected && S.identityExists && S.view === 'chat', 4000);

  document.dispatchEvent(new KeyboardEvent('keydown', { key: 'k', ctrlKey: true, bubbles: true }));
  await until(() => document.getElementById('part-failure'), 6000);
  const bar = document.getElementById('part-failure');
  check(bar && bar.textContent.includes('Search did not open.'), 'failed Search module did not show #part-failure: ' + (bar && bar.textContent));

  await fetch('/__allow_menu_js', { method: 'POST' });
  document.dispatchEvent(new KeyboardEvent('keydown', { key: 'k', ctrlKey: true, bubbles: true }));
  await until(() => document.querySelector('dialog.c-menu[open]') && !document.getElementById('part-failure'), 6000);
  check(document.querySelector('dialog.c-menu[open]'), 'Search dialog did not open on retry');
  check(!document.getElementById('part-failure'), 'stale #part-failure remained after Search opened on retry');
  report(problems.length ? 'FAIL: ' + problems.join('\n  - ') : 'OK');
})().catch(e => fail((e && e.message) || String(e)));
`

const partFailureRetryTechnicalJS = viewsRedrawHeadJS + `let peopleAsked = 0;
new MutationObserver(ms => { for (const m of ms) for (const n of m.addedNodes) {
  if (n.tagName === 'LINK' && n.getAttribute('href') === './views/settings/people.css' && !peopleAsked++) n.dispatchEvent(new Event('error'));
} }).observe(document.head, { childList: true });
async function run() {
  await start();
  sockets[0].say({ type: 'config', config: { witness: { url: 'https://witness.test', interval_events: 100 }, logs: { dir: 'log' }, restart_required: [], agency: {}, llm: {}, speech: { stt: {}, tts: {}, services: [] }, prompt: {}, plugins: {}, identity: {}, public_name: {}, contacts: [], channels: [], dashboard: { host: '127.0.0.1', port: 1, tls: false } } });
  location.hash = '#/settings/technical/storage';
  await until(() => document.getElementById('part-failure'), 6000).catch(() => {});
  const bar = document.getElementById('part-failure');
  check(bar && bar.textContent.includes('Technical did not open.'), 'failed Technical form did not show #part-failure: ' + (bar && bar.textContent));

  location.hash = '#/chat';
  await until(() => S.view === 'chat', 4000);
  location.hash = '#/settings/technical/storage';
  await until(() => document.querySelector('.technical__pane[data-panel="storage"] #cfg-db-format') && !document.getElementById('part-failure'), 6000).catch(() => {});
  check(peopleAsked === 2, 'Technical dependency sheet was not retried: asked=' + peopleAsked);
  check(document.querySelector('.technical__pane[data-panel="storage"] #cfg-db-format'), 'Technical storage form (#cfg-db-format) did not draw on retry');
  check(!document.getElementById('part-failure'), 'stale #part-failure remained after Technical form opened on retry');
  finish();
}
run().catch(failed);
`

const partFailureRetryBeliefsDriverJS = shellDriver + `
import { S } from '/state.js';
const sockets = window.__sockets;
const problems = [];
const check = (ok, what) => { if (!ok) problems.push(what); };
(async () => {
  await until(() => sockets && sockets.length > 0, 6000);
  sockets[0].open();
  sockets[0].say({ type: 'status', stats: { born: true, name: 'Mira', version: 'test', build: 'test', ledger_seq: 9, lifetime_ticks: 1, belief_count: 1, intention_count: 0, experience_count: 0, reflection_count: 0 } });
  sockets[0].say({ type: 'identity', identity: { beliefs: [{ id: 'b1', statement: 'Keep promises.', confidence: 0.9, changed_at: '2026-11-01T00:00:00Z' }], intentions: [], experiences: [], retired: [{ id: 'r1', statement: 'Old habit.', retired_at: '2026-10-01T00:00:00Z' }] } });
  await until(() => S.connected && S.identityExists && S.view === 'chat', 4000);

  location.hash = '#/identity/beliefs';
  await until(() => document.getElementById('part-failure'), 6000);
  const bar = document.getElementById('part-failure');
  check(bar && bar.textContent.includes('Beliefs did not open.'), 'failed beliefs-show did not show #part-failure: ' + (bar && bar.textContent));

  S.renderBeliefs?.();
  await until(() => document.querySelector('#beliefs-view .c-chip') && !document.getElementById('part-failure'), 6000);
  check(document.querySelector('#beliefs-view .c-chip'), 'beliefs-show chips did not draw on retry');
  check(!document.getElementById('part-failure'), 'stale #part-failure remained after Beliefs opened on retry');
  report(problems.length ? 'FAIL: ' + problems.join('\n  - ') : 'OK');
})().catch(e => fail((e && e.message) || String(e)));
`

const partFailurePreChangeUtilOverlayDriverJS = `
const report = text => fetch('/__result', { method: 'POST', body: text, keepalive: true });
const fail = m => report('FAIL: ' + m);
const until = async (cond, what, ms = 6000) => {
  const end = Date.now() + ms;
  while (!cond()) {
    if (Date.now() > end) throw new Error('timed out waiting for ' + what);
    await new Promise(r => setTimeout(r, 25));
  }
};
(async () => {
  const { ready } = await import('./recovery.js');
  await ready;
  if (document.getElementById('boot-failure')) return fail('pre-change approved util.js overlay broke boot: ' + document.getElementById('boot-failure').textContent);
  const u = await import('./util.js');
  if (u.__preChangeOverlayMarker !== 'approved-pre-change-util') return fail('approved pre-change util.js overlay was not served');
  if ('reportPartFailure' in u || 'clearPartFailure' in u) return fail('pre-change util.js fixture must not carry part-failure exports');
  const { S } = await import('./state.js');
  await until(() => window.__sockets && window.__sockets.length > 0, 'fake socket');
  window.__sockets[0].open();
  window.__sockets[0].say({ type: 'status', stats: { born: true, name: 'Mira', version: 'test', build: 'test', ledger_seq: 9, lifetime_ticks: 1, belief_count: 0, intention_count: 0, experience_count: 0, reflection_count: 0 } });
  window.__sockets[0].say({ type: 'identity', identity: { beliefs: [], intentions: [], experiences: [], retired: [] } });
  await until(() => S.connected && S.identityExists && S.view === 'chat', 'chat view');
  location.hash = '#/settings/status';
  await until(() => document.getElementById('status-heading'), 'Status view');
  if (document.getElementById('part-failure')) return fail('unexpected #part-failure opening Status under pre-change util.js');
  // Also prove a failing part shows #part-failure and clears on retry while the pre-change util.js overlay stays active.
  let asked = 0;
  new MutationObserver(ms => { for (const m of ms) for (const n of m.addedNodes) {
    if (n.tagName === 'LINK' && n.getAttribute('href') === './views/identity/who.css' && !asked++) n.dispatchEvent(new Event('error'));
  } }).observe(document.head, { childList: true });
  location.hash = '#/identity';
  await until(() => S.view === 'identity' && document.getElementById('part-failure')?.textContent.includes('Identity did not open.'), 'Identity failure under pre-change util.js');
  location.hash = '#/settings/status';
  await until(() => S.view === 'status' && document.getElementById('status-heading'), 'Status revisit');
  location.hash = '#/identity';
  await until(() => S.view === 'identity' && document.querySelector('.who__part'), 'Identity retry open under pre-change util.js');
  await until(() => !document.getElementById('part-failure'), 'Identity retry clear under pre-change util.js');
  if (asked !== 2) return fail('Identity sheet was not retried: asked=' + asked);
  report('OK');
})().catch(e => fail((e && e.message) || String(e)));
`

const partFailurePreChangeRecoveryOverlayDriverJS = `
const report = text => fetch('/__result', { method: 'POST', body: text, keepalive: true });
const fail = m => report('FAIL: ' + m);
const until = async (cond, what, ms = 6000) => {
  const end = Date.now() + ms;
  while (!cond()) {
    if (Date.now() > end) throw new Error('timed out waiting for ' + what);
    await new Promise(r => setTimeout(r, 25));
  }
};
(async () => {
  const r = await import('./recovery.js');
  await r.ready;
  if (document.getElementById('boot-failure')) return fail('pre-change approved recovery.js overlay broke boot: ' + document.getElementById('boot-failure').textContent);
  if (r.__preChangeRecoveryMarker !== 'approved-pre-change-recovery') return fail('approved pre-change recovery.js overlay was not served');
  if ('partOpened' in r) return fail('pre-change recovery.js fixture must not export partOpened');
  const { S } = await import('./state.js');
  let whoAsked = 0, menuAsked = 0, failMenu = true;
  new MutationObserver(ms => { for (const m of ms) for (const n of m.addedNodes) {
    if (n.tagName === 'LINK' && n.getAttribute('href') === './views/identity/who.css' && !whoAsked++) n.dispatchEvent(new Event('error'));
    if (n.tagName === 'LINK' && n.getAttribute('href') === './shell/menu.css') { menuAsked++; if (failMenu) n.dispatchEvent(new Event('error')); }
  } }).observe(document.head, { childList: true });
  await until(() => window.__sockets && window.__sockets.length > 0, 'fake socket');
  window.__sockets[0].open();
  window.__sockets[0].say({ type: 'status', stats: { born: true, name: 'Mira', version: 'test', build: 'test', ledger_seq: 9, lifetime_ticks: 1, belief_count: 0, intention_count: 0, experience_count: 0, reflection_count: 0 } });
  window.__sockets[0].say({ type: 'identity', identity: { beliefs: [], intentions: [], experiences: [], retired: [] } });
  await until(() => S.connected && S.identityExists && S.view === 'chat', 'chat view');
  // 1. Identity fails -> notice appears.
  location.hash = '#/identity';
  await until(() => document.getElementById('part-failure')?.textContent.includes('Identity did not open.'), 'Identity failure under pre-change recovery.js');
  // 2. Without dismissing, Search fails -> later failure must still be reported under pre-change recovery.js.
  document.dispatchEvent(new KeyboardEvent('keydown', { key: 'k', ctrlKey: true, bubbles: true }));
  await until(() => document.getElementById('part-failure')?.textContent.includes('Search did not open.'), 'Search failure replacing Identity under pre-change recovery.js');
  // 3. Retrying Search opens Search and clears #part-failure even without recovery.js partOpened.
  failMenu = false;
  const beforeRetry = menuAsked;
  document.dispatchEvent(new KeyboardEvent('keydown', { key: 'k', ctrlKey: true, bubbles: true }));
  await until(() => document.querySelector('dialog.c-menu[open]') && !document.getElementById('part-failure'), 'Search retry clear under pre-change recovery.js');
  if (menuAsked !== beforeRetry + 1) return fail('Search sheet was not retried: before=' + beforeRetry + ' after=' + menuAsked);
  report('OK');
})().catch(e => fail((e && e.message) || String(e)));
`

func TestAPartFailureNoticeClearsWhenTheFailedPartOpensOnRetry(t *testing.T) {
	t.Run("views bundle retry and unrelated view isolation", func(t *testing.T) {
		runRealPage(t, statusFakeSocketJS, partFailureRetryViewsJS, homeStyles)
	})
	t.Run("later failure of another panel is reported while earlier notice shown", func(t *testing.T) {
		runRealPage(t, statusFakeSocketJS, partFailureLaterPanelReportedJS, homeStyles)
	})
	t.Run("search retry clears notice", func(t *testing.T) {
		runDashboardInEachEngine(t, func(t *testing.T) *Server {
			s := New("127.0.0.1", 0, &WSHandler{})
			var menuJSAsked atomic.Int32
			inner := s.server.Handler
			s.server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/__socket.js":
					w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
					_, _ = io.WriteString(w, statusFakeSocketJS)
					return
				case "/":
					rec := httptest.NewRecorder()
					r.Header.Del("Accept-Encoding")
					inner.ServeHTTP(rec, r)
					for k, v := range rec.Header() {
						if k != "Content-Length" && k != "Etag" {
							w.Header()[k] = v
						}
					}
					w.WriteHeader(rec.Code)
					body := strings.Replace(rec.Body.String(), `<script src="./theme-boot.js"></script>`, `<script src="/__socket.js"></script><script src="./theme-boot.js"></script>`, 1)
					_, _ = io.WriteString(w, body)
					return
				case "/shell/menu.js":
					menuJSAsked.Add(1)
				}
				inner.ServeHTTP(w, r)
			})
			t.Cleanup(func() {
				if !t.Failed() && menuJSAsked.Load() != 1 {
					t.Errorf("CSS-only failure re-fetched menu.js: asked=%d, want 1", menuJSAsked.Load())
				}
			})
			return s
		}, "/", partFailureRetrySearchDriverJS)
	})
	t.Run("search module retry clears notice", func(t *testing.T) {
		runDashboardInEachEngine(t, func(t *testing.T) *Server {
			s := New("127.0.0.1", 0, &WSHandler{})
			var menuJSAsked, failedBeforeAllow atomic.Int32
			var allowMenuJS atomic.Bool
			inner := s.server.Handler
			s.server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/__socket.js":
					w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
					_, _ = io.WriteString(w, statusFakeSocketJS)
					return
				case "/__allow_menu_js":
					failedBeforeAllow.Store(menuJSAsked.Load())
					allowMenuJS.Store(true)
					w.WriteHeader(http.StatusNoContent)
					return
				case "/":
					rec := httptest.NewRecorder()
					r.Header.Del("Accept-Encoding")
					inner.ServeHTTP(rec, r)
					for k, v := range rec.Header() {
						if k != "Content-Length" && k != "Etag" {
							w.Header()[k] = v
						}
					}
					w.WriteHeader(rec.Code)
					body := strings.Replace(rec.Body.String(), `<script src="./theme-boot.js"></script>`, `<script src="/__socket.js"></script><script src="./theme-boot.js"></script>`, 1)
					_, _ = io.WriteString(w, body)
					return
				case "/shell/menu.js":
					menuJSAsked.Add(1)
					if !allowMenuJS.Load() {
						http.Error(w, "temporary failure", http.StatusServiceUnavailable)
						return
					}
				}
				inner.ServeHTTP(w, r)
			})
			t.Cleanup(func() {
				if !t.Failed() {
					got, prev := menuJSAsked.Load(), failedBeforeAllow.Load()
					if prev < 1 || got <= prev {
						t.Errorf("menu.js was not re-fetched after module failure: failed=%d total=%d", prev, got)
					}
				}
			})
			return s
		}, "/", partFailureRetrySearchModuleDriverJS)
	})
	t.Run("technical lazy form retry clears notice", func(t *testing.T) {
		runRealPage(t, statusFakeSocketJS, partFailureRetryTechnicalJS, homeStyles)
	})
	t.Run("beliefs retry clears notice", func(t *testing.T) {
		runDashboardInEachEngine(t, func(t *testing.T) *Server {
			s := New("127.0.0.1", 0, &WSHandler{})
			var asked atomic.Int32
			inner := s.server.Handler
			s.server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/__socket.js":
					w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
					_, _ = io.WriteString(w, statusFakeSocketJS)
					return
				case "/":
					rec := httptest.NewRecorder()
					r.Header.Del("Accept-Encoding")
					inner.ServeHTTP(rec, r)
					for k, v := range rec.Header() {
						if k != "Content-Length" && k != "Etag" {
							w.Header()[k] = v
						}
					}
					w.WriteHeader(rec.Code)
					body := strings.Replace(rec.Body.String(), `<script src="./theme-boot.js"></script>`, `<script src="/__socket.js"></script><script src="./theme-boot.js"></script>`, 1)
					_, _ = io.WriteString(w, body)
					return
				case "/views/identity/beliefs-show.js":
					if asked.Add(1) == 1 {
						http.Error(w, "temporary failure", http.StatusServiceUnavailable)
						return
					}
				}
				inner.ServeHTTP(w, r)
			})
			t.Cleanup(func() {
				if !t.Failed() && asked.Load() < 2 {
					t.Errorf("beliefs-show.js was not re-fetched on retry: asked=%d", asked.Load())
				}
			})
			return s
		}, "/", partFailureRetryBeliefsDriverJS)
	})
	t.Run("pre-change approved util.js overlay loads and opens views", func(t *testing.T) {
		shippedUtil, err := staticFS.ReadFile("static/util.js")
		if err != nil {
			t.Fatal(err)
		}

		preChangeUtil := string(shippedUtil) + "\nexport const __preChangeOverlayMarker = 'approved-pre-change-util';\n"
		if strings.Contains(preChangeUtil, "reportPartFailure") || strings.Contains(preChangeUtil, "clearPartFailure") {
			t.Fatal("shipped util.js must not add part-failure exports; approved pre-change util.js overlays would break boot")
		}
		runDashboardInEachEngine(t, func(t *testing.T) *Server {
			dir := filepath.Join(t.TempDir(), "ui")
			writeOverlay(t, dir, "util.js", preChangeUtil)
			writeOverlay(t, dir, "custom.js", partFailurePreChangeUtilOverlayDriverJS)
			s := New("127.0.0.1", 0, &WSHandler{})
			s.SetUIOverlay(dir)
			approveOverlay(t, s, dir, "util.js", "custom.js")
			var servedUtil atomic.Int32
			inner := s.server.Handler
			s.server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/__socket.js":
					w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
					_, _ = io.WriteString(w, statusFakeSocketJS)
					return
				case "/":
					rec := httptest.NewRecorder()
					r.Header.Del("Accept-Encoding")
					inner.ServeHTTP(rec, r)
					for k, v := range rec.Header() {
						if k != "Content-Length" && k != "Etag" {
							w.Header()[k] = v
						}
					}
					w.WriteHeader(rec.Code)
					body := strings.Replace(rec.Body.String(), `<script src="./theme-boot.js"></script>`, `<script src="/__socket.js"></script><script src="./theme-boot.js"></script>`, 1)
					_, _ = io.WriteString(w, body)
					return
				case "/util.js":
					rec := httptest.NewRecorder()
					r.Header.Del("Accept-Encoding")
					inner.ServeHTTP(rec, r)
					if rec.Code == http.StatusOK && strings.Contains(rec.Body.String(), "approved-pre-change-util") {
						servedUtil.Add(1)
					}
					for k, v := range rec.Header() {
						if k != "Content-Length" {
							w.Header()[k] = v
						}
					}
					w.WriteHeader(rec.Code)
					_, _ = w.Write(rec.Body.Bytes())
					return
				}
				inner.ServeHTTP(w, r)
			})
			t.Cleanup(func() {
				if !t.Failed() && servedUtil.Load() < 1 {
					t.Errorf("approved pre-change util.js overlay was never served")
				}
			})
			return s
		}, "/", "")
	})
	t.Run("pre-change approved recovery.js overlay clears on retry and reports later failures", func(t *testing.T) {
		shippedRecovery, err := staticFS.ReadFile("static/recovery.js")
		if err != nil {
			t.Fatal(err)
		}

		preChangeRecovery := string(shippedRecovery)
		if idx := strings.Index(preChangeRecovery, "export function partOpened("); idx >= 0 {
			if end := strings.Index(preChangeRecovery[idx:], "export function startFailed("); end >= 0 {
				preChangeRecovery = preChangeRecovery[:idx] + preChangeRecovery[idx+end:]
			}
		}
		preChangeRecovery = regexp.MustCompile(`(?s)export function partFailed\([^)]*\)\s*\{.*?const why =`).ReplaceAllString(
			preChangeRecovery,
			"export function partFailed(title, err) {\n  if (document.getElementById('part-failure')) return;\n  const why =",
		)
		preChangeRecovery = regexp.MustCompile(`(?m)^\s*if \(part\) \{\n\s*const box = document\.getElementById\('part-failure'\);\n\s*if \(box\) box\.dataset\.part = part;\n\s*\}\n`).ReplaceAllString(preChangeRecovery, "")
		preChangeRecovery += "\nexport const __preChangeRecoveryMarker = 'approved-pre-change-recovery';\n"
		if strings.Contains(preChangeRecovery, "partOpened") {
			t.Fatal("pre-change recovery.js fixture must not contain partOpened")
		}
		runDashboardInEachEngine(t, func(t *testing.T) *Server {
			dir := filepath.Join(t.TempDir(), "ui")
			writeOverlay(t, dir, "recovery.js", preChangeRecovery)
			writeOverlay(t, dir, "custom.js", partFailurePreChangeRecoveryOverlayDriverJS)
			s := New("127.0.0.1", 0, &WSHandler{})
			s.SetUIOverlay(dir)
			approveOverlay(t, s, dir, "recovery.js", "custom.js")
			var servedRecovery atomic.Int32
			inner := s.server.Handler
			s.server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/__socket.js":
					w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
					_, _ = io.WriteString(w, statusFakeSocketJS)
					return
				case "/":
					rec := httptest.NewRecorder()
					r.Header.Del("Accept-Encoding")
					inner.ServeHTTP(rec, r)
					for k, v := range rec.Header() {
						if k != "Content-Length" && k != "Etag" {
							w.Header()[k] = v
						}
					}
					w.WriteHeader(rec.Code)
					body := strings.Replace(rec.Body.String(), `<script src="./theme-boot.js"></script>`, `<script src="/__socket.js"></script><script src="./theme-boot.js"></script>`, 1)
					_, _ = io.WriteString(w, body)
					return
				case "/recovery.js":
					rec := httptest.NewRecorder()
					r.Header.Del("Accept-Encoding")
					inner.ServeHTTP(rec, r)
					if rec.Code == http.StatusOK && strings.Contains(rec.Body.String(), "approved-pre-change-recovery") {
						servedRecovery.Add(1)
					}
					for k, v := range rec.Header() {
						if k != "Content-Length" {
							w.Header()[k] = v
						}
					}
					w.WriteHeader(rec.Code)
					_, _ = w.Write(rec.Body.Bytes())
					return
				}
				inner.ServeHTTP(w, r)
			})
			t.Cleanup(func() {
				if !t.Failed() && servedRecovery.Load() < 1 {
					t.Errorf("approved pre-change recovery.js overlay was never served")
				}
			})
			return s
		}, "/", "")
	})
}
