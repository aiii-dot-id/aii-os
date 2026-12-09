package dashboard

import "testing"

const voiceSuspendedPlaybackHead = `<!doctype html>
<script type="module">
import { assert, run } from './__harness.js';
import { bindTransport, encodeStreamFrame, playbackForTest } from './voice.js';
const unheard = 'Their spoken reply was not played: this browser kept the page\'s sound off.';
const cutShort = 'Their spoken reply was cut short: this browser turned the page\'s sound off.';
const tick = () => new Promise(r => setTimeout(r, 20));
const pcm = n => new Int16Array(n).fill(1000);
function context(answer) {
  const ctx = { currentTime: 0, destination: {}, sources: [], sampleRate: 16000, state: 'suspended', answer, wake: null,
    resume() {
      if (ctx.answer === 'refused') return Promise.reject(new Error('NotAllowedError'));
      if (ctx.answer === 'granted') { ctx.state = 'running'; return Promise.resolve(); }
      return new Promise(resolve => { ctx.wake = () => { ctx.state = 'running'; resolve(); }; });
    },
    createBuffer(ch, frames, r) { return { duration: frames / r, numberOfChannels: ch, length: frames, getChannelData() { return new Float32Array(frames); } }; },
    createBufferSource() { const s = { onended: null, connect() {}, start(at) { s.startedAt = at; }, stop() { s.stopped = true; } }; ctx.sources.push(s); return s; },
    close() {} };
  return ctx;
}
// two settles each resume by hand, in the order the case chooses: one
// promise per call, on the same context.
function two() {
  const ctx = context('none');
  ctx.calls = [];
  ctx.resume = () => new Promise((resolve, reject) => {
    ctx.calls.push({ yes() { ctx.state = 'running'; resolve(); }, no() { reject(new Error('NotAllowedError')); } });
  });
  return ctx;
}
const sent = [];
bindTransport(() => {}, j => { if (j && j.voice && j.voice.action === 'playback') sent.push(j.voice.playback); });
const pb = playbackForTest();
let made = null;
pb.newContext = () => made;
const terminal = s => sent.filter(r => r.stream === s && r.terminal);
const toasts = () => window.__toasts || [];
run(async () => {
`

const voiceSuspendedPlaybackTail = `
});
</script>`

func suspendedPlaybackPage(body string) string {
	return voiceSuspendedPlaybackHead + body + voiceSuspendedPlaybackTail
}

