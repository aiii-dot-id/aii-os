package dashboard

import (
	"strings"
	"testing"
)

func TestReflectionSaysEachInputBudgetSource(t *testing.T) {
	page := `<!doctype html>
<div id="settings-stack"></div><div id="technical-stack"></div>
<script type="module">
import { S } from './state.js';
import { drawReflection } from './views/settings/technical/reflection.js';
import { assert, run } from './__harness.js';
run(() => {
  const base = { llm: { provider: 'p', model: 'm', endpoint: 'https://x.test', api_key_masked: 'none', context_length: 200000, max_output_tokens: 8192 },
    dashboard: { host: '127.0.0.1', port: 1, tls: false }, prompt: {}, witness: {}, logs: {}, plugins: {},
    agency: { rhythm_seconds: 600 }, restart_required: [] };
  S.providers = []; S.providersLoaded = true; S.view = 'technical';
  const st = document.getElementById('technical-stack');
  const said = (cognition, contextLength) => {
    S.config = Object.assign({}, base, { llm: Object.assign({}, base.llm, { context_length: contextLength }),
      cognition: Object.assign({ morning_brief_at: '', morning_brief_default: '07:00', settings: [], conditions: [] }, cognition) });
    drawReflection(st);
    const el = st.querySelector('[data-cog-budget]');
    assert(el, 'the budget is on the panel for ' + JSON.stringify(cognition));
    return el.textContent;
  };
  const cases = [
    [{ input_budget: 189760, input_budget_source: 'derived' }, 200000, '189,760 tokens'],
    [{ input_budget: 24000, input_budget_source: 'fallback' }, 0, "24,000 tokens. Set the provider's context length to use all of the model's context window."],
    [{ input_budget: 32000, input_budget_source: 'fallback' }, 9000, "32,000 tokens, the default. The context length of 9,000 tokens leaves no room once the maximum output and a safety margin are set aside. Check the provider's context length and maximum output."],
    [{ input_budget: 32000, input_budget_source: 'declared' }, 0, "32,000 tokens, the ceiling set for the conversation (prompt.max_tokens)."],
    [{ input_budget: 20000, input_budget_source: 'declared' }, 9000, "20,000 tokens, the ceiling set for the conversation (prompt.max_tokens)."],
    [{}, 200000, 'Not known yet'],
    [{ input_budget: 0, input_budget_source: 'derived' }, 200000, 'Not known yet'],
  ];
  // Every case is drawn before any is judged, so one wrong sentence cannot hide
  // another: the failure names each case that read wrong.
  const wrong = [];
  for (const [cognition, contextLength, want] of cases) {
    const got = said(cognition, contextLength);
    if (got !== want) wrong.push('the budget for ' + JSON.stringify(cognition) + ' reads ' + JSON.stringify(got) + ', want ' + JSON.stringify(want));
  }
  assert(wrong.length === 0, wrong.length + ' of ' + cases.length + ' read wrong: ' + wrong.join(' | '));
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
	modules["/state.js"] = []byte(`export const S = { providers: [], config: null, providersLoaded: false };`)
	modules["/util.js"] = utilStub(`export const $ = id => document.getElementById(id); export const esc = v => String(v ?? ''); export const hueOf = () => 0; export const copyText = async () => true;`)
	modules["/ws.js"] = []byte(`export const frames = [];
export function send(f) { frames.push(f); return 'req-1'; }
export function query(n, e) { return send(Object.assign({ type: 'query', query: n }, e || {})); }`)
	modules["/sandbox.js"] = []byte(`export function sandboxCardHTML() { return ''; } export function wireSandboxCard() {}`)
	runPageInEngines(t, page, modules)
}
