package dashboard

import (
	"strings"
	"testing"
)

const speechSettingsFocusJS = `
import { report, until } from '/__harness.js';
import { S } from '/state.js';
const MODE = 'MODE_NAME';
const $ = id => document.getElementById(id);
const sockets = window.__sockets;
const say = f => sockets[0].say(f);
const settled = () => new Promise(r => requestAnimationFrame(() => requestAnimationFrame(r)));
const named = el => !el ? 'null' : el === document.body ? 'BODY' : el.tagName + (el.id ? '#' + el.id : '');
const shown = el => !!el && el.getClientRects().length > 0;
const stats = { born: true, name: 'Ivy', version: 'test', build: 'test', ledger_seq: 7, lifetime_ticks: 1, belief_count: 0, intention_count: 0, experience_count: 0, reflection_count: 0, voice_state: 'cloud', voice_source: 'Cloud speech — Acme · listen-1' };
const config = { llm: { provider: 'P', model: 'm', resolved_provider: 'P', resolved_model: 'm', timeout_seconds: 120 }, speech: {}, prompt: {}, witness: {}, logs: {}, agency: {}, plugins: {}, updates: {}, restart_required: [], dashboard: {} };
const providers = [{ name: 'P', default: true, status: 'ok', models: ['m'], default_model: 'm' }];

// The held sheet: its link is kept out of the page until release().
const HELD = 'views/settings/voice.css';
const realBefore = Element.prototype.before, realAppend = Element.prototype.append;
let held = null;
const holding = ns => ns.length === 1 && ns[0] instanceof HTMLLinkElement && (ns[0].getAttribute('href') || '').endsWith(HELD);
function hold() {
  Element.prototype.before = function (...ns) { if (holding(ns)) { held = () => realBefore.call(this, ns[0]); return; } return realBefore.apply(this, ns); };
  Element.prototype.append = function (...ns) { if (holding(ns)) { held = () => realAppend.call(this, ns[0]); return; } return realAppend.apply(this, ns); };
}
function release() { Element.prototype.before = realBefore; Element.prototype.append = realAppend; held(); }

function press() {
  $('mic-more').click();
  if ($('mic-menu').hidden) throw new Error('the microphone menu did not open');
  $('mic-settings').click();
}

// A SETUP failure says the rig did not reach the state the check is about; only a
// FOCUS failure says what the person meets.
const setup = what => report('FAIL: SETUP: ' + what);
const focus = what => report('FAIL: FOCUS: ' + what + ' (view ' + S.view + ', hasFocus=' + document.hasFocus() + ')');

async function run() {
  await until(() => sockets.length > 0);
  sockets[0].open();
  say({ type: 'status', stats }); say({ type: 'config', config }); say({ type: 'providers', providers });
  S.go('chat');
  await until(() => S.view === 'chat' && shown($('mic-more')));
  if (!shown($('mic-more'))) return setup('the microphone menu is not drawn');

  if (MODE === 'loaded' || MODE === 'replaced' || MODE === 'moved') {
    await S.settingsIn();
    await until(() => !S.settingsHeld());
    if (S.settingsHeld()) return setup('Settings did not come in');
    press();
    if (!$('mic-menu').hidden || S.view !== 'settings') return setup('the press did not open Settings (menu ' + ($('mic-menu').hidden ? 'closed' : 'open') + ', view ' + S.view + ')');
    if (MODE === 'replaced') {
      // A redraw replaces the field before focus is given: the field then on the page takes it.
      const old = $('sp-provider-stt');
      if (!old) return setup('the Speech page has no service field to replace after the press');
      old.replaceWith(old.cloneNode(true));
      if ($('sp-provider-stt') === old || old.isConnected) return setup('the field was not replaced');
    }
    let other = null;
    if (MODE === 'moved') {
      // The person moves focus to another control before focus is given: it stays there.
      await new Promise(r => requestAnimationFrame(r));
      other = $('sp-provider-tts');
      if (!other) return setup('the Speech page has no second service field');
      other.focus();
      if (document.activeElement !== other) return setup('focus could not be put on ' + named(other) + ': ' + named(document.activeElement));
    }
    await settled();
    if (MODE === 'moved') {
      if (document.activeElement !== other) return focus('focus the person moved to ' + named(other) + ' was taken to ' + named(document.activeElement));
      return report('OK');
    }
    const field = $('sp-provider-stt');
    if (!field) return setup('the Speech page has no service field after the press');
    if (document.activeElement !== field) return focus('from the conversation, Speech settings left focus on ' + named(document.activeElement) + ', not the field on the page');
    return report('OK');
  }

  // held and held-left: Settings' module in, one of its sheets out.
  hold();
  const coming = S.settingsIn();
  await until(() => held && typeof S.renderUpdate === 'function', 6000);
  if (!held) return setup('the rig did not hold ' + HELD + ': Settings asked for it some other way');
  if (typeof S.renderUpdate !== 'function') return setup('Settings\' module did not come in while its sheet was held');
  if (!S.settingsHeld()) return setup('Settings was not held while ' + HELD + ' was out');
  press();
  if (!$('mic-menu').hidden || S.view !== 'settings') return setup('the press was not taken while the sheet was held (menu ' + ($('mic-menu').hidden ? 'closed' : 'open') + ', view ' + S.view + ')');
  if ($('sp-provider-stt')) return setup('the rig did not hold Settings: the field was drawn before the sheet came');
  let before = null;
  if (MODE === 'held-left') {
    S.go('chat');
    await until(() => S.view === 'chat' && shown($('msg-input')));
    if (S.view !== 'chat') return setup('the person could not go back to the conversation: view ' + S.view);
    $('msg-input').focus();
    before = document.activeElement;
    if (before !== $('msg-input')) return setup('focus could not be put in the reply box: ' + named(before));
  }
  release();
  await coming;
  await until(() => !S.settingsHeld());
  if (S.settingsHeld()) return setup('Settings did not come in after the release');
  await settled();
  if (MODE === 'held-left') {
    if (S.view !== 'chat') return focus('the late draw took the person back to Settings');
    if (document.activeElement !== before) return focus('the late draw moved focus from the reply box to ' + named(document.activeElement));
    // A later visit to Speech that asks for no focus is not given the old request.
    location.hash = '#/settings/voice';
    await until(() => S.view === 'settings' && $('sp-provider-stt'));
    if (!$('sp-provider-stt')) return setup('the later visit did not draw the Speech page (view ' + S.view + ')');
    await settled();
    if (document.activeElement === $('sp-provider-stt')) return focus('a later visit to Speech with no focus request was given the request the person left');
    return report('OK');
  }
  const field = $('sp-provider-stt');
  if (!field) return setup('the Speech page has no service field after the sheet came (view ' + S.view + ')');
  if (document.activeElement !== field) return focus('pressed while Settings loaded, Speech settings left focus on ' + named(document.activeElement) + ', not ' + named(field));
  report('OK');
}
run().catch(e => setup('the run stopped: ' + ((e && e.message) || e)));
`

func speechSettingsFocusPage(t *testing.T, mode string) {
	t.Helper()
	page, modules, headers := shippedPageRig(t, strings.Replace(speechSettingsFocusJS, "MODE_NAME", mode, 1))
	runPageInEnginesAtSizeWithHeaders(t, page, modules, headers, 1280, 900)
}

func TestSpeechSettingsFromTheConversationFocusesTheServiceField(t *testing.T) {
	for _, mode := range []string{"loaded", "replaced", "moved"} {
		t.Run(mode, func(t *testing.T) { speechSettingsFocusPage(t, mode) })
	}
}

func TestSpeechSettingsPressedWhileSettingsLoadsKeepsItsFocusRequest(t *testing.T) {
	for _, mode := range []string{"held", "held-left"} {
		t.Run(mode, func(t *testing.T) { speechSettingsFocusPage(t, mode) })
	}
}
