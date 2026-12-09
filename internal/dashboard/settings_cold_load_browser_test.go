package dashboard

import (
	"sort"
	"strings"
	"testing"
)

var settingsColdModules = []string{
	"views/settings.js",
	"views/settings/parts.js",
	"views/settings/state.js",
	"views/settings/save.js",
	"views/settings/applies.js",
	"views/settings/modelwords.js",
	"views/settings/access.js",
	"views/settings/access-routes.js",
	"views/settings/people.js",
	"views/settings/people-say.js",
	"views/settings/permissions.js",
	"views/settings/model.js",
	"views/settings/local.js",
	"views/settings/local-rule.js",
	"views/settings/capabilities.js",
	"views/settings/voice.js",
	"views/settings/voice-speakers.js",
	"views/settings/app.js",
	"views/settings/phone.js",
}

func TestTheSettingsColdListIsTheWholeGroup(t *testing.T) {
	want := map[string]bool{}
	for _, p := range settingsGroup(t) {
		want[strings.TrimPrefix(p, "static/")] = true
	}
	have := map[string]bool{}
	for _, m := range settingsColdModules {
		have[m] = true
	}
	var missing, extra []string
	for m := range want {
		if !have[m] {
			missing = append(missing, m)
		}
	}
	for m := range have {
		if !want[m] {
			extra = append(extra, m)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	if len(missing) > 0 || len(extra) > 0 {
		t.Errorf("settingsColdModules is not the group Settings' imports reach: missing %v, not reached %v", missing, extra)
	}
}

func settingsColdJS(entry string) string {
	list := "'/" + strings.Join(settingsColdModules, "', '/") + "'"
	return `import { report, until } from '/__harness.js';
import { S } from '/state.js';
const sockets = window.__sockets;
const problems = [];
const thrown = [];
addEventListener('error', (e) => thrown.push('an error reached the page: ' + (e.message || e.error)));
addEventListener('unhandledrejection', (e) => thrown.push('a rejection reached the page: ' + ((e.reason && e.reason.message) || e.reason)));
const entry = '/` + entry + `';
const group = [` + list + `];
const settingsFetched = () => performance.getEntriesByType('resource').map(e => new URL(e.name).pathname).filter(p => group.includes(p));
async function run() {
  await until(() => sockets.length > 0);
  sockets[0].open();
  sockets[0].say({ type: 'status', stats: { born: true, name: 'Mira', version: 'test', build: 'test', ledger_seq: 9, lifetime_ticks: 1, belief_count: 0, intention_count: 0, experience_count: 0, reflection_count: 0 } });
  await until(() => S.view === 'chat', 4000);
  // waits by design: an absence is read, after the conversation has had the time to
  // fetch what it would.
  await new Promise(r => setTimeout(r, 300));
  const early = settingsFetched();
  if (S.view !== 'chat' || early.length) {
    report('FAIL: not a cold entry: the view is ' + S.view + ' and the shell had fetched ' + (early.join(', ') || 'nothing of Settings'));
    return;
  }
  try { await import(entry); }
  catch (e) { problems.push('a cold entry through ' + entry + ' threw ' + (e && e.name) + ': ' + (e && e.message)); }
  for (const m of [` + list + `]) {
    try { await import(m); }
    catch (e) { problems.push(m + ' did not load after a cold entry through ' + entry + ': ' + (e && e.name) + ': ' + (e && e.message)); }
  }
  if (problems.length === 0) {
    S.go('settings');
    await until(() => { const s = document.getElementById('settings-stack'); return !!(s && s.children.length); }, 4000);
    const st = document.getElementById('settings-stack');
    if (!st || !st.children.length) {
      problems.push('after a cold entry through ' + entry + ', Settings did not draw when it was opened');
    } else {
      const parts = await import('/views/settings/parts.js');
      st.settingsComposing = true;
      st.settingsRefreshDue = false;
      try { parts.renderSettings(); }
      catch (e) { problems.push('after a cold entry through ' + entry + ', the forwarder in parts.js threw ' + e.name + ': ' + e.message); }
      if (st.settingsRefreshDue !== true) problems.push('after a cold entry through ' + entry + ", the forwarder in parts.js did not reach the index's renderSettings");
      st.settingsComposing = false;
      st.settingsRefreshDue = false;
    }
  }
  problems.push(...thrown);
  report(problems.length ? 'FAIL: ' + problems.join('\n  - ') : 'OK');
}
run().catch(e => report('FAIL: the run stopped: ' + ((e && e.message) || e) + (problems.length ? '\n  - ' + problems.join('\n  - ') : '')));
`
}

func TestEachSettingsModuleLoadsColdWithNoBindingReadBeforeItsModuleRuns(t *testing.T) {
	for _, entry := range settingsColdModules {
		entry := entry
		name := strings.TrimSuffix(strings.ReplaceAll(strings.TrimPrefix(entry, "views/"), "/", "-"), ".js")
		t.Run(name, func(t *testing.T) {
			runRealPage(t, statusFakeSocketJS, settingsColdJS(entry), homeStyles)
		})
	}
}
