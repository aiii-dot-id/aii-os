package dashboard

import (
	"strings"
	"testing"
)

const projectFilesOpenPage = `<!doctype html>
<div id="proj-space"></div>
<div class="dock-wrap"><div class="dock-tools"><input type="search" id="dock-filter"></div><div class="dock" id="dock"></div></div>
<span id="pill-proj"></span>
<div id="crumb"></div><div id="toast"></div><div id="firstboot"></div><div id="composer-wrap"></div>
<script type="module">
import { assert, run, until } from './__harness.js';
import { S } from './state.js';
import { renderProjects } from './views/projects.js';

run(async () => {
  S.view = 'projects';
  S.projects = [
    { id: 'proj-x', name: 'Proj X', state: 'open', dir: '/tmp/proj-x',
      description: 'a workroom', focus: 'shipping' }
  ];
  S.activeProject = S.projects[0];
  S.viewedProject = 'proj-x';
  S.projTab = 'files';
  S.identityExists = true;
  S.dockFilter = '';
  S.workspace = {
    project: S.projects[0],
    files: [
      { name: 'notes.md', dir: false, size: 2048 },
      { name: 'shot.png', dir: false, size: 40960 },
      { name: 'data', dir: true, size: 0 }
    ],
    work: []
  };
  S.workspaceFor = 'proj-x';
  renderProjects();

  const rows = document.querySelectorAll('#proj-space .fl-file');
  assert(rows.length === 2, 'clickable file rows not rendered (got ' + rows.length + ')');
  const row = rows[0];
  assert(row.dataset.name === 'notes.md', 'row carries no file name');
  assert(typeof row.onclick === 'function', 'file row has no click handler');

  const syncThen = (v) => ({
    then: (cb) => {
      if (!cb) return syncThen(v);
      const out = cb(v);
      return (out && typeof out.then === 'function') ? out : syncThen(out);
    },
    catch: () => syncThen(v)
  });
  let asked = [];
  const realFetch = window.fetch;
  window.fetch = function (url, init) {
    const u = String(url);
    if (u.indexOf('/__result') === 0 || u.indexOf('/__harness.js') === 0) {
      return realFetch(url, init);
    }
    asked.push(u);
    const png = u.endsWith('.png');
    return syncThen({
      ok: true,
      headers: { get: () => png ? 'image/png' : 'text/plain; charset=utf-8' },
      text: () => syncThen('hello-body')
    });
  };
  row.onclick();
  const viewer = document.getElementById('file-viewer');
  assert(viewer, 'viewer overlay not in the document after click');
  assert(document.getElementById('fv-title').textContent === 'notes.md', 'viewer title wrong');
  assert(asked.length === 1 && asked[0] === '/p/proj-x/notes.md',
    'fetch URL wrong or unencoded: ' + asked.join(','));
  assert(document.getElementById('fv-body').textContent === 'hello-body',
    'viewer body missing fetched text');

  // IMAGE BRANCH — image types render an img, never innerHTML'd text,
  // drawn once the address that carries its ticket is in hand.
  const rows2 = document.querySelectorAll('#proj-space .fl-file');
  rows2[1].onclick();
  await until(() => document.querySelector('#file-viewer img'));
  assert(document.querySelector('#file-viewer img'), 'image type must render an img element');
  assert(asked.includes('/auth/ticket'), 'the picture was drawn without asking for its ticket: ' + asked.join(','));

  document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }));
  assert(!document.getElementById('file-viewer'), 'Escape did not close the viewer');
});
</script>
`

func TestProjectFilesClickToOpen(t *testing.T) {
	runPageInEngines(t, projectFilesOpenPage, overrideModuleStubs(
		"/ws.js", []byte(wsRecordingStub),
		"/state.js", []byte("export const S = { view:'projects', projects:[], activeProject:null, viewedProject:null, dockFilter:'', identityExists:true, stats:{}, workspace:null, workspaceFor:'', projTab:'overview', focusDraft:null };"),
		"/util.js", utilStub("export const $ = id => document.getElementById(id); export const esc = value => String(value ?? ''); export const hueOf = id => 200;"),
	))

	cssBytes, err := staticFS.ReadFile("static/layout.css")
	if err != nil {
		t.Fatal("layout.css missing from staticFS:", err)
	}
	if !strings.Contains(string(cssBytes), ".ws-table.fl-open .fl-file { cursor:pointer") {
		t.Fatal("layout.css lost the .fl-file cursor:pointer affordance rule")
	}
}

