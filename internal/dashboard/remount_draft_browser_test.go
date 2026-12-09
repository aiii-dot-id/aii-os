package dashboard

import (
	"strings"
	"testing"
)

func TestAHeldControlWithAnotherBindingLeavesTheFreshOneInThePage(t *testing.T) {
	page := substratePageMarkup + `<script type="module">
import { edits } from './views/settings/state.js';
import { editorFields, fieldKey, isEdited, restoreEditors } from './views/settings/save.js';
import { assert, run } from './__harness.js';
run(() => {
  const root = document.createElement('div');
  const live = document.createElement('form');
  live.setAttribute('data-edit-form', '');
  const fresh = document.createElement('input');
  fresh.id = 'remount-probe'; fresh.name = 'drawn-now'; fresh.value = 'host';
  live.append(fresh); root.append(live); document.body.append(root);
  const gone = document.createElement('form');
  const held = document.createElement('input');
  held.id = 'remount-probe'; held.name = 'drawn-before'; held.value = 'typed';
  gone.append(held);
  assert(fresh.isConnected && !held.isConnected && held.parentNode === gone, 'setup: the fresh control is not in the page, or the held one is not in a detached form');
  assert(editorFields(root).includes(fresh), 'setup: the fresh control is not one the form restores (editorFields), so the redraw would not reach it');
  const key = fieldKey(fresh);
  edits.set(key, held);
  restoreEditors(root, null);
  assert(fresh.isConnected && fresh.parentNode === live && held.parentNode === gone && !held.isConnected,
    'CONTROL detached-parent: after the redraw, the fresh control is ' + (fresh.isConnected ? 'in the page' : 'OFF the page') + ' (its parent is ' + (fresh.parentNode === live ? 'the live form' : fresh.parentNode === gone ? 'the detached form' : 'another') + '), and the held control is ' + (held.parentNode === gone ? 'still in its detached form' : 'moved') + ': a held control with another binding moved the fresh one out of the page');
  assert(fresh.value === 'host' && !edits.has(key) && !isEdited(fresh),
    'CONTROL mismatch-draft: after the redraw the fresh control shows ' + JSON.stringify(fresh.value) + ', the form ' + (edits.has(key) ? 'holds a draft under its key' : 'holds no draft under its key') + ' and it reads as ' + (isEdited(fresh) ? 'edited' : 'not edited') + ': the text typed for another binding was carried into this control, where a Save would send it');
  edits.clear();
});
</script>`
	runPageInEngines(t, page, settingsDraftModules(t))
}

const settingsRemountSteps = `
  const el = id => document.getElementById(id);
  const unsaved = () => { const note = document.querySelector('[data-settings-draft]'); return note ? (note.hidden ? 'hidden' : 'shown') : 'absent'; };
  const save = () => {
    const before = frames.length;
    document.querySelector('[data-save="llm"]').click();
    return frames.slice(before).filter(f => f.type === 'config_set').at(-1);
  };
  S.identityExists = true;
  S.view = 'settings';
  S.providersLoaded = true;
  const alpha = { name: 'alpha', default: true, models: ['a1'], chat: true }, beta = { name: 'beta', models: ['b1'], chat: true }, gamma = { name: 'gamma', models: ['g-host'], chat: true };
  S.providers = [alpha, beta, gamma];
  S.config = { llm: { provider: 'alpha', model: 'a1', resolved_provider: 'alpha', resolved_model: 'a1', timeout_seconds: 120, probe_timeout_seconds: 20 },
    prompt: { max_tokens: 1000, recent_turns: 5 }, dashboard: { host: '127.0.0.1', port: 8180, tls: false } };
  S.settingsSection('substrate'); renderSettings();
  const sel = el('cfg-provider');
  assert(sel && sel.value === 'alpha', 'the provider is not drawn from the host: ' + (sel && sel.value));
  sel.focus(); sel.value = 'beta'; sel.dispatchEvent(new Event('change', { bubbles: true }));
  const model = el('cfg-model');
  model.focus(); model.value = 'b-typed'; model.dispatchEvent(new Event('input', { bubbles: true }));
  const away = el('pv-open-new');
  assert(away && !away.disabled, 'setup: Add a provider is not drawn as a control that can take focus');
  away.focus();
  renderSettings();
  assert(document.activeElement === el('pv-open-new'), 'setup: after the redraw focus is not on Add a provider: the draft would be held by focus, not by the form');
  const pickedProvider = el('cfg-provider'), pickedModel = el('cfg-model');
  assert(pickedProvider.value === 'beta' && pickedModel.value === 'b-typed' && unsaved() === 'shown', 'setup: the draft of beta with b-typed did not stand through a redraw: ' + pickedProvider.value + ' with ' + pickedModel.value + ', the unsaved notice ' + unsaved());
  S.settingsSection('dashboard'); renderSettings();
  assert(!el('cfg-provider') && !pickedProvider.isConnected && !pickedModel.isConnected, 'setup: leaving the Model page for Access did not take its controls out of the page');
  leave();
  S.settingsSection('substrate'); renderSettings();
`

