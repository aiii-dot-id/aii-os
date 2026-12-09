package dashboard

import "testing"

const focusDraftPage = `<!doctype html>
<div id="proj-space"></div>
<div id="dock"></div>
<span id="pill-proj"></span>
<script type="module">
import { assert, run } from './__harness.js';
import { S } from './state.js';
import { renderProjects } from './views/projects.js';

run(() => {
  S.view = 'projects';
  S.projects = [{ id: 'alpha', name: 'Alpha', state: 'open', active: true, focus: 'the saved focus' }];
  S.activeProject = S.projects[0];
  S.viewedProject = 'alpha';
  S.projTab = 'overview';
  S.identityExists = true;
  renderProjects();

  const ta = document.getElementById('focus-edit');
  assert(ta, 'focus textarea missing');
  assert(ta.value === 'the saved focus', 'textarea did not seed from manifest: ' + ta.value);

  // The operator types. Focus the textarea and change its value, with the
  // input event typing fires (projects.js captures the draft there).
  ta.focus();
  ta.value = 'a focus note typed mid-wor';
  ta.dispatchEvent(new Event('input', { bubbles: true }));
  assert(document.activeElement === ta, 'textarea is not focused — guard reads this');

  // A broadcast re-render — the ws.js projects case calls renderProjects
  // on every payload. The redraw morphs in place and must keep the draft.
  renderProjects();

  const after = document.getElementById('focus-edit');
  assert(after, 'textarea vanished on broadcast re-render');
  assert(after.value === 'a focus note typed mid-wor',
    'BROADCAST ATE THE DRAFT: value is "' + after.value + '" — the render clobbered a live edit');

  // The draft survives a full re-render (e.g. tab switch away and back).
  after.blur();
  S.projTab = 'files';
  renderProjects();
  S.projTab = 'overview';
  renderProjects();
  const restored = document.getElementById('focus-edit');
  assert(restored && restored.value === 'a focus note typed mid-wor',
    'draft did not survive re-render: "' + (restored ? restored.value : 'NO TEXTAREA') + '"');
});
</script>
`

func TestFocusDraftSurvivesBroadcast(t *testing.T) {
	projJS, err := staticFS.ReadFile("static/views/projects.js")
	if err != nil {
		t.Fatal(err)
	}
	stub := "export const S = { view: '', projects: [], activeProject: null, viewedProject: null, projTab: '', identityExists: false, pendingCreate: null, pendingFocusSave: null, focusDraft: null, projectsPrimed: false };"
	util := "export const $ = id => document.getElementById(id); export const esc = value => String(value ?? ''); export const hueOf = id => 200;"

	wsStub := "export const send = () => ''; export const query = () => '';"
	appStub := "export const go = () => {};"
	runPageInEngines(t, focusDraftPage, map[string][]byte{
		"/views/projects.js": projJS,
		"/state.js":          []byte(stub),
		"/util.js":           utilStub(util),
		"/ws.js":             []byte(wsStub),
		"/app.js":            []byte(appStub),
	})
}
