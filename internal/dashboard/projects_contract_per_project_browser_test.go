package dashboard

import (
	"testing"
)

const projectsContractPerProjectPage = `<!doctype html>
<div id="proj-space"></div><div id="dock"></div><span id="pill-proj"></span>
<div id="crumb"></div><div id="toast"></div><div id="firstboot"></div><div id="composer-wrap"></div>
<script type="module">
import { run, assert } from '/__harness.js';
import { S } from '/state.js';
import { renderProjects, projectsConnectionLost, acceptContractSave } from '/views/projects.js';
import { __sent, __reset } from '/ws.js';
import { __holds } from '/overlay.js';

const A = { id: 'alpha', name: 'Alpha', state: 'open', dir: '/p/alpha', parent: '',
  contract: { outcome: 'A stored outcome', acceptance: ['A stored a'], constraints: ['A stored c'] } };
const B = { id: 'beta', name: 'Beta', state: 'open', dir: '/p/beta', parent: '',
  contract: { outcome: 'B stored outcome', acceptance: ['B stored a'], constraints: ['B stored c'] } };
const U = { id: 'umbrella', name: 'Umbrella', state: 'open', dir: '/p/umbrella' };
const ids = ['ct-outcome', 'ct-accept', 'ct-constr', 'ct-parent'];
const show = (id) => { S.viewedProject = id; renderProjects(); };
const fields = () => JSON.stringify(ids.map((id) => document.getElementById(id).value));
const want = (v) => JSON.stringify(v);
// type writes the four fields as a person does: each change with the event a
// person's typing or choosing fires.
function type(v) {
  ids.forEach((id, i) => {
    const el = document.getElementById(id);
    el.value = v[i];
    el.dispatchEvent(new Event(i === 3 ? 'change' : 'input', { bubbles: true }));
  });
}
const held = () => __holds.some((f) => f());

run(() => {
  __reset(); projectsConnectionLost();
  S.projects = [A, B, U]; S.activeProject = null; S.projTab = 'overview'; S.view = 'projects';
  S.contractDraft = null; S.focusDraft = null; S.workspace = null; S.workspaceFor = '';
  assert(__holds.length > 0, 'the projects page registered no reload hold');
  const aTyped = ['A typed outcome', 'A typed a', 'A typed c', 'umbrella'];
  const bTyped = ['B typed outcome', 'B typed a', 'B typed c', 'umbrella'];

  show('alpha');
  assert(!held(), 'a reload is held before anything is typed');
  type(aTyped);
  assert(held(), 'the words typed in A do not hold a reload');
  show('beta');
  assert(fields() === want(['B stored outcome', 'B stored a', 'B stored c', '']), "B's editor does not show B's stored contract: " + fields());
  type(bTyped);
  show('alpha');
  assert(fields() === want(aTyped), "A's typed words were lost when B was edited: " + fields());
  show('beta');
  assert(fields() === want(bTyped), "B's typed words were lost: " + fields());

  // Saving A ends A's draft on its reply, and B's stays.
  show('alpha');
  document.getElementById('ct-save').onclick();
  assert(__sent.length === 1 && __sent[0].project && __sent[0].project.id === 'alpha', "A's save was not sent: " + JSON.stringify(__sent));
  assert(acceptContractSave('req-1') === true, "the reply to A's save was not claimed");
  // The broadcast that follows the save carries A's contract as stored.
  S.projects = [Object.assign({}, A, { parent: 'umbrella',
    contract: { outcome: 'A saved outcome', acceptance: ['A saved a'], constraints: ['A saved c'] } }), B, U];
  show('beta');
  assert(fields() === want(bTyped), "saving A ended B's draft: " + fields());
  assert(held(), "B's unsaved words do not hold a reload once A is saved");
  show('alpha');
  assert(fields() === want(['A saved outcome', 'A saved a', 'A saved c', 'umbrella']), "A's draft outlived its save: " + fields());
});
</script>`

const overlayHoldsStub = `export const __holds = [];
export function holdReloadWhile(f) { __holds.push(f); }
export function onOverlayChanged() {}
export function reloadForTheOverlay() {}
export function restoreDraft() {}
`

func TestEachProjectKeepsItsOwnContractDraft(t *testing.T) {
	runPageInEngines(t, projectsContractPerProjectPage, overrideModuleStubs(
		"/ws.js", []byte(wsRecordingStub),
		"/overlay.js", []byte(overlayHoldsStub),
	))
}

