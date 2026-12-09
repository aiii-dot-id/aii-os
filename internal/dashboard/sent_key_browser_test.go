package dashboard

import "testing"

func TestAnAcceptedKeySendLeavesNoKeyOnThePluginCard(t *testing.T) {
	page := formRecoveryMarkup + `<script type="module">
import {S} from '/state.js';import {frames,connected} from '/ws.js';import {renderPlugins} from '/views/plugins.js';
import {acceptSettingsConfig} from '/views/settings.js';import {run} from '/__harness.js';
run(assert=>{` + pluginFormSetup + `
 type(key(),'dummy-sent-key');key().focus();connected(false);save().click();
 assert(frames.length===0&&key().value==='dummy-sent-key','a send with no request lost the unsent key');
 connected(true);key().focus();save().click();
 const sent=frames.at(-1);
 assert(sent&&sent.type==='plugin_key_set'&&sent.plugin_key.secret==='dummy-sent-key','the key was not sent: '+JSON.stringify(sent));
 renderPlugins();
 assert(key().value==='','CONTROL plugin-focused: an accepted send left the key on the card across a redraw while the field had focus');
 type(key(),'dummy-newer-key');
 S.config.plugins.installed[0].settings[1].key_kept=true;
 assert(acceptSettingsConfig(sent.request_id),'the key reply was not claimed');
 renderPlugins();
 assert(key().value==='dummy-newer-key','the reply discarded a newer key typed after the send');
 type(key(),'');renderPlugins();
 const cfg=frames.filter(f=>f.type==='config_set').at(-1);
 if(cfg)acceptSettingsConfig(cfg.request_id);
 renderPlugins();
 assert(key().value==='','CONTROL plugin-reply: a later reply put the sent key back on the card');
});</script>`
	runPageInEngines(t, page, formRecoveryModules())
}

const speechSentKeyPage = substratePageMarkup + `<script type="module">
import { S } from './state.js';
import { frames } from './ws.js';
import { renderSettings, acceptSettingsConfig } from './views/settings.js';
import { assert, run } from './__harness.js';
run(() => {
  const id = 'id.aiii.voice';
  S.go = () => {};
  S.identityExists = true; S.providersLoaded = true; S.providers = [];
  S.config = {
    secrets_ok: true,
    llm: { provider: 'OpenAI', model: 'gpt', resolved_provider: 'OpenAI', resolved_model: 'gpt', timeout_seconds: 120 },
    plugins: { installed: [{ id, settings: [{ key: 'api_key', type: 'secret', key_kept: false }] }] },
    speech: {
      stt: { provider: id, plugin: true, default: true },
      tts: { provider: id, plugin: true, default: true },
      services: [{ name: id, title: 'AII Voice', plugin: true, added: true, speech: { stt: {}, tts: {} },
        settings: [{ key: 'api_key', type: 'secret', title: 'Vendor key', scope: 'hearing', key_host: 'api.voice.test:443' }] }],
    },
  };
  renderSettings();
  S.settingsSection('speech'); S.requestSettingsSection(); renderSettings();
  const paste = () => document.querySelector('#sp-engine-settings-stt [data-pkey-input][data-pkey-key="api_key"]');
  assert(paste(), 'the Speech card offers no place to paste the key');
  paste().value = 'dummy-voice-key';
  paste().dispatchEvent(new Event('input'));
  paste().focus();
  const before = frames.length;
  document.querySelector('[data-save="speech"]').click();
  const k = frames.slice(before).find(f => f.type === 'plugin_key_set');
  assert(k && k.plugin_key.secret === 'dummy-voice-key', 'the Speech Save did not send the key: ' + JSON.stringify(frames.slice(before)));
  renderSettings();
  assert(paste().value === '', 'CONTROL speech-focused: an accepted send left the key on the Speech card across a redraw while the field had focus');
  S.config.plugins.installed[0].settings[0].key_kept = true;
  assert(acceptSettingsConfig(k.request_id), 'the key reply was not claimed');
  renderSettings();
  assert(paste().value === '', 'CONTROL speech-reply: a later reply put the sent key back on the Speech card');
});
</script>`

func TestAnAcceptedKeySendLeavesNoKeyOnTheSpeechCard(t *testing.T) {
	runPageInEngines(t, speechSentKeyPage, substrateModules(t))
}
