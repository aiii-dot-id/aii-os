//go:build !windows

package dashboard

import (
	"testing"
)

func TestPluginGrantsWithheldSubjectIsolationAndSetAsideInBrowser(t *testing.T) {
	page := `<!doctype html>
<div class="app"><div class="stack" id="plugins-stack"></div></div>
<script type="module">
import { assert, run } from './__harness.js';
import { S } from './state.js';
import { renderPlugins } from './views/plugins.js';
import { frames } from './ws.js';
import { acceptSettingsConfig } from './views/settings.js';
window.confirm = () => true;

const pluginCard = ({ publisherID = '', packageHash = '', tier = 'T1', withheldReason = '', kv = false, keyKept = false, model = '', orphanVal = 'old-saved' }) => ({
  secrets_ok: true,
  plugins: {
    autoload: 'T1',
    catalog: [],
    catalog_url: '',
    auth_profiles: [],
    providers: [],
    installed: [{
      id: 'org.example.sub',
      version: publisherID === 'org.example' ? '1.0.0' : '2.0.0',
      tier,
      publisher_id: publisherID,
      package_hash: packageHash,
      mode: 'wasm',
      variant: 'linux-x86_64-wasm',
      capabilities: ['ring4.kv', 'net.outbound:api.example.test:443'],
      grants: {
        kv,
        withheld_reason: withheldReason,
      },
      settings: [
        { key: 'api_key', type: 'secret', title: 'API key', key_host: 'api.example.test:443', key_kept: keyKept, handles: keyKept ? ['org.example.sub.api_key'] : [] },
        { key: 'model', type: 'string', title: 'Model', value: model || null, effective: model || 'default' },
        { key: 'legacy_opt', undeclared: true, value: orphanVal, description: 'retired in this release' },
      ],
    }],
  },
});

run(() => {
  const st = document.getElementById('plugins-stack');
  const cfgPayload = (frame, label) => {
    assert(frame && frame.config && typeof frame.config === 'object' && !Array.isArray(frame.config),
      label + ' emitted config_set with config object: ' + JSON.stringify(frame));
    return frame.config;
  };

  // 1. Publisher A renders; operator edits grant checkbox, string setting,
  //    pasted API key, and undeclared-setting forget checkbox.
  S.config = pluginCard({ publisherID: 'org.example', kv: false, keyKept: false });
  renderPlugins();
  st.querySelector('[data-manage="org.example.sub"]').click();

  const kvA = st.querySelector('[data-grant-plugin="org.example.sub"][data-grant-field="kv"]');
  assert(kvA && kvA.dataset.grantSubject === 'pub:org.example', 'grant checkbox carries publisher A subject');
  kvA.checked = true;
  kvA.dispatchEvent(new Event('change', { bubbles: true }));

  const modelA = st.querySelector('[data-pset-plugin="org.example.sub"][data-pset-key="model"]');
  assert(modelA && modelA.dataset.psetSubject === 'pub:org.example', 'setting carries publisher A subject');
  modelA.value = 'draft-for-A';
  modelA.dispatchEvent(new Event('input', { bubbles: true }));

  const keyA = st.querySelector('[data-pkey-input][data-pkey-plugin="org.example.sub"][data-pkey-key="api_key"]');
  assert(keyA && keyA.dataset.pkeySubject === 'pub:org.example', 'key input carries publisher A subject');
  keyA.value = 'sk-draft-for-A';
  keyA.dispatchEvent(new Event('input', { bubbles: true }));

  const forgetA = st.querySelector('[data-pset-plugin="org.example.sub"][data-pset-key="legacy_opt"][data-pset-type="forget"]');
  assert(forgetA && forgetA.dataset.psetSubject === 'pub:org.example', 'orphan forget checkbox carries publisher A subject');
  forgetA.checked = true;
  forgetA.dispatchEvent(new Event('change', { bubbles: true }));

  // 1b. Same-publisher redraw MUST keep all four dirty drafts intact (FIELD morphHTML).
  S.config = pluginCard({ publisherID: 'org.example', kv: false, keyKept: false });
  renderPlugins();
  assert(st.querySelector('[data-grant-plugin="org.example.sub"][data-grant-field="kv"]').checked === true, 'same-publisher redraw keeps grant draft');
  assert(st.querySelector('[data-pset-plugin="org.example.sub"][data-pset-key="model"]').value === 'draft-for-A', 'same-publisher redraw keeps setting draft');
  assert(st.querySelector('[data-pkey-input][data-pkey-plugin="org.example.sub"][data-pkey-key="api_key"]').value === 'sk-draft-for-A', 'same-publisher redraw keeps pasted-key draft');
  assert(st.querySelector('[data-pset-plugin="org.example.sub"][data-pset-key="legacy_opt"][data-pset-type="forget"]').checked === true, 'same-publisher redraw keeps orphan forget checkbox draft');

  // 2. Host replaces publisher A with publisher B (withheld_reason set).
  //    Redraw MUST show WithheldReason under WHAT YOU ALLOW and isolate ALL
  //    dirty drafts from publisher A (including orphan forget) so none bleed onto publisher B's card!
  const withheldMsg = 'Earlier permissions belonged to publisher org.example and were not given to this package from org.other. Choose below what to allow.';
  S.config = pluginCard({ publisherID: 'org.other', withheldReason: withheldMsg, kv: false, keyKept: true });
  renderPlugins();

  const notice = st.querySelector('[data-grants-withheld="org.example.sub"]');
  assert(notice && notice.textContent === withheldMsg, 'WithheldReason rendered under WHAT YOU ALLOW: ' + (notice && notice.textContent));

  const kvB = st.querySelector('[data-grant-plugin="org.example.sub"][data-grant-field="kv"]');
  assert(kvB && kvB.dataset.grantSubject === 'pub:org.other', 'grant checkbox updated to publisher B subject');
  assert(!kvB.checked, 'publisher A dirty grant checkbox draft did not bleed onto publisher B');

  const modelB = st.querySelector('[data-pset-plugin="org.example.sub"][data-pset-key="model"]');
  assert(modelB && modelB.dataset.psetSubject === 'pub:org.other', 'setting updated to publisher B subject');
  assert(modelB.value === '', 'publisher A dirty setting draft did not bleed onto publisher B: ' + JSON.stringify(modelB.value));

  const keyB = st.querySelector('[data-pkey-input][data-pkey-plugin="org.example.sub"][data-pkey-key="api_key"]');
  assert(keyB && keyB.dataset.pkeySubject === 'pub:org.other', 'key input updated to publisher B subject');
  assert(keyB.value === '', 'publisher A dirty pasted-key draft did not bleed onto publisher B: ' + JSON.stringify(keyB.value));

  const forgetB = st.querySelector('[data-pset-plugin="org.example.sub"][data-pset-key="legacy_opt"][data-pset-type="forget"]');
  assert(forgetB && forgetB.dataset.psetSubject === 'pub:org.other', 'orphan forget checkbox updated to publisher B subject');
  assert(!forgetB.checked, 'publisher A checked orphan forget box did not bleed onto publisher B');

  // Saving publisher B's settings card immediately must NOT emit a stale clear for legacy_opt.
  const beforeCrossSave = frames.length;
  st.querySelector('[data-save="plugin:org.example.sub"]').click();
  const crossCfg = frames.slice(beforeCrossSave).find(f => f.type === 'config_set');
  const crossPayload = cfgPayload(crossCfg, 'Save on publisher B');
  assert(!('plugins.settings.org.example.sub.legacy_opt' in crossPayload),
    'Save on publisher B did not emit stale orphan clear from publisher A: ' + JSON.stringify(crossCfg));
  assert(crossPayload['plugins.expect_subject.org.example.sub'] === 'pub:org.other',
    'Save on publisher B carries pub:org.other subject: ' + JSON.stringify(crossCfg));
  assert(acceptSettingsConfig(crossCfg.request_id), 'publisher B Save ack correlated');
  renderPlugins();

  // 3. Clicking Remove on publisher B's card after typing a replacement draft
  //    for publisher B clears (plugin, key, pub:org.other) in keyDrafts, sends
  //    plugin_key_clear WITH expect_subject='pub:org.other', leaves input empty
  //    across redraw, and a later Save sends NO plugin_key_set.
  const keyBForRemove = st.querySelector('[data-pkey-input][data-pkey-plugin="org.example.sub"][data-pkey-key="api_key"]');
  keyBForRemove.value = 'sk-typed-for-B-then-removed';
  keyBForRemove.dispatchEvent(new Event('input', { bubbles: true }));
  const removeBtn = st.querySelector('[data-pkey-remove][data-pkey-plugin="org.example.sub"][data-pkey-key="api_key"]');
  assert(removeBtn && removeBtn.dataset.pkeySubject === 'pub:org.other', 'Remove button carries publisher B subject');
  const beforeRemove = frames.length;
  removeBtn.click();
  const clearFrames = frames.slice(beforeRemove).filter(f => f.type === 'plugin_key_clear');
  assert(clearFrames.length === 1 && clearFrames[0].plugin_key.plugin === 'org.example.sub' &&
    clearFrames[0].plugin_key.key === 'api_key' && clearFrames[0].plugin_key.expect_subject === 'pub:org.other',
    'Remove sends plugin_key_clear bound to pub:org.other: ' + JSON.stringify(clearFrames));

  renderPlugins();
  const keyBAfterRemove = st.querySelector('[data-pkey-input][data-pkey-plugin="org.example.sub"][data-pkey-key="api_key"]');
  assert(keyBAfterRemove.value === '', 'Remove cleared publisher B pasted-key draft across redraw: ' + JSON.stringify(keyBAfterRemove.value));

  const beforeSaveNoKey = frames.length;
  const saveAfterRemove = st.querySelector('[data-save="plugin:org.example.sub"]');
  assert(saveAfterRemove && !saveAfterRemove.disabled, 'Save enabled before post-Remove save');
  saveAfterRemove.click();
  assert(frames.slice(beforeSaveNoKey).filter(f => f.type === 'plugin_key_set').length === 0,
    'Save after Remove sends no stale plugin_key_set: ' + JSON.stringify(frames.slice(beforeSaveNoKey)));
  const noKeyCfg = frames.slice(beforeSaveNoKey).find(f => f.type === 'config_set');
  assert(noKeyCfg && acceptSettingsConfig(noKeyCfg.request_id), 'post-Remove Save ack correlated');
  renderPlugins();

  // 4. Pasting a fresh key for publisher B and clicking Save sends plugin_key_set
  //    bound to expect_subject='pub:org.other', followed by config_set carrying
  //    plugins.expect_subject.org.example.sub='pub:org.other'.
  const keyB2 = st.querySelector('[data-pkey-input][data-pkey-plugin="org.example.sub"][data-pkey-key="api_key"]');
  keyB2.value = 'sk-fresh-B';
  keyB2.dispatchEvent(new Event('input', { bubbles: true }));
  const beforeKeySave = frames.length;
  const saveFreshKey = st.querySelector('[data-save="plugin:org.example.sub"]');
  assert(saveFreshKey && !saveFreshKey.disabled, 'Save re-enabled after post-Remove ack redraw');
  saveFreshKey.click();
  const setKeyFrames = frames.slice(beforeKeySave).filter(f => f.type === 'plugin_key_set');
  assert(setKeyFrames.length === 1 && setKeyFrames[0].plugin_key.secret === 'sk-fresh-B' &&
    setKeyFrames[0].plugin_key.expect_subject === 'pub:org.other',
    'plugin_key_set carries expect_subject=pub:org.other: ' + JSON.stringify(setKeyFrames));
  assert(st.querySelector('[data-pkey-input][data-pkey-plugin="org.example.sub"][data-pkey-key="api_key"]').value === '',
    'Save cleared pasted key input immediately and marked clean');
  assert(acceptSettingsConfig(setKeyFrames[0].request_id), 'plugin_key_set ack correlated');
  const followCfg = frames.slice(beforeKeySave).find(f => f.type === 'config_set');
  const followPayload = cfgPayload(followCfg, 'follow-up settings Save');
  assert(followPayload['plugins.expect_subject.org.example.sub'] === 'pub:org.other',
    'follow-up settings config_set carries plugins.expect_subject: ' + JSON.stringify(followCfg));
  assert(acceptSettingsConfig(followCfg.request_id), 'follow-up settings ack correlated');
  renderPlugins();

  // 5. Ticking KV grant on publisher B's card and saving sends config_set with
  //    plugins.expect_subject.org.example.sub='pub:org.other' and kv=true.
  const kvB2 = st.querySelector('[data-grant-plugin="org.example.sub"][data-grant-field="kv"]');
  kvB2.checked = true;
  kvB2.dispatchEvent(new Event('change', { bubbles: true }));
  const beforeGrantSave = frames.length;
  const saveGrant = st.querySelector('[data-save="grants:org.example.sub"]');
  assert(saveGrant && !saveGrant.disabled, 'grant Save re-enabled after follow-up settings ack redraw');
  saveGrant.click();
  const grantFrame = frames.slice(beforeGrantSave).find(f => f.type === 'config_set');
  const grantPayload = cfgPayload(grantFrame, 'grant Save');
  assert(grantPayload['plugins.expect_subject.org.example.sub'] === 'pub:org.other' &&
    grantPayload['plugins.grants.org.example.sub.kv'] === true,
    'grant Save carries plugins.expect_subject and chosen kv checkbox: ' + JSON.stringify(grantFrame));
  S.config = pluginCard({ publisherID: 'org.other', withheldReason: '', kv: true, keyKept: true });
  assert(acceptSettingsConfig(grantFrame.request_id), 'grant Save ack correlated');
  renderPlugins();
  assert(st.querySelector('[data-grants-withheld="org.example.sub"]') === null, 'WithheldReason clears once host clears it');

  // 5b. Unsigned T0 package-hash swap (t0:hash1 -> t0:hash2) must likewise drop
  //     dirty setting, grant, pasted-key, and orphan forget drafts, and Save
  //     must emit NO stale clear for legacy_opt.
  S.config = pluginCard({ tier: 'T0', packageHash: 'sha256:hash1', kv: false, keyKept: false });
  renderPlugins();
  const kvT1 = st.querySelector('[data-grant-plugin="org.example.sub"][data-grant-field="kv"]');
  assert(kvT1 && kvT1.dataset.grantSubject === 't0:sha256:hash1', 'T0 hash1 grant carries t0 subject');
  kvT1.checked = true;
  kvT1.dispatchEvent(new Event('change', { bubbles: true }));
  const modelT1 = st.querySelector('[data-pset-plugin="org.example.sub"][data-pset-key="model"]');
  modelT1.value = 'draft-hash1';
  modelT1.dispatchEvent(new Event('input', { bubbles: true }));
  const keyT1 = st.querySelector('[data-pkey-input][data-pkey-plugin="org.example.sub"][data-pkey-key="api_key"]');
  keyT1.value = 'sk-hash1';
  keyT1.dispatchEvent(new Event('input', { bubbles: true }));
  const forgetT1 = st.querySelector('[data-pset-plugin="org.example.sub"][data-pset-key="legacy_opt"][data-pset-type="forget"]');
  assert(forgetT1 && forgetT1.dataset.psetSubject === 't0:sha256:hash1', 'T0 hash1 orphan forget carries t0 subject');
  forgetT1.checked = true;
  forgetT1.dispatchEvent(new Event('change', { bubbles: true }));

  S.config = pluginCard({ tier: 'T0', packageHash: 'sha256:hash2', kv: false, keyKept: false });
  renderPlugins();
  assert(st.querySelector('[data-grant-plugin="org.example.sub"][data-grant-field="kv"]').checked === false, 'T0 hash2 dropped hash1 grant draft');
  assert(st.querySelector('[data-pset-plugin="org.example.sub"][data-pset-key="model"]').value === '', 'T0 hash2 dropped hash1 setting draft');
  assert(st.querySelector('[data-pkey-input][data-pkey-plugin="org.example.sub"][data-pkey-key="api_key"]').value === '', 'T0 hash2 dropped hash1 pasted-key draft');
  const forgetT2 = st.querySelector('[data-pset-plugin="org.example.sub"][data-pset-key="legacy_opt"][data-pset-type="forget"]');
  assert(forgetT2 && forgetT2.dataset.psetSubject === 't0:sha256:hash2' && !forgetT2.checked, 'T0 hash2 dropped hash1 orphan forget draft');

  const beforeT2Save = frames.length;
  const saveT2 = st.querySelector('[data-save="plugin:org.example.sub"]');
  assert(saveT2 && !saveT2.disabled, 'Save enabled on T0 hash2 card');
  saveT2.click();
  const t2Cfg = frames.slice(beforeT2Save).find(f => f.type === 'config_set');
  const t2Payload = cfgPayload(t2Cfg, 'Save on T0 hash2');
  assert(!('plugins.settings.org.example.sub.legacy_opt' in t2Payload) &&
    t2Payload['plugins.expect_subject.org.example.sub'] === 't0:sha256:hash2',
    'Save on T0 hash2 emits expect_subject=t0:sha256:hash2 and no stale orphan clear: ' + JSON.stringify(t2Cfg));
  assert(acceptSettingsConfig(t2Cfg.request_id), 'T0 hash2 Save ack correlated');
  renderPlugins();

  // 6. Set-aside stored row renders prior publisher, reason, counts, and dedicated confirm text.
  S.config = {
    secrets_ok: true,
    plugins: {
      autoload: 'T1',
      stored: [{
        id: 'org.example.sub@setaside-abc123',
        set_aside: true,
        for_plugin: 'org.example.sub',
        prior_publisher: 'org.example',
        reason: 'publisher changed (org.example -> org.other)',
        memories: 1,
        keys: 2,
        files: 1,
        models: 1,
        settings: 1,
      }],
    },
  };
  renderPlugins();
  const saRow = st.querySelector('[data-stored="org.example.sub@setaside-abc123"]');
  assert(saRow && saRow.textContent.includes('set aside from publisher org.example for org.example.sub') &&
    saRow.textContent.includes('publisher changed (org.example -> org.other)') &&
    saRow.textContent.includes('1 memory and 2 keys, 1 private file, 1 model file, 1 saved setting'),
    'set-aside row renders publisher, reason, and counts: ' + (saRow && saRow.textContent));

  const asked = [];
  window.confirm = q => { asked.push(q); return true; };
  const beforeSaRm = frames.length;
  saRow.querySelector('[data-stored-remove]').click();
  assert(asked.length === 1 && asked[0].includes('Remove set-aside data org.example.sub@setaside-abc123 left behind for org.example.sub?'),
    'set-aside confirm prompt names set-aside bundle and target plugin: ' + JSON.stringify(asked));
  const rmFrame = frames.slice(beforeSaRm).find(f => f.type === 'plugin' && f.plugin.action === 'remove_stored');
  assert(rmFrame && rmFrame.plugin.id === 'org.example.sub@setaside-abc123',
    'set-aside removal sends remove_stored for exact bucket id: ' + JSON.stringify(rmFrame));
});
</script>`
	modules := map[string][]byte{
		"/state.js": []byte(`export const S = { stats: { name: 'Willow' }, providers: [], tools: [], config: null, providersLoaded: false };`),
		"/ws.js":    []byte(`export const frames = []; export function send(f) { f.request_id='req-'+(frames.length+1); frames.push(f); return f.request_id; } export function wsReady() { return true; } export function query(n, e) { return send(Object.assign({ type: 'query', query: n }, e || {})); }`),
	}
	runPageInEngines(t, page, modules)
}
