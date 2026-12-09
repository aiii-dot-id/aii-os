//go:build !windows

package dashboard

import (
	"strings"
	"testing"
)

func TestTheRestorePageSaysWhatCameBackAndInstallsTheOfferedReleaseInOnePress(t *testing.T) {
	page := `<!doctype html>
<div id="fb-result"></div>
<script type="module">
import { frames } from './ws.js';
import { S } from './state.js';
import { applyRestoreNew, portableSummary, wireInstallOffered } from './firstboot-restore.js';
import { assert, run } from './__harness.js';
run(() => {
  const el = document.getElementById('fb-result');
  el.innerHTML = portableSummary({
    settings_applied: ['prompt.recent_turns', 'timezone'],
    settings_durability_warning: 'these settings took effect, but saving them durably to the folder could not be confirmed: sync dir: EIO',
    settings_refused: {
      'llm.retries': 'llm.retries: out of bounds',
      'llm.unknown_option': 'llm.unknown_option: unrecognized',
    },
    not_carried: ['plugins.grants', 'identity.key_path'],
    plugins: [
      { id: 'org.example.cat', version: '1.0.0', outcome: 'installed', waits_for_start: true },
      { id: 'org.example.new', version: '0.9.0', outcome: 'differs', offered_version: '1.0.0', offered_sha256: 'ab'.repeat(32) },
      { id: 'org.example.same', version: '2.0.0', outcome: 'differs', offered_version: '2.0.0', offered_sha256: 'cd'.repeat(32), same_version_diff: true },
      { id: 'org.example.gone', version: '1.0.0', outcome: 'not_restored', why: 'not_offered' },
    ],
  });
  wireInstallOffered(el);
  const text = el.textContent;
  assert(/2 settings came back/.test(text), 'the count of settings that came back: ' + text);
  assert(text.includes('these settings took effect, but saving them durably to the folder could not be confirmed: sync dir: EIO'), 'a post-replace durability fault is shown beside the applied settings');
  const refusedItems = [...el.querySelectorAll('li')];
  const retriesRow = refusedItems.find(li => li.querySelector('small')?.textContent === 'llm.retries');
  assert(retriesRow && retriesRow.textContent.includes('Retries after a network failure: llm.retries: out of bounds. Set it again in Settings → Technical → Turn and tool limits.'),
    'a refused known setting names its label, reason, page, and raw key: ' + (retriesRow ? retriesRow.textContent : text));
  const modelRow = refusedItems.find(li => li.textContent.includes('llm.unknown_option:'));
  assert(modelRow && modelRow.textContent === 'llm.unknown_option: llm.unknown_option: unrecognized. Set it again in Settings → Model.' && !modelRow.querySelector('small'),
    'a refused block-only setting falls back to its raw key and block page: ' + (modelRow ? modelRow.textContent : text));
  assert(text.includes('org.example.cat 1.0.0: it waits for you to press Start in Settings → Plugins and permissions.'), 'a native one waits for Start, and says where');
  assert(text.includes('org.example.same 2.0.0: The package offered now is not the one you had installed, though its version is the same.'), "the same version with other bytes is said in sev's sentence");
  assert(text.includes('Plugin permissions: give it again in Settings → Plugins and permissions.'), 'what the snapshot shows was set is named, with its page');
  assert(text.includes("The model's keys are never carried in a snapshot: give them in Settings → Model."), 'what a snapshot cannot tell is said in general words');
  assert(text.includes('org.example.gone 1.0.0: not_offered. Install it again in Settings → Plugins and permissions.'), 'a plugin that did not come back ends with its page');

  const btn = el.querySelector('[data-install-offered="org.example.new"]');
  assert(btn && btn.textContent === 'Install 1.0.0', 'the offered release has its own one-press button');

  // Disconnected: nothing is sent, and the press stays to be made again.
  window.__wsUp = false;
  btn.click();
  assert(frames.filter(f => f.type === 'plugin').length === 0 && !btn.disabled && /nothing was sent/.test(el.textContent),
    'A PRESS THAT SENT NOTHING LEFT THE BUTTON DISABLED, or did not say so');

  // Connected: one press, one install, held to the release the page showed.
  window.__wsUp = true;
  btn.click();
  let sent = frames.filter(f => f.type === 'plugin');
  assert(sent.length === 1, 'one press, one install: ' + JSON.stringify(frames));
  const p = sent[0].plugin;
  assert(p.action === 'install' && p.id === 'org.example.new' && p.target_version === '1.0.0' && p.target_sha256 === 'ab'.repeat(32),
    'THE INSTALL IS NOT HELD TO THE RELEASE THE PAGE SHOWED: ' + JSON.stringify(p));
  assert(p.version === undefined && p.sha256 === undefined,
    'THE LEGACY version/sha256 NAMES ARE STILL ON THE WIRE, and decode to an empty pair: ' + JSON.stringify(p));
  assert(btn.disabled && btn.textContent === 'Installing…' && !/nothing was sent/.test(el.textContent), 'the button waits once pressed');
  btn.click();
  assert(frames.filter(f => f.type === 'plugin').length === 1, 'a second press while waiting sends nothing more');

  // The host refuses (the offer changed since the page was drawn): said, and the press is back.
  assert(S.restoreInstallRefused(sent[0].request_id, 'plugins: org.example.new is offered at 1.1.0, and 1.0.0 was recorded'),
    'the refusal did not reach the press that asked');
  assert(!btn.disabled && btn.textContent === 'Install 1.0.0' && /Not installed: plugins: org.example.new is offered at 1.1.0/.test(el.textContent),
    'A REFUSAL WAS NOT SAID ON THE PAGE, or the press did not come back');

  // Sent, and the connection drops before the answer: not known, said, and the press is back.
  btn.click();
  assert(btn.disabled && frames.filter(f => f.type === 'plugin').length === 2, 'rig: the press was sent');
  S.restoreInstallLost();
  assert(!btn.disabled && btn.textContent === 'Install 1.0.0' && /whether it installed is not known/.test(el.textContent),
    'A PRESS WHOSE ANSWER WAS LOST STAYED WAITING, or did not say what is not known');

  // Pressed again and installed: said by the host's own reply to that request.
  btn.click();
  sent = frames.filter(f => f.type === 'plugin');
  assert(sent.length === 3, 'the press after the lost answer sent its own install');
  assert(!S.restoreInstallDone(sent[1].request_id), "the lost request's late reply is not this press's");
  // Transient read failure on a carried member names the unreadable member and says it stays pending.
  const errHTML = portableSummary({ read_errors: { 'plugins.json': 'input/output error' } });
  assert(errHTML.includes('plugins.json: input/output error') && errHTML.includes('retry on the next start'),
    'read_errors summary did not surface unreadable member or pending retry: ' + errHTML);
  assert(S.restoreInstallDone(sent[2].request_id) && btn.textContent === 'Installed', 'the installed reply is not shown on the press');

  // applyRestoreNew renders carried summaries through morphHTML/afterMorph without duplicating click handlers on repeat redraw.
  const doneReply = {
    action: 'restore',
    done: {
      restored_to: '9',
      portable: {
        settings_applied: ['timezone'],
        plugins: [{ id: 'org.example.morph', version: '0.9.0', outcome: 'differs', offered_version: '1.0.0', offered_sha256: 'ef'.repeat(32) }],
      },
    },
  };
  applyRestoreNew(doneReply);
  applyRestoreNew(doneReply);
  const openBtn = el.querySelector('[data-open-identity]');
  assert(openBtn && typeof openBtn.onclick === 'function', 'applyRestoreNew did not morph and wire the open-identity button');
  const morphBtn = el.querySelector('[data-install-offered="org.example.morph"]');
  assert(morphBtn && morphBtn.textContent === 'Install 1.0.0', 'applyRestoreNew did not morph the offered plugin button');
  morphBtn.click();
  const morphSent = frames.filter(f => f.type === 'plugin' && f.plugin && f.plugin.id === 'org.example.morph');
  assert(morphSent.length === 1 && morphSent[0].plugin.target_version === '1.0.0' && morphSent[0].plugin.target_sha256 === 'ef'.repeat(32),
    'repeat morph redraw must wire exactly one plugin install click handler: ' + JSON.stringify(morphSent));
  assert(morphSent[0].plugin.version === undefined && morphSent[0].plugin.sha256 === undefined,
    'THE LEGACY version/sha256 NAMES SURVIVED THE REDRAW: ' + JSON.stringify(morphSent));
});
</script>`
	modules := map[string][]byte{}
	data, err := staticFS.ReadFile("static/firstboot-restore.js")
	if err != nil {
		t.Fatal(err)
	}
	modules["/firstboot-restore.js"] = data
	modules["/state.js"] = []byte(`export const S = { providers: [] };`)
	modules["/util.js"] = utilStub(`export const $ = id => document.getElementById(id); export const esc = v => String(v ?? '').replace(/&/g,'&amp;').replace(/</g,'&lt;').replace(/"/g,'&quot;'); export const hueOf = () => 0; export const copyText = async () => true;`)
	modules["/ws.js"] = []byte(`export const frames = []; let n = 0; export function send(f) { if (window.__wsUp === false) return ''; f.request_id = 'req-' + (++n); frames.push(f); return f.request_id; } export function query() { return 'req-query'; }`)
	runPageInEngines(t, page, modules)
}

func TestBackupsRestoreConfirmationStatesSettingsAndPluginsStay(t *testing.T) {
	raw, err := staticFS.ReadFile("static/strings/settings-backups.js")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	const want = "This machine's settings and installed plugins stay as they are."
	if strings.Count(text, want) < 3 {
		t.Fatalf("settings-backups.js must state %q on restoreExplained, planAside, and restoreRestartingSays (found %d)", want, strings.Count(text, want))
	}
}
