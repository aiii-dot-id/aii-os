package dashboard

import "testing"

func TestAnEqualReadbackDoesNotRetireABackupDraft(t *testing.T) {
	page := substratePageMarkup + `<script type="module">
import { S } from './state.js';
import { frames } from './ws.js';
import { renderSettings } from './views/settings.js';
import * as backup from './views/backups.js';
import { assert, run } from './__harness.js';
run(() => {
  const el = id => document.getElementById(id);
  // Make a backup now: on the same page, visible and enabled while backups
  // are on, and it neither reads nor writes the days to keep.
  const away = () => el('bk-take');
  const focusName = () => { const a = document.activeElement; return !a ? 'nothing' : a.id ? '#' + a.id : a.tagName; };
  const stillAway = after => assert(away() && document.activeElement === away() && document.activeElement !== el('bk-keep'),
    'setup: after ' + after + ' focus is on ' + focusName() + ', not on Make a backup now: the readbacks would be held by focus, not by the draft');
  const unsaved = () => { const note = el('bk-draft'); return note ? (note.hidden ? 'hidden' : 'shown') : 'absent'; };
  S.view='settings'; S.identityExists=true; S.providersLoaded=true; S.config={llm:{}};
  const view = {enabled:true,backup_keep:8,secrets_ok:true,export_ok:true,snapshots:[]};
  backup.applyBackups({action:'status',view});
  renderSettings(); S.settingsSection('backups'); S.requestSettingsSection(); renderSettings();
  const keep = el('bk-keep');
  assert(keep && keep.value==='8','the days to keep are not drawn from the host: ' + (keep && keep.value));
  assert(away() && !away().disabled, 'setup: Make a backup now is not drawn as a control that can take focus');
  keep.focus(); keep.value='14'; keep.dispatchEvent(new Event('input',{bubbles:true}));
  away().focus();
  stillAway('leaving the field');
  backup.applyBackups({action:'status',view:{...view,backup_keep:14}});
  stillAway('the equal readback of 14');
  assert(el('bk-keep').value==='14','an equal readback did not show 14: ' + el('bk-keep').value);
  backup.applyBackups({action:'status',view:{...view,backup_keep:30}});
  stillAway('the readback of 30');
  assert(el('bk-keep').value==='14' && unsaved()==='shown','CONTROL equal-readback-backup-draft: after a readback equal to the draft and a later readback of 30, the field shows ' + el('bk-keep').value + ' (the person typed 14) and the unsaved note is ' + unsaved());
  // The form's own way to retire the draft: its Save, and that Save's
  // acknowledgement, verified against what the host now holds.
  const before = frames.length;
  el('bk-save').click();
  stillAway('Save');
  const sent = frames.slice(before).filter(f => f.type === 'config_set').at(-1);
  assert(sent && sent.config['maintenance.backup_keep'] === 14, 'Save did not send the draft: ' + JSON.stringify(sent));
  S.config.maintenance = { enabled: true, backup_keep: 14 };
  assert(backup.acceptBackupPreferences(sent.request_id), 'the matching acknowledgement was not taken');
  stillAway('the acknowledgement');
  const said = document.querySelector('[data-said="keep"]');
  assert(said && said.classList.contains('good') && unsaved()==='hidden', 'the acknowledgement did not retire the draft as a verified save: the result says "' + (said ? said.textContent : '') + '" (' + (said ? said.className : 'absent') + ') and the unsaved note is ' + unsaved());
  backup.applyBackups({action:'status',view:{...view,backup_keep:40}});
  stillAway('the later readback of 40');
  assert(el('bk-keep').value==='40','an acknowledged draft still hid a later readback: the field shows ' + el('bk-keep').value);
});
</script>`
	runPageInEngines(t, page, settingsDraftModules(t))
}