const projectsContractDraftEndsPage = `<!doctype html>
<div id="proj-space"></div><div id="dock"></div><span id="pill-proj"></span>
<div id="crumb"></div><div id="toast"></div><div id="firstboot"></div><div id="composer-wrap"></div>
<script type="module">
import { run, assert } from '/__harness.js';
import { S } from '/state.js';
import { renderProjects, projectsConnectionLost, acceptContractSave, acceptCreate, rejectCreate } from '/views/projects.js';
import { __sent, __reset } from '/ws.js';
import { __holds } from '/overlay.js';

// A is archived: the page offers Delete for an archived project alone.
const A = { id: 'alpha', name: 'Alpha', state: 'archived', dir: '/p/alpha', parent: '',
  contract: { outcome: 'A stored outcome', acceptance: ['A stored a'], constraints: ['A stored c'] } };
const B = { id: 'beta', name: 'Beta', state: 'open', dir: '/p/beta', parent: '',
  contract: { outcome: 'B stored outcome', acceptance: ['B stored a'], constraints: ['B stored c'] } };
const C = { id: 'constructor', name: 'Constructor', state: 'open', dir: '/p/constructor', parent: '',
  contract: { outcome: 'C stored outcome', acceptance: ['C stored a'], constraints: ['C stored c'] } };
const U = { id: 'umbrella', name: 'Umbrella', state: 'open', dir: '/p/umbrella' };
const ids = ['ct-outcome', 'ct-accept', 'ct-constr', 'ct-parent'];
const show = (id) => { S.viewedProject = id; renderProjects(); };
const fields = () => JSON.stringify(ids.map((id) => document.getElementById(id).value));
const want = (v) => JSON.stringify(v);
function type(v) {
  ids.forEach((id, i) => {
    const el = document.getElementById(id);
    el.value = v[i];
    el.dispatchEvent(new Event(i === 3 ? 'change' : 'input', { bubbles: true }));
  });
}
const held = () => __holds.some((f) => f());
const lastSent = () => __sent[__sent.length - 1];
const lastReq = () => 'req-' + __sent.length;
// arrive is a projects message as ws.js takes it: the new list, then acceptCreate with its request id and the ids before it, then a draw.
function arrive(list, requestID) {
  const prev = S.projects.map((p) => p.id);
  S.projectsPrimed = true; S.projects = list; acceptCreate(requestID, prev); renderProjects();
}
const aTyped = ['A typed outcome', 'A typed a', 'A typed c', 'umbrella'];
const bTyped = ['B typed outcome', 'B typed a', 'B typed c', 'umbrella'];

run(() => {
  __reset(); projectsConnectionLost(); window.confirm = () => true;
  S.projects = [A, B, C, U]; S.projectsPrimed = true; S.activeProject = null; S.projTab = 'overview'; S.view = 'projects';
  S.contractDraft = null; S.focusDraft = null; S.workspace = null; S.workspaceFor = '';

  // ---- A PROJECT NAMED CONSTRUCTOR, while A holds a draft ----
  show('alpha'); type(aTyped);
  show('constructor');
  assert(fields() === want(['C stored outcome', 'C stored a', 'C stored c', '']), "Constructor's editor does not show its stored contract: " + fields());
  document.getElementById('ct-save').onclick();
  const csave = lastSent();
  assert(csave && csave.project && csave.project.id === 'constructor' && csave.project.contract.outcome === 'C stored outcome' &&
    JSON.stringify(csave.project.contract.acceptance) === want(['C stored a']) && JSON.stringify(csave.project.contract.constraints) === want(['C stored c']),
    "Constructor's save did not send its stored contract: " + JSON.stringify(csave));
  assert(acceptContractSave(lastReq()) === true, "the reply to Constructor's save was not claimed");
  show('alpha');
  assert(fields() === want(aTyped), "A's typed words were lost: " + fields());

  // ---- A LIST THAT LEAVES A OUT FOR A WHILE, with no delete ----
  arrive([B, C, U], undefined);
  arrive([A, B, C, U], undefined);
  show('alpha');
  assert(fields() === want(aTyped), "a projects list that left A out for a while lost A's typed words: " + fields());

  // ---- A DELETE THAT IS REFUSED: no reply for it, and a list that still holds A ----
  show('beta'); type(bTyped);
  show('alpha');
  assert(document.getElementById('proj-delete'), "the archived project's page offers no Delete");
  document.getElementById('proj-delete').onclick();
  const del1 = lastSent(), del1Req = lastReq();
  assert(del1 && del1.project && del1.project.action === 'delete' && del1.project.id === 'alpha', 'the delete was not sent: ' + JSON.stringify(del1));
  // The refusal is an error frame with the delete's request id, which ws.js
  // offers to rejectCreate; it is not a create's, so the page still says it.
  assert(rejectCreate(del1Req) === false, 'the refusal of a delete was taken for a refused create, and would not be said');
  // The refused delete is owed nothing more: a list that came with its
  // request id and without A, and then A again, leaves A's words.
  arrive([B, C, U], del1Req);
  arrive([A, B, C, U], undefined);
  show('alpha');
  assert(fields() === want(aTyped), "a refused delete ended A's draft: " + fields());

  // ---- A DELETE THAT GOES THROUGH: its own reply, without A ----
  document.getElementById('proj-delete').onclick();
  const del2 = lastSent(), del2Req = lastReq();
  assert(del2 && del2.project && del2.project.action === 'delete' && del2.project.id === 'alpha', 'the second delete was not sent: ' + JSON.stringify(del2));
  arrive([B, C, U], del2Req);
  assert(held(), "B's draft does not hold a reload");
  show('beta');
  assert(fields() === want(bTyped), "the delete of A ended B's draft: " + fields());
  document.getElementById('ct-save').onclick();
  const bsave = lastSent();
  assert(bsave && bsave.project && bsave.project.id === 'beta', "B's save was not sent: " + JSON.stringify(bsave));
  assert(acceptContractSave(lastReq()) === true, "the reply to B's save was not claimed");
  arrive([Object.assign({}, B, { parent: 'umbrella', contract: { outcome: 'B typed outcome', acceptance: ['B typed a'], constraints: ['B typed c'] } }), C, U], undefined);
  assert(!held(), 'a reload is still held when no live project has a draft: the deleted project kept one');

  // ---- THE SAME NAME, A NEW PROJECT ----
  const A2 = { id: 'alpha', name: 'Alpha', state: 'open', dir: '/p/alpha', parent: '',
    contract: { outcome: 'new A stored outcome', acceptance: ['new A stored a'], constraints: ['new A stored c'] } };
  arrive([A2].concat(S.projects), undefined);
  show('alpha');
  assert(fields() === want(['new A stored outcome', 'new A stored a', 'new A stored c', '']), 'a new project with the deleted one\'s name shows the deleted one\'s draft: ' + fields());
});
</script>`