func TestAReplyIntoASuspendedContextIsSaidUnheardAndNeverPlaysLaterInBrowser(t *testing.T) {
	modules := map[string][]byte{
		"/app.js": []byte("export function toast(m) { (window.__toasts = window.__toasts || []).push(m); }\n"),
	}
	for _, c := range []struct{ name, body string }{
		{"a refused resume", `
  made = context('refused'); pb.reset('vs-r');
  pb.feed(encodeStreamFrame(16000, 1, 1, 1, 0, pcm(1600), 5));
  pb.feed(encodeStreamFrame(16000, 1, 1, 2, 1600, pcm(1600), 5));
  await tick(); // the refusal settles; END has not come
  assert(terminal(5).length === 1 && terminal(5)[0].outcome === 'stopped' && terminal(5)[0].rendered === 0,
    'A REFUSED RESUME DOES NOT END THE REPLY BEFORE ITS END: ' + JSON.stringify(sent));
  assert(made.sources.every(s => s.stopped), 'A SOURCE OF THE REFUSED REPLY IS STILL QUEUED: ' + made.sources.filter(s => !s.stopped).length + ' of ' + made.sources.length);
  assert(toasts().filter(m => m === unheard).length === 1, 'THE PAGE DOES NOT SAY THE REPLY WAS NOT PLAYED: ' + JSON.stringify(toasts()));
  const before = made.sources.length;
  pb.feed(encodeStreamFrame(16000, 1, 3, 3, 3200, null, 5)); // its late END
  made.answer = 'granted'; pb.prime(); await tick(); // the next gesture
  assert(made.sources.length === before && made.sources.every(s => s.stopped), 'THE REFUSED REPLY PLAYS AFTER THE NEXT GESTURE');
  assert(terminal(5).length === 1 && toasts().filter(m => m === unheard).length === 1, 'the reply was receipted or said twice: ' + JSON.stringify(sent) + ' ' + JSON.stringify(toasts()));
`},
		{"a resume with no answer", `
  made = context('none'); pb.reset('vs-n');
  pb.feed(encodeStreamFrame(16000, 1, 1, 1, 0, pcm(1600), 6));
  pb.feed(encodeStreamFrame(16000, 1, 1, 2, 1600, pcm(1600), 6));
  await tick();
  assert(terminal(6).length === 0, 'rig: a resume with no answer ended the reply before its END');
  pb.feed(encodeStreamFrame(16000, 1, 3, 3, 3200, null, 6)); // END, the context still suspended
  await tick();
  assert(terminal(6).length === 1 && terminal(6)[0].outcome === 'stopped' && terminal(6)[0].rendered === 0,
    'A REPLY WHOSE END CAME WITH THE CONTEXT SUSPENDED IS NOT ENDED: ' + JSON.stringify(sent));
  assert(made.sources.every(s => s.stopped), 'A SOURCE OF THE UNHEARD REPLY IS STILL QUEUED');
  assert(toasts().filter(m => m === unheard).length === 1, 'THE PAGE DOES NOT SAY THE REPLY WAS NOT PLAYED: ' + JSON.stringify(toasts()));
  const before = made.sources.length;
  pb.prime(); if (made.wake) made.wake(); await tick(); // the next gesture answers at last
  assert(made.sources.length === before && made.sources.every(s => s.stopped), 'THE UNHEARD REPLY PLAYS AFTER THE NEXT GESTURE');
  assert(terminal(6).length === 1, 'the reply was receipted twice: ' + JSON.stringify(sent));
`},
		{"a resume that succeeds before the end", `
  made = context('none'); pb.reset('vs-g');
  pb.feed(encodeStreamFrame(16000, 1, 1, 1, 0, pcm(1600), 7));
  made.wake(); await tick(); // the resume answers yes before END
  pb.feed(encodeStreamFrame(16000, 1, 1, 2, 1600, pcm(1600), 7));
  pb.feed(encodeStreamFrame(16000, 1, 3, 3, 3200, null, 7));
  await tick();
  assert(made.state === 'running' && made.sources.length === 2 && made.sources.every(s => !s.stopped), 'a healthy wake-up stopped the reply: ' + JSON.stringify(sent));
  made.currentTime = 5; made.sources.forEach(s => s.onended());
  assert(terminal(7).length === 1 && terminal(7)[0].outcome === 'drained' && terminal(7)[0].rendered === 3200, 'the reply did not drain whole: ' + JSON.stringify(sent));
  assert(toasts().length === 0, 'a reply that played was said not played: ' + JSON.stringify(toasts()));
`},
		{"a refusal of a replaced reply in a new session", `
  made = two(); pb.reset('vs-a');
  pb.feed(encodeStreamFrame(16000, 1, 1, 1, 0, pcm(1600), 9)); // reply A asks to resume
  const old = made.sources[0];
  pb.reset('vs-b');
  pb.feed(encodeStreamFrame(16000, 1, 1, 1, 0, pcm(1600), 10)); // reply B asks too
  assert(made.calls.length === 2, 'rig: two resumes were not asked: ' + made.calls.length);
  made.calls[0].no(); await tick(); // A's is refused while B's is pending
  assert(old.stopped, 'A REPLY WHOSE OWN RESUME WAS REFUSED IS STILL QUEUED TO PLAY BEFORE THE REPLY THAT REPLACED IT');
  assert(made.sources.filter(s => !s.stopped).length === 1, 'not exactly one source is left to play: ' + made.sources.filter(s => !s.stopped).length);
  const inB = r => r.session_id === 'vs-b' && r.stream === 10 && r.terminal;
  assert(sent.filter(inB).length === 0 && toasts().length === 0, 'A REFUSAL OF A REPLACED REPLY ENDS THE REPLY THAT REPLACED IT: ' + JSON.stringify(sent) + ' ' + JSON.stringify(toasts()));
  assert(sent.filter(r => r.session_id === 'vs-a' && r.terminal).length === 0, 'an ended session was receipted: ' + JSON.stringify(sent));
  made.calls[1].yes(); await tick(); // B's own resume answers yes, before its END
  pb.feed(encodeStreamFrame(16000, 1, 3, 2, 1600, null, 10));
  made.currentTime = 5; made.sources.filter(s => !s.stopped).forEach(s => s.onended && s.onended());
  assert(sent.filter(inB).length === 1 && sent.filter(inB)[0].outcome === 'drained' && sent.filter(inB)[0].rendered === 1600, 'the reply that replaced it did not drain once: ' + JSON.stringify(sent.filter(inB)));
  assert(toasts().length === 0, 'a reply that played was said not played: ' + JSON.stringify(toasts()));
`},
		{"a refusal of a replaced reply in a new session, under the same number", `
  made = two(); pb.reset('vs-a');
  pb.feed(encodeStreamFrame(16000, 1, 1, 1, 0, pcm(1600), 9)); // reply A asks to resume
  const old = made.sources[0];
  pb.reset('vs-b');
  pb.feed(encodeStreamFrame(16000, 1, 1, 1, 0, pcm(1600), 9)); // reply B asks too
  assert(made.calls.length === 2, 'rig: two resumes were not asked: ' + made.calls.length);
  made.calls[0].no(); await tick(); // A's is refused while B's is pending
  assert(old.stopped, 'A REPLY WHOSE OWN RESUME WAS REFUSED IS STILL QUEUED TO PLAY BEFORE THE REPLY THAT REPLACED IT');
  assert(made.sources.filter(s => !s.stopped).length === 1, 'not exactly one source is left to play: ' + made.sources.filter(s => !s.stopped).length);
  const inB = r => r.session_id === 'vs-b' && r.stream === 9 && r.terminal;
  assert(sent.filter(inB).length === 0 && toasts().length === 0, 'A REFUSAL OF A REPLACED REPLY ENDS THE REPLY THAT REPLACED IT: ' + JSON.stringify(sent) + ' ' + JSON.stringify(toasts()));
  assert(sent.filter(r => r.session_id === 'vs-a' && r.terminal).length === 0, 'an ended session was receipted: ' + JSON.stringify(sent));
  made.calls[1].yes(); await tick(); // B's own resume answers yes, before its END
  pb.feed(encodeStreamFrame(16000, 1, 3, 2, 1600, null, 9));
  made.currentTime = 5; made.sources.filter(s => !s.stopped).forEach(s => s.onended && s.onended());
  assert(sent.filter(inB).length === 1 && sent.filter(inB)[0].outcome === 'drained' && sent.filter(inB)[0].rendered === 1600, 'the reply that replaced it did not drain once: ' + JSON.stringify(sent.filter(inB)));
  assert(toasts().length === 0, 'a reply that played was said not played: ' + JSON.stringify(toasts()));
`},
		{"the next session wakes first, then the ended one is refused", `
  made = two(); pb.reset('vs-a');
  pb.feed(encodeStreamFrame(16000, 1, 1, 1, 0, pcm(1600), 9)); // reply A asks to resume; its session then ends
  const old = made.sources[0];
  pb.reset('vs-b');
  pb.feed(encodeStreamFrame(16000, 1, 1, 1, 0, pcm(1600), 10));
  assert(made.calls.length === 2, 'rig: two resumes were not asked: ' + made.calls.length);
  made.calls[1].yes(); await tick(); // B's resume answers first: the context runs
  assert(old.stopped, 'AN ENDED SESSION\'S REPLY THAT NEVER SOUNDED IS STILL QUEUED WHEN THE NEXT SESSION WAKES THE CONTEXT');
  assert(made.sources.filter(s => !s.stopped).length === 1, 'not exactly one source is left to play: ' + made.sources.filter(s => !s.stopped).length);
  made.calls[0].no(); await tick(); // A's refusal comes after the wake
  const inB = r => r.session_id === 'vs-b' && r.stream === 10 && r.terminal;
  assert(sent.filter(inB).length === 0 && toasts().length === 0, 'the ended session\'s reply was receipted into the next, or said: ' + JSON.stringify(sent) + ' ' + JSON.stringify(toasts()));
  pb.feed(encodeStreamFrame(16000, 1, 3, 2, 1600, null, 10));
  made.currentTime = 5; made.sources.filter(s => !s.stopped).forEach(s => s.onended && s.onended());
  assert(sent.filter(inB).length === 1 && sent.filter(inB)[0].outcome === 'drained' && sent.filter(inB)[0].rendered === 1600, 'the next session\'s reply did not drain once: ' + JSON.stringify(sent.filter(inB)));
  assert(sent.filter(r => r.session_id === 'vs-a' && r.terminal).length === 0 && toasts().length === 0, 'an ended session was receipted, or a reply that played was said not played: ' + JSON.stringify(sent) + ' ' + JSON.stringify(toasts()));
`},
		{"the next session wakes first under the same number, the ended one never answers", `
  made = two(); pb.reset('vs-a');
  pb.feed(encodeStreamFrame(16000, 1, 1, 1, 0, pcm(1600), 9)); // reply A asks to resume; its session then ends
  const old = made.sources[0];
  pb.reset('vs-b');
  pb.feed(encodeStreamFrame(16000, 1, 1, 1, 0, pcm(1600), 9));
  assert(made.calls.length === 2, 'rig: two resumes were not asked: ' + made.calls.length);
  made.calls[1].yes(); await tick(); // B's resume answers first: the context runs
  assert(old.stopped, 'AN ENDED SESSION\'S REPLY THAT NEVER SOUNDED IS STILL QUEUED WHEN THE NEXT SESSION WAKES THE CONTEXT');
  assert(made.sources.filter(s => !s.stopped).length === 1, 'not exactly one source is left to play: ' + made.sources.filter(s => !s.stopped).length);
  await tick(); // A's resume never settles
  const inB = r => r.session_id === 'vs-b' && r.stream === 9 && r.terminal;
  assert(sent.filter(inB).length === 0 && toasts().length === 0, 'the ended session\'s reply was receipted into the next, or said: ' + JSON.stringify(sent) + ' ' + JSON.stringify(toasts()));
  pb.feed(encodeStreamFrame(16000, 1, 3, 2, 1600, null, 9));
  made.currentTime = 5; made.sources.filter(s => !s.stopped).forEach(s => s.onended && s.onended());
  assert(sent.filter(inB).length === 1 && sent.filter(inB)[0].outcome === 'drained' && sent.filter(inB)[0].rendered === 1600, 'the next session\'s reply did not drain once: ' + JSON.stringify(sent.filter(inB)));
  assert(sent.filter(r => r.session_id === 'vs-a' && r.terminal).length === 0 && toasts().length === 0, 'an ended session was receipted, or a reply that played was said not played: ' + JSON.stringify(sent) + ' ' + JSON.stringify(toasts()));
`},
		{"an ended session's reply that is playing plays out", `
  made = context('granted'); pb.reset('vs-t');
  pb.feed(encodeStreamFrame(16000, 1, 1, 1, 0, pcm(1600), 13));
  await tick();
  assert(made.state === 'running', 'rig: the context did not run');
  const tail = made.sources[0];
  pb.reset('vs-u'); // a new session while the old reply is sounding
  assert(!tail.stopped, 'A SOUNDING TAIL OF AN ENDED SESSION WAS CUT OFF');
`},
		{"a refusal of a replaced reply in the same session", `
  made = two(); pb.reset('vs-w');
  pb.announce(11);
  pb.feed(encodeStreamFrame(16000, 1, 1, 1, 0, pcm(1600), 11)); // reply A asks to resume
  pb.announce(12); // reply B replaces it
  pb.feed(encodeStreamFrame(16000, 1, 1, 1, 0, pcm(1600), 12)); // and asks too
  assert(made.calls.length === 2 && terminal(11).length === 1, 'rig: A was not replaced, or two resumes were not asked: ' + JSON.stringify(sent));
  made.calls[0].no(); await tick();
  assert(terminal(12).length === 0 && toasts().length === 0, 'A REFUSAL OF A REPLACED REPLY ENDS THE REPLY THAT REPLACED IT: ' + JSON.stringify(sent) + ' ' + JSON.stringify(toasts()));
  made.calls[1].yes(); await tick();
  pb.feed(encodeStreamFrame(16000, 1, 3, 2, 1600, null, 12));
  made.currentTime = 5; made.sources.forEach(s => s.onended && s.onended());
  assert(terminal(12).length === 1 && terminal(12)[0].outcome === 'drained' && terminal(12)[0].rendered === 1600, 'the reply that replaced it did not drain once: ' + JSON.stringify(terminal(12)));
  assert(toasts().length === 0, 'a reply that played was said not played: ' + JSON.stringify(toasts()));
`},
		{"a reply suspended partway", `
  made = context('granted'); pb.reset('vs-p');
  pb.feed(encodeStreamFrame(16000, 1, 1, 1, 0, pcm(1600), 8));
  pb.feed(encodeStreamFrame(16000, 1, 1, 2, 1600, pcm(1600), 8));
  await tick();
  assert(made.state === 'running', 'rig: the context did not run');
  made.currentTime = pb.sources[0].startAt + 0.05; // 800 frames played
  made.state = 'suspended'; made.answer = 'refused'; // the browser takes the sound back and will not give it
  pb.feed(encodeStreamFrame(16000, 1, 1, 3, 3200, pcm(1600), 8));
  await tick();
  assert(terminal(8).length === 1 && terminal(8)[0].outcome === 'stopped' && terminal(8)[0].rendered === 800,
    'A REPLY SUSPENDED PARTWAY IS NOT STOPPED AT WHAT IT PLAYED: ' + JSON.stringify(terminal(8)));
  assert(made.sources.every(s => s.stopped), 'a source of the suspended reply is still queued');
  assert(toasts().filter(m => m === cutShort).length === 1 && !toasts().includes(unheard),
    'THE PAGE DOES NOT SAY THE REPLY WAS CUT SHORT, OR SAYS NONE OF IT PLAYED: ' + JSON.stringify(toasts()));
`},
	} {
		t.Run(c.name, func(t *testing.T) {
			runPageInEngines(t, suspendedPlaybackPage(c.body), modules)
		})
	}
}