func TestAnEqualReadbackDoesNotRetireASettingsDraft(t *testing.T) {
	page := substratePageMarkup + `<script type="module">
import { S } from './state.js';
import { frames } from './ws.js';
import { renderSettings, acceptSettingsConfig } from './views/settings.js';
import { assert, run } from './__harness.js';
run(() => {
  const el = id => document.getElementById(id);
  // Add a provider: on the same page, visible, and it neither reads nor
  // writes the model field. The provider menu is not used: a provider change
  // clears the model field.
  const away = () => el('pv-open-new');
  const focusName = () => { const a = document.activeElement; return !a ? 'nothing' : a.id ? '#' + a.id : a.tagName; };
  const stillAway = after => assert(away() && document.activeElement === away() && document.activeElement !== el('cfg-model'),
    'setup: after ' + after + ' focus is on ' + focusName() + ', not on Add a provider: the readbacks would be held by focus, not by the draft');
  const unsaved = () => { const note = document.querySelector('[data-settings-draft]'); return note ? (note.hidden ? 'hidden' : 'shown') : 'absent'; };
  S.identityExists = true;
  S.view = 'settings';
  S.providersLoaded = true;
  S.providers = [{ name: 'fixture', default: true, models: ['base', 'draft'], chat: true }];
  S.config = { llm: { provider: 'fixture', model: 'base', resolved_provider: 'fixture', resolved_model: 'base', timeout_seconds: 120, probe_timeout_seconds: 20 },
    prompt: { max_tokens: 1000, recent_turns: 5 }, dashboard: { host: '127.0.0.1', port: 8180, tls: false } };
  renderSettings();
  const model = el('cfg-model');
  assert(model && model.value === 'base', 'the model is not drawn from the host: ' + (model && model.value));
  assert(away() && !away().disabled, 'setup: Add a provider is not drawn as a control that can take focus');
  model.focus(); model.value = 'person-draft'; model.dispatchEvent(new Event('input', { bubbles: true }));
  away().focus();
  stillAway('leaving the field');
  S.config.llm.model = 'person-draft';
  renderSettings();
  stillAway('the equal readback');
  assert(el('cfg-model').value === 'person-draft', 'an equal readback did not show the draft: ' + el('cfg-model').value);
  S.config.llm.model = 'other-client';
  renderSettings();
  stillAway('the readback of other-client');
  assert(el('cfg-model').value === 'person-draft' && unsaved() === 'shown', 'CONTROL equal-readback-draft: after a readback equal to the draft and a later readback of other-client, the field shows ' + el('cfg-model').value + ' (the person typed person-draft) and the unsaved notice is ' + unsaved());
  // The form's own way to retire the draft: its Save, and that Save's
  // acknowledgement. acceptSettingsConfig also takes an acknowledgement it
  // could not verify, and that one keeps the draft: only a good result with
  // the unsaved notice gone counts.
  const before = frames.length;
  document.querySelector('[data-save="llm"]').click();
  stillAway('Save');
  const sent = frames.slice(before).filter(f => f.type === 'config_set').at(-1);
  assert(sent && sent.config['llm.model'] === 'person-draft', 'Save did not send the draft: ' + JSON.stringify(sent));
  S.config.llm.model = 'person-draft';
  assert(acceptSettingsConfig(sent.request_id), 'the matching acknowledgement was not taken');
  renderSettings();
  stillAway('the acknowledgement');
  const said = document.querySelector('[data-said="llm"]');
  assert(said && said.classList.contains('good') && unsaved() === 'hidden', 'the acknowledgement did not retire the draft as a verified save: the result says "' + (said ? said.textContent : '') + '" (' + (said ? said.className : 'absent') + ') and the unsaved notice is ' + unsaved());
  S.config.llm.model = 'later-host';
  renderSettings();
  stillAway('the later readback');
  assert(el('cfg-model').value === 'later-host', 'an acknowledged draft still hid a later readback: the field shows ' + el('cfg-model').value);
});
</script>`
	runPageInEngines(t, page, settingsDraftModules(t))
}

func TestADelayedAcknowledgementKeepsTheNewerIntent(t *testing.T) {
	page := substratePageMarkup + `<script type="module">
import { S } from './state.js';
import { frames } from './ws.js';
import { renderSettings, acceptSettingsConfig } from './views/settings.js';
import { assert, run } from './__harness.js';
run(() => {
  const el = id => document.getElementById(id);
  const away = () => el('pv-open-new');
  const focusName = () => { const a = document.activeElement; return !a ? 'nothing' : a.id ? '#' + a.id : a.tagName; };
  const stillAway = after => assert(away() && document.activeElement === away() && document.activeElement !== el('cfg-model'),
    'setup: after ' + after + ' focus is on ' + focusName() + ', not on Add a provider: the readbacks would be held by focus, not by the draft');
  const unsaved = () => { const note = document.querySelector('[data-settings-draft]'); return note ? (note.hidden ? 'hidden' : 'shown') : 'absent'; };
  const type = value => { const m = el('cfg-model'); m.focus(); m.value = value; m.dispatchEvent(new Event('input', { bubbles: true })); away().focus(); };
  S.identityExists = true;
  S.view = 'settings';
  S.providersLoaded = true;
  S.providers = [{ name: 'fixture', default: true, models: ['base', 'draft'], chat: true }];
  S.config = { llm: { provider: 'fixture', model: 'base', resolved_provider: 'fixture', resolved_model: 'base', timeout_seconds: 120, probe_timeout_seconds: 20 },
    prompt: { max_tokens: 1000, recent_turns: 5 }, dashboard: { host: '127.0.0.1', port: 8180, tls: false } };
  renderSettings();
  assert(el('cfg-model') && el('cfg-model').value === 'base', 'the model is not drawn from the host: ' + (el('cfg-model') && el('cfg-model').value));
  assert(away() && !away().disabled, 'setup: Add a provider is not drawn as a control that can take focus');
  type('draft');
  stillAway('leaving the field');
  const before = frames.length;
  document.querySelector('[data-save="llm"]').click();
  stillAway('Save');
  const sent = frames.slice(before).filter(f => f.type === 'config_set').at(-1);
  assert(sent && sent.config['llm.model'] === 'draft', 'Save did not send draft: ' + JSON.stringify(sent));
  type('base');
  stillAway('putting the field back to base');
  renderSettings();
  stillAway('the readback equal to base');
  assert(el('cfg-model').value === 'base', 'the readback equal to base did not show base: ' + el('cfg-model').value);
  S.config.llm.model = 'draft'; S.config.llm.resolved_model = 'draft';
  renderSettings();
  stillAway('the readback of draft');
  assert(acceptSettingsConfig(sent.request_id), 'the matching acknowledgement was not taken');
  renderSettings();
  stillAway('the acknowledgement of draft');
  // The acknowledgement must be the verified one: a matching reply whose saved
  // value does not verify also returns true, keeps every edit and draws bad.
  const said = document.querySelector('[data-said="llm"]');
  assert(said && said.classList.contains('good'), 'setup: the acknowledgement of draft is not a verified save: the result says "' + (said ? said.textContent : '') + '" (' + (said ? said.className : 'absent') + ')');
  assert(el('cfg-model').value === 'base' && unsaved() === 'shown', 'CONTROL delayed-ack-newer-intent: after the person put the field back to base and the host acknowledged the earlier Save of draft, the field shows ' + el('cfg-model').value + ' and the unsaved notice is ' + unsaved() + ': the acknowledgement of draft retired the newer intent');
});
</script>`
	runPageInEngines(t, page, settingsDraftModules(t))
}