func TestAContractDraftIsItsOwnProjectsAndEndsWithIt(t *testing.T) {
	runPageInEngines(t, projectsContractDraftEndsPage, overrideModuleStubs(
		"/ws.js", []byte(wsRecordingStub),
		"/overlay.js", []byte(overlayHoldsStub),
	))
}

const projectsContractOtherWindowPage = `<!doctype html>
<div id="proj-space"></div><div id="dock"></div><span id="pill-proj"></span>
<div id="crumb"></div><div id="toast"></div><div id="firstboot"></div><div id="composer-wrap"></div>
<script type="module">
import { run, assert } from '/__harness.js';
import { S } from '/state.js';
import { renderProjects, projectsConnectionLost, acceptCreate } from '/views/projects.js';
import { __sent, __reset } from '/ws.js';
import { __holds } from '/overlay.js';

const A = { id: 'alpha', name: 'Alpha', state: 'open', dir: '/p/alpha', parent: '', created: '2026-01-02T03:04:05Z',
  contract: { outcome: 'A stored outcome', acceptance: ['A stored a'], constraints: ['A stored c'] } };
const B = { id: 'beta', name: 'Beta', state: 'open', dir: '/p/beta', parent: '', created: '2026-01-02T03:04:06Z',
  contract: { outcome: 'B stored outcome', acceptance: ['B stored a'], constraints: ['B stored c'] } };
const U = { id: 'umbrella', name: 'Umbrella', state: 'open', dir: '/p/umbrella', created: '2026-01-02T03:04:07Z' };
const ids = ['ct-outcome', 'ct-accept', 'ct-constr', 'ct-parent'];
const show = (id) => { S.viewedProject = id; renderProjects(); };
const fields = () => JSON.stringify(ids.map((id) => document.getElementById(id).value));
const want = (v) => JSON.stringify(v);
function type(v) {
  ids.forEach((id, i) => {
    const el = document.getElementById(id);
    el.value = v[i];
    el.dispatchEvent(new Event(i === 3 ? 'change' : 'input', { bubbles: true }));
  });
}
const held = () => __holds.some((f) => f());
const lastSent = () => __sent[__sent.length - 1];
// arrive is a list every window is sent, as ws.js takes it: no request id.
function arrive(list) {
  const prev = S.projects.map((p) => p.id);
  S.projectsPrimed = true; S.projects = list; acceptCreate(undefined, prev); renderProjects();
}
const aTyped = ['A typed outcome', 'A typed a', 'A typed c', 'umbrella'];
const bTyped = ['B typed outcome', 'B typed a', 'B typed c', 'umbrella'];

run(() => {
  __reset(); projectsConnectionLost();
  S.projects = [A, B, U]; S.projectsPrimed = true; S.activeProject = null; S.projTab = 'overview'; S.view = 'projects';
  S.contractDraft = null; S.focusDraft = null; S.workspace = null; S.workspaceFor = '';

  // ---- B IS LEFT OUT FOR A WHILE AND COMES BACK THE SAME PROJECT ----
  show('beta'); type(bTyped);
  arrive([A, U]);
  arrive([A, B, U]);
  show('beta');
  assert(fields() === want(bTyped), "a list that left B out for a while lost B's typed words: " + fields());
  document.getElementById('ct-save').onclick();
  const bsave = lastSent();
  assert(bsave && bsave.project && bsave.project.id === 'beta' && bsave.project.contract.outcome === 'B typed outcome', "B's save did not send B's typed words: " + JSON.stringify(bsave));

  // ---- ANOTHER WINDOW DELETES A, AND A NEW A IS BORN ----
  __reset(); projectsConnectionLost();
  S.contractDraft = null;
  show('alpha'); type(aTyped);
  assert(held(), "A's typed words do not hold a reload");
  arrive([B, U]);
  const A2 = { id: 'alpha', name: 'Alpha', state: 'open', dir: '/p/alpha', parent: '', created: '2026-01-02T03:09:00Z',
    contract: { outcome: 'new A stored outcome', acceptance: ['new A stored a'], constraints: ['new A stored c'] } };
  arrive([A2, B, U]);
  show('alpha');
  assert(fields() === want(['new A stored outcome', 'new A stored a', 'new A stored c', '']), "a new project with the deleted one's name shows the deleted one's draft: " + fields());
  assert(!held(), 'a reload is still held by the draft of a project another window deleted');
  document.getElementById('ct-save').onclick();
  const asave = lastSent();
  assert(asave && asave.project && asave.project.id === 'alpha' && asave.project.contract.outcome === 'new A stored outcome' &&
    JSON.stringify(asave.project.contract.acceptance) === want(['new A stored a']) && JSON.stringify(asave.project.contract.constraints) === want(['new A stored c']) &&
    asave.project.parent === '',
    "the new A's save did not send its own stored contract: " + JSON.stringify(asave));

  // ---- A'S EDITOR STAYS OPEN, THE CONNECTION DROPS, AND A NEWER A IS THE FIRST LIST AFTER ----
  __reset(); projectsConnectionLost();
  show('alpha'); type(aTyped);
  projectsConnectionLost();
  const A3 = { id: 'alpha', name: 'Alpha', state: 'open', dir: '/p/alpha', parent: '', created: '2026-01-02T03:20:00Z',
    contract: { outcome: 'newer A stored outcome', acceptance: ['newer A stored a'], constraints: ['newer A stored c'] } };
  arrive([A3, B, U]);
  assert(fields() === want(['newer A stored outcome', 'newer A stored a', 'newer A stored c', '']), "the open editor kept the deleted A's words for a newer A: " + fields());
  document.getElementById('ct-save').onclick();
  const a3save = lastSent();
  assert(a3save && a3save.project && a3save.project.id === 'alpha' && a3save.project.contract.outcome === 'newer A stored outcome' &&
    JSON.stringify(a3save.project.contract.acceptance) === want(['newer A stored a']) && JSON.stringify(a3save.project.contract.constraints) === want(['newer A stored c']) &&
    a3save.project.parent === '',
    "the newer A's save did not send its own stored contract: " + JSON.stringify(a3save));
});
</script>`

func TestADraftEndsWhenAnotherWindowDeletesItsProject(t *testing.T) {
	runPageInEngines(t, projectsContractOtherWindowPage, overrideModuleStubs(
		"/ws.js", []byte(wsRecordingStub),
		"/overlay.js", []byte(overlayHoldsStub),
	))
}