const voiceClosedSessionHead = micMarkup + `<script type="module">
import { assert, run } from './__harness.js';
import { abortDuplex, bindTransport, encodeStreamFrame, lanesForTest, newLane, playbackForTest, receiveFrame, render, sessionState, wireMic } from './voice.js';
import { Conversation } from './voice/playback.js';
const tick = () => new Promise(r => setTimeout(r, 20));
const pcm = n => new Int16Array(n).fill(1000);
function context(state) {
  const ctx = { currentTime: 0, destination: {}, sources: [], sampleRate: 16000, state, calls: [],
    resume() { return new Promise((resolve, reject) => { ctx.calls.push({ yes() { ctx.state = 'running'; resolve(); }, no() { reject(new Error('NotAllowedError')); } }); }); },
    createBuffer(ch, frames, r) { return { duration: frames / r, numberOfChannels: ch, length: frames, getChannelData() { return new Float32Array(frames); } }; },
    createBufferSource() { const s = { onended: null, connect() {}, start(at) { s.startedAt = at; }, stop() { s.stopped = true; } }; ctx.sources.push(s); return s; },
    close() {} };
  return ctx;
}
const sent = [];
bindTransport(() => {}, j => { if (j && j.voice && j.voice.action === 'playback') sent.push(j.voice.playback); });
wireMic(); render();
const pb = playbackForTest();
let made = null;
pb.newContext = () => made;
const toasts = () => globalThis.toasts || [];
run(async () => {
`