func TestAPickWhoseProviderIsGoneWhileAwayStaysShownOnTheReturn(t *testing.T) {
	page := substratePageMarkup + `<script type="module">
import { S } from './state.js';
import { frames } from './ws.js';
import { renderSettings } from './views/settings.js';
import { assert, run } from './__harness.js';
run(() => {
  const leave = () => { S.providers = [alpha, gamma]; };
` + settingsRemountSteps + `
  const provider = el('cfg-provider'), typed = el('cfg-model'), note = unsaved();
  const sent = save();
  assert(provider === pickedProvider && typed === pickedModel && provider.value === 'beta' && typed.value === 'b-typed' && note === 'shown' && sent && sent.config && sent.config['llm.provider'] === 'beta' && sent.config['llm.model'] === 'b-typed',
    'CONTROL gone-provider-remount: back on the Model page after beta was removed while it was away, the provider shows ' + provider.value + (provider === pickedProvider ? '' : ' (not the held control)') + ', the model shows ' + typed.value + ', the unsaved notice is ' + note + ' and a Save at once sent ' + JSON.stringify(sent && sent.config) + ': the person\'s pick was dropped');
});
</script>`
	runPageInEngines(t, page, settingsDraftModules(t))
}

func TestAPickWhoseProviderIsStillOfferedComesBackAsTheSameControl(t *testing.T) {
	page := substratePageMarkup + `<script type="module">
import { S } from './state.js';
import { frames } from './ws.js';
import { renderSettings } from './views/settings.js';
import { assert, run } from './__harness.js';
run(() => {
  const leave = () => { S.providers = [alpha, beta]; };
` + settingsRemountSteps + `
  assert(el('cfg-provider') === pickedProvider && el('cfg-model') === pickedModel, 'back on the Model page, the provider and model controls are not the held ones the person typed into');
  assert(el('cfg-provider').value === 'beta' && el('cfg-model').value === 'b-typed' && unsaved() === 'shown', 'back on the Model page, the provider shows ' + el('cfg-provider').value + ', the model ' + el('cfg-model').value + ' and the unsaved notice is ' + unsaved());
  const sent = save();
  assert(sent && sent.config && sent.config['llm.provider'] === 'beta' && sent.config['llm.model'] === 'b-typed', 'Save did not send the pick of beta with b-typed: ' + JSON.stringify(sent));
});
</script>`
	runPageInEngines(t, page, settingsDraftModules(t))
}

func TestAWithdrawnLocalModelIsNotOfferedAgain(t *testing.T) {
	page := `<!doctype html><div id="settings-stack"></div>
<script type="module">
import { S } from './state.js';
import { renderSettings, localPart } from './views/settings.js';
import { assert, run } from './__harness.js';
run(() => {
  S.config = { llm: { provider: 'Main', model: 'm' }, dashboard: {}, plugins: {}, witness: {}, prompt: {}, genesis: {}, tools: {}, agency: {} };
  S.providersLoaded = true;
  S.providers = [{ name: 'Main', api_type: 'openai', endpoint: 'https://main.example/v1', default_model: 'm', models: ['m'], configured_models: [], has_key: true, status: 'ok' }];
  renderSettings();
  S.settingsSection('providers'); S.requestSettingsSection(); renderSettings();
  const part = () => document.querySelector('[data-local]');
  assert(part(), 'setup: the local-model part is not drawn in Providers');
  const found = models => { part().querySelector('[data-local-look]').click(); localPart({ type: 'local_found', request_id: 'request-1', local_found: [{ usual: 'oMLX or vLLM', port: 8000, address: 'http://127.0.0.1:8000/v1', models }] }); renderSettings(); };
  const menu = () => part().querySelector('[data-local-pick="8000"]');
  found(['m1', 'm2']);
  assert(menu() && [...menu().options].map(o => o.value).join(',') === 'm1,m2', 'setup: the found server does not offer m1 and m2');
  menu().focus(); menu().value = 'm2'; menu().dispatchEvent(new Event('change', { bubbles: true }));
  found(['m1']);
  const offered = [...menu().options].map(o => o.value);
  assert(!offered.includes('m2') && menu().value === 'm1' && document.activeElement === menu(),
    'CONTROL immediate-picker: after the second look withdrew m2 the menu offers ' + offered.join(',') + ', shows ' + menu().value + ' and focus is ' + (document.activeElement === menu() ? 'on it' : 'elsewhere') + ': a withdrawn model came back as if it were a draft');
});
</script>`
	modules := map[string][]byte{}
	for _, path := range []string{"static/views/settings.js", "static/views/model-picker.js"} {
		data, err := staticFS.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		modules["/"+strings.TrimPrefix(path, "static/")] = data
	}
	modules["/state.js"] = []byte(`export const S={providers:[],config:null,providersLoaded:false};`)
	modules["/util.js"] = utilStub(`export const $=id=>document.getElementById(id);export const esc=v=>String(v??'');export const hueOf=()=>0;export const copyText=async()=>true;`)
	modules["/ws.js"] = []byte(`export const frames=[];export function send(f){frames.push(f);return 'request-1';}export function query(n,e){return send({type:'query',query:n,...e});}`)
	modules["/pending.js"] = []byte(`export function pendingSlot(){return {arm(){return true;},claim(){return false;},drop(){},waiting(){return false;}};} export function anyPending() { return false; }`)
	modules["/sandbox.js"] = []byte(`export function sandboxCardHTML(){return '';}export function wireSandboxCard(){}`)
	runPageInEngines(t, page, modules)
}