const projectFilesViewerRacePage = `<!doctype html>
<div id="crumb"></div><div id="toast"></div><div id="firstboot"></div><div id="composer-wrap"></div>
<script type="module">
import { report, assert } from '/__harness.js';
import { aiiOpenFile } from '/views/projects.js';

const pending = {};
window.fetch = url => new Promise(resolve => { pending[String(url)] = resolve; });
aiiOpenFile('p', 'old.md');
aiiOpenFile('p', 'new.md');

pending['/p/p/new.md']({ ok:true, headers:{get:()=> 'text/plain'}, text:()=>Promise.resolve('NEW') });
setTimeout(() => {
  pending['/p/p/old.md']({ ok:true, headers:{get:()=> 'text/plain'}, text:()=>Promise.resolve('OLD') });
  setTimeout(() => {
    try {
      assert(document.getElementById('fv-title').textContent === 'new.md', 'new viewer was replaced');
      assert(document.getElementById('fv-body').textContent === 'NEW', 'late old fetch overwrote the new viewer');
      report('OK');
    } catch (e) { report('FAIL: ' + e.message); }
  }, 20);
}, 20);
</script>`

func TestProjectFileLateFetchCannotOverwriteNewViewer(t *testing.T) {
	runPageInEngines(t, projectFilesViewerRacePage, overrideModuleStubs(
		"/util.js", utilStub("export const $ = id => document.getElementById(id); export const esc = value => String(value ?? ''); export const hueOf = id => 200;"),
	))
}

const projectFilesKeyedFocusPage = `<!doctype html>
<div id="proj-space"></div>
<div id="dock"></div>
<div id="crumb"></div><div id="toast"></div><div id="firstboot"></div><div id="composer-wrap"></div>
<span id="pill-proj"></span>
<script type="module">
import { run, assert } from '/__harness.js';
import { S } from '/state.js';
import { renderProjects } from '/views/projects.js';

run(async () => {
  S.projects = [{ id: 'proj-x', name: 'X', state: 'open', active: true, dir: '/p/x', focus: '' }];
  S.activeProject = S.projects[0];
  S.viewedProject = 'proj-x';
  S.workspaceFor = 'proj-x';
  S.workspace = {
    files: [
      { name: 'b.txt', size: 10, dir: false },
      { name: 'c.txt', size: 20, dir: false },
    ],
    work: [],
  };
  renderProjects();

  const bBtn = document.querySelector('#proj-space .fl-file[data-name="b.txt"] .fl-name');
  assert(bBtn, 'missing b.txt button');
  bBtn.focus();
  assert(document.activeElement === bBtn, 'b.txt button did not take focus');

  // Insert an earlier file ahead of focused b.txt and redraw.
  S.workspace = {
    files: [
      { name: 'a.txt', size: 5, dir: false },
      { name: 'b.txt', size: 10, dir: false },
      { name: 'c.txt', size: 20, dir: false },
    ],
    work: [],
  };
  renderProjects();
  assert(document.activeElement === bBtn && bBtn.isConnected, 'inserting a.txt detached or blurred focused b.txt button');
  assert(bBtn.closest('.fl-file')?.dataset.name === 'b.txt', 'focused button row shifted away from b.txt');

  const asked = [];
  const realFetch = window.fetch;
  window.fetch = (url, init) => {
    const u = String(url);
    if (u.startsWith('/__result') || u.startsWith('/__harness.js')) return realFetch(url, init);
    asked.push(u);
    return Promise.resolve({ ok: true, headers: { get: () => 'text/plain' }, text: () => Promise.resolve('body:' + u) });
  };

  // Activating the retained focused button must request b.txt, not a.txt.
  document.activeElement.click();
  assert(document.getElementById('file-viewer'), 'clicking focused b.txt button did not open viewer');
  assert(document.getElementById('fv-title').textContent === 'b.txt', 'viewer opened wrong file: ' + document.getElementById('fv-title').textContent);
  assert(asked.length === 1 && asked[0] === '/p/proj-x/b.txt', 'request target wrong: ' + asked.join(','));

  // Remove b.txt while its viewer is open, redraw, then close the viewer.
  S.workspace = {
    files: [
      { name: 'a.txt', size: 5, dir: false },
      { name: 'c.txt', size: 20, dir: false },
    ],
    work: [],
  };
  renderProjects();
  document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }));
  assert(!document.getElementById('file-viewer'), 'Escape did not close viewer');
  assert(document.activeElement === document.getElementById('fl-refresh'),
    'closing viewer after b.txt removal focused ' + (document.activeElement && (document.activeElement.id || document.activeElement.textContent)));
});
</script>`

func TestProjectFilesKeyedFocusAndViewerCloseFallback(t *testing.T) {
	runPageInEngines(t, projectFilesKeyedFocusPage, overrideModuleStubs(
		"/ws.js", []byte(wsRecordingStub),
		"/state.js", []byte("export const S = { view:'projects', projects:[], activeProject:null, viewedProject:null, dockFilter:'', identityExists:true, stats:{}, workspace:null, workspaceFor:'', projTab:'overview', focusDraft:null };"),
		"/util.js", utilStub("export const $ = id => document.getElementById(id); export const esc = value => String(value ?? ''); export const hueOf = id => 200;"),
	))
}
