package dashboard

import "testing"

func TestClaudeFormatNoticeFollowsTheAffectedProvider(t *testing.T) {
	const page = substratePageMarkup + `<script type="module">
import { S } from './state.js';
import { frames } from './ws.js';
import { renderSettings } from './views/settings.js';
import { assert, run } from './__harness.js';
run(() => {
  S.identityExists = true; S.providersLoaded = true;
  S.providers = ['Configured Claude', 'Other'].map(name => ({ name, chat:true, api_type:'anthropic', endpoint:'https://fixture.invalid', models:['m'], default_model:'m' }));
  S.config = {llm:{provider:'Configured Claude',model:'m',resolved_provider:'Configured Claude',resolved_model:'m'}};
  renderSettings(); S.settingsSection('providers'); S.requestSettingsSection();
  const row = i => document.querySelector('[data-prov-row="'+i+'"]').innerText;
  for (const fields of [['billing_text','header_user-agent'],['header_user-agent'],['billing_text'],[]]) {
    S.providers = [{...S.providers[0], differing_format_options:fields},S.providers[1]];
    renderSettings();
    assert(!row(1).includes('Requests use the configured'), 'another entry got the notice');
    if (fields.length) {
      const plural = fields.length===2;
      assert(row(0).includes('Requests use the configured '+(plural?'formats':'format')+' for '+fields.join(' and ')+'.'), 'missing names: '+row(0));
      assert(row(0).includes(plural?'The stored values for these fields differ.':'The stored value for this field differs.'),'missing mismatch');
      assert(row(0).includes('edit client_version or credential_option_formats in providers.json.'),'missing correction');
    } else assert(!row(0).includes('Requests use the configured'),'notice survived correction');
  }
  assert(!frames.some(f=>['provider_set','provider_remove','config_set'].includes(f.type)), 'opening provider settings sent a write');
});
</script>`
	runPageInEngines(t, page, substrateModules(t))
}
