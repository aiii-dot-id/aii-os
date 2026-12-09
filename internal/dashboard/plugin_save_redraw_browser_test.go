package dashboard

import (
	"strings"
	"testing"
)

func pluginSaveRedrawPage(set, control string) string {
	return `<!doctype html>
<div id="plugins-stack"></div>
<script type="module">
import { S } from './state.js';
import { frames } from './ws.js';
import { renderPlugins } from './views/plugins.js';
import { acceptSettingsConfig } from './views/settings.js';
import { assert, run } from './__harness.js';
run(() => {
  S.config = { llm: {}, dashboard: {}, prompt: {}, witness: {}, logs: {}, agency: {}, restart_required: [],
    plugins: { autoload: 'T0', installed: [
      { id: 'com.example.memory', version: '0.1.0', tier: 'T1', mode: 'in-process', variant: 'linux-x86_64-wasm', tools: ['pl_a'], capabilities: ['ring4.kv'], grants: { kv: false },
        settings: [
          { key: 'recall_limit', type: 'number', title: 'Recall limit', default: 5, value: 8, minimum: 1, maximum: 50 },
          { key: 'verbose', type: 'boolean', title: 'Verbose', default: false } ] } ] } };
  const memory = S.config.plugins.installed[0];
  renderPlugins();
  const st = document.getElementById('plugins-stack');
  const box = () => st.querySelector('[data-pset-key="verbose"]');
  assert(box() && box().checked === false, 'setup: the verbose box is not drawn unticked from the host');
  ` + set + `
  assert(box().checked === true, 'setup: the verbose box did not take the tick');
  const save = () => { const before = frames.length; st.querySelector('[data-save="plugin:com.example.memory"]').click(); return frames.slice(before).filter(f => f.type === 'config_set').at(-1); };
  const first = save();
  assert(first && first.config['plugins.settings.com.example.memory.verbose'] === true, 'setup: the first Save did not send verbose true: ' + JSON.stringify(first));
  const afterSave = box().checked;
  memory.settings.find(s => s.key === 'verbose').value = true;
  assert(acceptSettingsConfig(first.request_id || 'req-1'), 'setup: the acknowledgement was not taken');
  renderPlugins();
  const afterAck = box().checked;
  const said = document.querySelector('[data-said="plugin:com.example.memory"]');
  const good = !!said && said.classList.contains('good');
  renderPlugins();
  const limit = st.querySelector('[data-pset-key="recall_limit"]');
  limit.value = '15'; limit.dispatchEvent(new Event('input', { bubbles: true }));
  const second = save();
  const sentVerbose = second && second.config ? second.config['plugins.settings.com.example.memory.verbose'] : 'no frame';
  const sentLimit = second && second.config ? second.config['plugins.settings.com.example.memory.recall_limit'] : 'no frame';
  assert(afterSave === true && afterAck === true && good && sentVerbose === true && sentLimit === 15,
    'CONTROL ` + control + `: the verbose box was ' + afterSave + ' after its Save\'s redraw and ' + afterAck + ' after the acknowledgement\'s redraw, the result was ' + (said ? said.className : 'absent') + ', and the second Save sent verbose ' + JSON.stringify(sentVerbose) + ' (the host holds true) and recall_limit ' + JSON.stringify(sentLimit) + ' (the person typed 15)');
});
</script>`
}

func pluginSaveRedrawModules(t *testing.T) map[string][]byte {
	t.Helper()
	modules := map[string][]byte{}
	for _, path := range []string{"static/views/settings.js", "static/views/model-picker.js", "static/views/plugins.js", "static/pending.js"} {
		data, err := staticFS.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		modules["/"+strings.TrimPrefix(path, "static/")] = data
	}
	modules["/state.js"] = []byte(`export const S = { providers: [], tools: [], config: null, providersLoaded: false };`)
	modules["/util.js"] = utilStub(`export const $ = id => document.getElementById(id); export const esc = v => String(v ?? '').replace(/&/g,'&amp;').replace(/</g,'&lt;').replace(/"/g,'&quot;'); export const hueOf = () => 0; export const copyText = async () => true;`)
	modules["/ws.js"] = []byte(`export const frames = [];
export function send(f) { frames.push(f); return 'req-1'; }
export function query(n, e) { return send(Object.assign({ type: 'query', query: n }, e || {})); }`)
	modules["/sandbox.js"] = []byte(`export function sandboxCardHTML() { return ''; } export function wireSandboxCard() {}`)
	return modules
}

func TestAPluginCheckboxClickedSurvivesItsSavesRedraw(t *testing.T) {
	runPageInEngines(t, pluginSaveRedrawPage(`box().click();`, "plugin-click-save"), pluginSaveRedrawModules(t))
}

func TestAFieldSetWithoutAnEventKeepsItsValueThroughTheSavesRedraw(t *testing.T) {
	runPageInEngines(t, pluginSaveRedrawPage(`box().checked = true;`, "silent-set-save"), pluginSaveRedrawModules(t))
}