func TestASessionClosedWithItsReplyUnsoundedPlaysNothingWhenThePageComesBackInBrowser(t *testing.T) {
	for _, c := range []struct{ name, body string }{
		{"closed, then the page comes back", `
  made = context('suspended');
  sessionState({ state: 'open', session_id: 'vs-c' });
  pb.feed(encodeStreamFrame(16000, 1, 1, 1, 0, pcm(1600), 5)); // its resume is pending
  const old = made.sources[0];
  sessionState({ state: 'closed', session_id: 'vs-c' });
  assert(old.stopped, 'A CLOSED SESSION\'S REPLY THAT NEVER SOUNDED IS STILL QUEUED AFTER ITS CLOSE');
  document.dispatchEvent(new Event('visibilitychange')); // the page comes back before any new open
  made.calls.forEach(c => c.yes()); await tick();
  assert(made.state === 'running' && made.sources.every(s => s.stopped), 'THE CLOSED SESSION\'S REPLY PLAYS WHEN THE PAGE COMES BACK: ' + made.sources.filter(s => !s.stopped).length + ' sources live');
  assert(sent.filter(r => r.terminal).length === 0 && toasts().length === 0, 'a closed session was receipted or said: ' + JSON.stringify(sent) + ' ' + JSON.stringify(toasts()));
`},
		{"a close for another session", `
  made = context('suspended');
  sessionState({ state: 'open', session_id: 'vs-d' });
  pb.feed(encodeStreamFrame(16000, 1, 1, 1, 0, pcm(1600), 5));
  const own = made.sources[0];
  sessionState({ state: 'closed', session_id: 'vs-other' });
  assert(!own.stopped, 'A STALE CLOSE OF ANOTHER SESSION STOPPED THIS ONE\'S REPLY');
`},
		{"a resident conversation's close", `
  made = context('suspended');
  const conv = new Conversation({ newLane: () => newLane(16000, 'conversation'), onEnded: () => abortDuplex() });
  conv.start();
  sessionState({ state: 'open', session_id: 'vs-r' });
  pb.feed(encodeStreamFrame(16000, 1, 1, 1, 0, pcm(1600), 5));
  const old = made.sources[0];
  sessionState({ state: 'closed', session_id: 'vs-r' });
  assert(!conv.active, 'rig: the resident conversation did not end at its close');
  assert(old.stopped, 'A CLOSED SESSION\'S REPLY THAT NEVER SOUNDED IS STILL QUEUED AFTER ITS CLOSE');
  assert(sent.filter(r => r.session_id === 'vs-r' && r.terminal).length === 0, 'A CLOSED SESSION IS RECEIPTED BY ITS RESIDENT LANE\'S END: ' + JSON.stringify(sent));
`},
		{"a close naming another session, with a resident lane", `
  made = context('suspended');
  const conv = new Conversation({ newLane: () => newLane(16000, 'conversation'), onEnded: () => abortDuplex() });
  conv.start();
  sessionState({ state: 'open', session_id: 'vs-q' });
  pb.feed(encodeStreamFrame(16000, 1, 1, 1, 0, pcm(1600), 5));
  const own = made.sources[0];
  sessionState({ state: 'closed', session_id: 'vs-other' });
  assert(conv.active && lanesForTest().length === 1, 'A STALE CLOSE OF ANOTHER SESSION ENDED THIS SESSION\'S RESIDENT LANE');
  assert(!own.stopped && sent.filter(r => r.terminal).length === 0, 'a stale close of another session stopped or receipted this one\'s reply: ' + JSON.stringify(sent));
`},
		{"an output session's close, then capture starts before the next open", `
  made = context('suspended');
  sessionState({ state: 'open', session_id: 'vs-o' });
  pb.feed(encodeStreamFrame(16000, 1, 1, 1, 0, pcm(1600), 5));
  sessionState({ state: 'closed', session_id: 'vs-o' });
  await pb.release(); // what starting the microphone does first
  assert(sent.filter(r => r.session_id === 'vs-o' && r.terminal).length === 0, 'A CLOSED SESSION IS RECEIPTED WHEN CAPTURE STARTS BEFORE THE NEXT OPEN: ' + JSON.stringify(sent));
`},
		{"audio after a close, then the next session", `
  made = context('suspended');
  sessionState({ state: 'open', session_id: 'vs-f' });
  receiveFrame(encodeStreamFrame(16000, 1, 1, 1, 0, pcm(1600), 5));
  sessionState({ state: 'closed', session_id: 'vs-f' });
  const atClose = made.sources.length;
  receiveFrame(encodeStreamFrame(16000, 1, 1, 2, 1600, pcm(1600), 5)); // more of the closed reply
  receiveFrame(encodeStreamFrame(16000, 1, 1, 1, 0, pcm(1600), 6)); // a reply of the closed session not seen before
  document.dispatchEvent(new Event('visibilitychange'));
  made.calls.forEach(c => c.yes()); await tick();
  assert(made.sources.length === atClose && made.sources.every(s => s.stopped), 'AUDIO AFTER A CLOSE IS SCHEDULED FOR THE CLOSED SESSION: ' + (made.sources.length - atClose) + ' new, ' + made.sources.filter(s => !s.stopped).length + ' live');
  assert(sent.filter(r => r.session_id === 'vs-f' && r.terminal).length === 0, 'the closed session was receipted: ' + JSON.stringify(sent));
  sessionState({ state: 'open', session_id: 'vs-g' });
  receiveFrame(encodeStreamFrame(16000, 1, 1, 1, 0, pcm(1600), 5)); // the next session's reply, under the same number
  receiveFrame(encodeStreamFrame(16000, 1, 3, 2, 1600, null, 5));
  const live = made.sources.filter(s => !s.stopped);
  assert(live.length === 1, 'the next session\'s reply did not schedule once: ' + live.length);
  made.currentTime = 5; live.forEach(s => s.onended && s.onended());
  const g = sent.filter(r => r.session_id === 'vs-g' && r.terminal);
  assert(g.length === 1 && g[0].outcome === 'drained' && g[0].rendered === 1600, 'the next session\'s reply did not drain once: ' + JSON.stringify(g));
`},
		{"the operator's stop is receipted", `
  made = context('suspended');
  sessionState({ state: 'open', session_id: 'vs-s' });
  pb.feed(encodeStreamFrame(16000, 1, 1, 1, 0, pcm(1600), 5));
  made.calls[0].yes(); await tick();
  assert(made.state === 'running', 'rig: the context did not run');
  abortDuplex(); // the operator ends the talk
  const t = sent.filter(r => r.session_id === 'vs-s' && r.terminal);
  assert(t.length === 1 && t[0].outcome === 'stopped', 'the operator\'s stop is not receipted once: ' + JSON.stringify(sent));
`},
		{"a reply sounding when its session closes", `
  made = context('suspended');
  sessionState({ state: 'open', session_id: 'vs-e' });
  pb.feed(encodeStreamFrame(16000, 1, 1, 1, 0, pcm(1600), 5));
  made.calls[0].yes(); await tick();
  assert(made.state === 'running', 'rig: the context did not run');
  const tail = made.sources[0];
  sessionState({ state: 'closed', session_id: 'vs-e' });
  assert(!tail.stopped, 'A SOUNDING REPLY WAS CUT OFF BY ITS SESSION\'S CLOSE');
`},
	} {
		t.Run(c.name, func(t *testing.T) {
			runPageInEngines(t, voiceClosedSessionHead+c.body+voiceSuspendedPlaybackTail, micModules)
		})
	}
}
