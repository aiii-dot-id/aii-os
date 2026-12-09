package dashboard

import (
	"encoding/json"
	"testing"
)

const wsBackoffPage = `<!doctype html>
<button id="send-btn" disabled></button>
<button id="mic" disabled></button>
<script type="module">
import { assert, report } from './__harness.js';
try {
  let nextTimer = 1;
  const scheduled = [];
  window.setTimeout = (fn, delay, ...args) => {
    const timer = { id: nextTimer++, fn, delay, args };
    scheduled.push(timer);
    return timer.id;
  };
  window.clearTimeout = id => {
    const i = scheduled.findIndex(timer => timer.id === id);
    if (i >= 0) scheduled.splice(i, 1);
  };

  const randoms = [0, 0.999, 0, 0.999, 0, 0.999];
  Math.random = () => randoms.shift() ?? 0.5;
  const sockets = [];
  class ControlledSocket {
    constructor(url) {
      this.url = url;
      this.readyState = 0;
      this.onopen = null;
      this.onclose = null;
      this.onmessage = null;
      sockets.push(this);
    }
    send() {}
    fail() { this.readyState = 3; if (this.onclose) this.onclose({}); }
    open() { this.readyState = 1; if (this.onopen) this.onopen({}); }
  }
  ControlledSocket.CONNECTING = 0; ControlledSocket.OPEN = 1;
  ControlledSocket.CLOSING = 2; ControlledSocket.CLOSED = 3;
  window.WebSocket = ControlledSocket;

  const { connect } = await import('./ws.js');
  connect();
  assert(sockets.length === 1, 'initial connect did not create exactly one socket');

  const expected = [800, 2399.2, 3200, 9596.8, 8000, 10000];
  const near = (got, want) => Math.abs(got - want) < 0.001;
  for (let i = 0; i < expected.length; i++) {
    sockets[sockets.length - 1].fail();
    assert(scheduled.length === 1, 'failure ' + (i + 1) + ' left ' + scheduled.length + ' pending reconnects');
    assert(near(scheduled[0].delay, expected[i]),
      'failure ' + (i + 1) + ' scheduled ' + scheduled[0].delay + 'ms, want ' + expected[i] + 'ms');
    const timer = scheduled.shift();
    timer.fn(...timer.args);
  }
  assert(sockets.length === expected.length + 1, 'timer execution did not reconnect exactly once per failure');

  Math.random = () => 0.5;
  sockets[sockets.length - 1].open();
  sockets[sockets.length - 1].fail();
  assert(scheduled.length === 1, 'post-success close did not leave exactly one reconnect');
  assert(scheduled[0].delay === 1000, 'success did not reset the reconnect floor: ' + scheduled[0].delay + 'ms');
  report('OK');
} catch (e) { report('FAIL: ' + ((e && e.message) || String(e))); }
window.addEventListener('error', ev => report('FAIL: uncaught ' + ((ev.error && ev.error.message) || ev.message)));
window.addEventListener('unhandledrejection', ev => report('FAIL: rejected ' + String(ev.reason)));
</script>`

func TestWSReconnectBacksOff(t *testing.T) {
	wsJS, err := staticFS.ReadFile("static/ws.js")
	if err != nil {
		t.Fatal(err)
	}
	stateJS := []byte(`export const S = { connected: false, reconnectTimer: null, identityExists: false, view: 'home', tokenPrompted: false, wsEverOpened: false };`)
	runPageInEngines(t, wsBackoffPage, wsPageModules(wsJS, stateJS))
}

func wsPageModules(wsJS, stateJS []byte) map[string][]byte {
	return map[string][]byte{
		"/ws.js":    wsJS,
		"/state.js": stateJS,
		// ws.js imports many modules; stubs suffice — the connect path
		// only calls S mutation, sysLine (identityExists false), and the
		// reconnect scheduler. None of the renders fire without payloads.
		"/views/projects.js":         []byte(`export const renderProjPill = () => {}; export const renderProjects = () => {}; export const newlyCreatedID = () => null; export const rejectCreate = () => false; export const acceptCreate = () => ''; export const acceptFocusSave = () => false; export const acceptContractSave = () => false; export const rejectFocusSave = () => false; export const rejectContractSave = () => false; export const projectsConnectionLost = () => false; export function viewProject() {}`),
		"/shell/project-pill.js":     []byte(`export const renderProjPill = () => {};`),
		"/views/memory.js":           []byte(`export const renderMemory = () => {};`),
		"/views/identity.js":         []byte(`export const renderIdentity = () => {};`),
		"/views/identity/between.js": []byte(`export const renderBetween = () => {};`),
		"/views/plugins.js":          []byte(`export const renderPlugins = () => {}; export const rejectPluginAction = () => false; export const applyPluginStored = () => {};`),
		"/views/settings.js":         []byte(`export const renderSettings = () => {}; export const acceptSettingsConfig = () => {}; export const rejectSettingsConfig = () => {}; export const acceptProviderSave = () => {}; export const rejectProviderSave = () => {}; export const acceptSpeechLists = () => {}; export const rejectSpeechLists = () => false; export const acceptAccessCode = () => {}; export const rejectAccessCode = () => {}; export const settingsConnectionLost = () => {};`),
		"/firstboot.js":              []byte(`export const renderProviderOptions = () => {}; export const setModelOptions = () => {}; export const fbHint = () => {}; export const fbResult = () => {}; export const acceptDiscoveryResponse = () => {}; export const firstbootConnectionLost = () => {}; export const discoveryAnswered = () => {}; export const discoveryFailed = () => false;`),
		"/sections.js":               []byte(`export const publish = () => {}; export const onSections = () => {}; export const onLayout = () => {}; export const onTokensChanged = () => {};`),
		"/panel.js":                  []byte(`export const renderPanel = () => {};`),
		"/theme.js":                  []byte(`export const onTheme = () => {};`),
		"/overlay.js":                []byte(`export const onOverlayChanged = () => {}; export const holdReloadWhile = () => {}; export const reloadForTheOverlay = () => {};`),
		"/voice.js":                  []byte(`export const bindTransport = () => {}; export const render = () => {}; export const speak = () => {}; export const connectionLost = () => {};`),
		"/app.js":                    []byte(`export const sysLine = () => {}; export const toast = s => { (window.__toasts ||= []).push(s); }; export const go = () => {}; export const renderFirstbootVisibility = () => {};`),
		"/views/chat.js":             []byte(`export const addMsg = () => null; export const attachSpeaker = () => false; export const sysLine = s => { (window.__chatLines ||= []).push(s); }; export const toolEventLive = () => {}; export const thinkingEvent = () => {}; export const renderInteractionPages = () => {}; export const renderHistory = () => {}; export const renderChatSubstrate = () => {}; export const renderComposer = () => {}; export const acceptSubstrateConfig = () => {}; export const rejectSubstrateConfig = () => {}; export const substrateConnectionLost = () => {}; export const renderSteering = () => {}; export const renderAsks = () => {};`),
		"/views/home.js":             []byte(`export const renderHome = () => {};`),
		"/views/work.js":             []byte(`export const renderWorkPill = () => {};`),
		"/presence.js":               []byte(`import { S } from './state.js'; export const renderPresence = () => {}; export const setThinking = on => { S.thinking = on; window.__think = on; };`),
		"/util.js":                   utilStub(`export const $ = id => document.getElementById(id); export const esc = v => String(v ?? '');`),
		"/bridge.js":                 []byte(`export const send = () => ''; export const query = () => '';`),
	}
}

// WHAT IS SCHEDULED IS ASKED AGAIN WHEN THE HOST SAYS IT CHANGED, and the
// reply box is drawn again from the answer: the "idle" line under the box
// is the host's word, never the page's guess.
func TestAWorkChangeIsAskedAgainAndRedrawsTheReplyBox(t *testing.T) {
	page := `<!doctype html><button id="send-btn" disabled></button><button id="mic" disabled></button>
<script type="module">
import { run } from '/__harness.js';
import { S } from '/state.js';
const sockets=[];
class Socket {
  constructor(url){this.url=url;this.readyState=0;this.sent=[];sockets.push(this);}
  send(m){this.sent.push(JSON.parse(m));}
  open(){this.readyState=1;this.onopen?.({});}
  close(){this.readyState=3;}
  recv(m){this.onmessage?.({data:JSON.stringify(m)});}
}
window.WebSocket=Socket;
const ws=await import('/ws.js');
run((assert)=>{
  S.identityExists=true; S.view='chat'; S.stats={name:'Test'};
  let drawn=0; S.renderComposer=()=>{ drawn++; };
  ws.connect(); sockets[0].open();
  const asked=()=>sockets[0].sent.filter(x=>x.type==='query'&&x.query==='work').length;
  const before=asked();
  sockets[0].recv({type:'work_changed'});
  assert(asked()===before+1, 'the page did not ask for the work state again when the host said it changed');
  const drawnBefore=drawn;
  sockets[0].recv({type:'work', work:{live:[], queued:0, delivered:[], alarms:[], nothing_scheduled:true}});
  assert(S.work && S.work.nothing_scheduled===true, 'the work state was not kept: '+JSON.stringify(S.work));
  assert(drawn===drawnBefore+1, 'the reply box was not drawn again from the answer');
});
</script>`
	stateJS := []byte(`export const S = { connected:false, reconnectTimer:null, identityExists:false, view:'chat', tokenPrompted:false, wsEverOpened:false, thinking:false, work:null };`)
	wsJS, err := staticFS.ReadFile("static/ws.js")
	if err != nil {
		t.Fatal(err)
	}
	runPageInEngines(t, page, wsPageModules(wsJS, stateJS))
}

// A foregrounded mobile tab can still report OPEN after its network path
// died. One unanswered app-level probe retires that socket; a matching
// answer keeps it and asks for current state/history. Reconnect retries
// change the standing presence state without adding chat-error lines.
func TestForegroundProbeRecoversStaleOpenSocketWithoutErrorCascade(t *testing.T) {
	page := `<!doctype html><button id="send-btn" disabled></button><button id="mic" disabled></button>
<script type="module">
import { run } from '/__harness.js';
import { S } from '/state.js';
const timers = [];
let nextTimer = 1;
window.setTimeout = (fn, delay) => { const x = {id:nextTimer++,fn,delay}; timers.push(x); return x.id; };
window.clearTimeout = id => { const i=timers.findIndex(x=>x.id===id); if(i>=0) timers.splice(i,1); };
const sockets=[];
class Socket {
  constructor(url){this.url=url;this.readyState=0;this.sent=[];sockets.push(this);}
  send(m){this.sent.push(JSON.parse(m));}
  open(){this.readyState=1;this.onopen?.({});}
  fail(){this.readyState=3;this.onclose?.({});}
  close(){this.readyState=3;}
  recv(m){this.onmessage?.({data:JSON.stringify(m)});}
}
window.WebSocket=Socket;
const ws=await import('/ws.js');
run((assert)=>{
  S.identityExists=true; S.view='chat'; S.stats={name:'Test'};
  let viewReads=0; S.refreshCurrentView=()=>{ viewReads++; };
  ws.connect(); sockets[0].open();
  sockets[0].recv({type:'interaction_changed'});
  function finishReads(){
    for(let n=0;n<4;n++){
      const q=sockets[0].sent.find(x=>x.query==='interaction'&&!x.answered);if(!q)break;q.answered=true;
      sockets[0].recv({type:'interaction_page',request_id:q.request_id,interaction_page:{version:1,source:q.interaction_query.source,cursor:q.interaction_query.cursor,fingerprint:'fixture',rows:[]},interaction_window:{fingerprint:'fixture',has_older:false,has_newer:false}});
    }
  }
  finishReads();
  ws.wake();
  const probe=sockets[0].sent.find(x=>x.type==='probe');
  assert(probe && timers.length===1 && timers[0].delay===8000, 'foreground did not probe the OPEN socket');
  sockets[0].recv({type:'probe',request_id:'someone-else'});
  assert(timers.length===1, 'an unrelated frame falsely proved liveness');
  sockets[0].recv({type:'probe',request_id:probe.request_id});
  assert(timers.length===0, 'matching probe did not cancel its deadline');
  assert(sockets[0].sent.some(x=>x.type==='query'&&x.query==='interaction') &&
    sockets[0].sent.some(x=>x.type==='query'&&x.query==='status'), 'resumed page did not ask for current activity');
  assert(viewReads===1, 'foreground did not refresh the current view');

  finishReads();
  ws.wake();
  const activeProbe=sockets[0].sent.filter(x=>x.type==='probe').at(-1);
  const historyBefore=sockets[0].sent.filter(x=>x.type==='query'&&x.query==='interaction').length;
  sockets[0].recv({type:'probe',request_id:activeProbe.request_id,turn_active:true});
  assert(window.__think===true && sockets[0].sent.filter(x=>x.type==='query'&&x.query==='interaction').length===historyBefore+1,
    'an active turn did not retain its marker while history refreshed');
  sockets[0].recv({type:'system_line',message:'one question was withdrawn'});
  assert(window.__think===true && (window.__toasts||[]).at(-1)==='one question was withdrawn',
    'an informational system line ended the turn or vanished');
  assert(!(window.__chatLines||[]).includes('one question was withdrawn'), 'a line only a live page saw was put in the conversation');
  sockets[0].recv({type:'error',request_id:'settings-check',message:'unrelated settings refusal'});
  assert(window.__think===true, 'an unrelated query error ended the active turn marker');
  const beforeReject=sockets[0].sent.filter(x=>x.type==='probe').length;
  S.reconcileTurn();S.reconcileTurn();
  assert(sockets[0].sent.filter(x=>x.type==='probe').length===beforeReject+1,'refusal frames duplicated the turn-state probe');
  sockets[0].recv({type:'error',request_id:'rejected-steer',message:'steer queue full'});
  assert(window.__think===true,'submission refusal hid Stop');
  const rejectProbe=sockets[0].sent.filter(x=>x.type==='probe').at(-1);
  sockets[0].recv({type:'probe',request_id:rejectProbe.request_id,turn_active:true});
  assert(window.__think===true,'active probe lost Stop');

  finishReads(); const beforeFinal=sockets[0].sent.filter(x=>x.query==='interaction').length;
  sockets[0].recv({type:'response',role:'identity',message:'finished'});
  assert(window.__think===false && sockets[0].sent.filter(x=>x.type==='query'&&x.query==='interaction').length===beforeFinal+1,
    'finished turn did not reconcile missed history');

  const noticesBeforeCancel=(window.__chatLines||[]).length;
  sockets[0].recv({type:'response',stream:true});
  sockets[0].recv({type:'cancelled'});
  assert(window.__think===false, 'host cancellation did not restore the idle action');
  assert((window.__chatLines||[]).length===noticesBeforeCancel, 'successful Stop added a confirmation banner');
  sockets[0].recv({type:'response',stream:true});
  sockets[0].recv({type:'error',turn_failure:'turn',message:'fixture turn failed'});
  assert(window.__think===false, 'turn failure did not restore the idle action');

  ws.wake();
  const staleProbe=sockets[0].sent.filter(x=>x.type==='probe').at(-1);
  sockets[0].recv({type:'response',role:'identity',message:'newly finished'});
  sockets[0].recv({type:'probe',request_id:staleProbe.request_id,turn_active:true});
  assert(window.__think===false, 'a stale active probe revived a finished turn');

  const noticesBeforeDisconnect=(window.__chatLines||[]).length;
  ws.wake();
  assert(timers.length===1, 'second foreground probe missing');
  timers.shift().fn(); // no answer: the mobile socket is half-open
  assert(sockets[0].readyState===3 && !S.connected && timers.length===1, 'stale socket was not retired and scheduled once');
  assert((window.__chatLines||[]).length===noticesBeforeDisconnect, 'disconnect appended a chat error');
  timers.shift().fn();
  assert(sockets.length===2, 'the page did not reconnect without a reload');
  sockets[1].fail();
  assert(timers.length===1 && (window.__chatLines||[]).length===noticesBeforeDisconnect, 'failed retry cascaded chat errors');
});
</script>`
	wsJS, err := staticFS.ReadFile("static/ws.js")
	if err != nil {
		t.Fatal(err)
	}
	stateJS := []byte(`export const S = { connected:false, reconnectTimer:null, identityExists:false, view:'chat', tokenPrompted:false, wsEverOpened:false, thinking:false };`)
	runPageInEngines(t, page, wsPageModules(wsJS, stateJS))
}

const tokenCancelPage = `<!doctype html>
<button id="send-btn" disabled></button>
<button id="mic" disabled></button>
<script type="module">
import { assert, report } from './__harness.js';
import { S } from './state.js';
import { recoverAuthentication } from './ws.js';
try {
  window.fetch = async () => ({ status: 401, ok: false, headers: new Headers() });
  let prompts = 0;
  window.prompt = () => { prompts++; return null; };
  await recoverAuthentication();
  const box=document.getElementById('dashboard-signin');assert(box && !box.querySelector('form').hidden,'inline form missing');
  box.querySelector('form button[type="button"]').click();
  assert(S.tokenPrompted===false && box.querySelector('form').hidden,'cancel did not dismiss');
  await recoverAuthentication();
  assert(prompts===0 && document.getElementById('dashboard-signin')===box && box.querySelector('form').hidden,'reconnect reopened or duplicated authentication');
  box.querySelector('button').click();assert(!box.querySelector('form').hidden,'Sign in could not resume');
  report('OK');
} catch (e) {
  report('FAIL ' + (e && e.message ? e.message : String(e)));
}
</script>`

func TestACancelledTokenPromptAsksAgainNextTime(t *testing.T) {
	wsJS, err := staticFS.ReadFile("static/ws.js")
	if err != nil {
		t.Fatal(err)
	}
	stateJS := []byte(`export const S = { connected: false, reconnectTimer: null, identityExists: false, view: 'home', tokenPrompted: false, wsEverOpened: false };`)
	runPageInEngines(t, tokenCancelPage, wsPageModules(wsJS, stateJS))
}

const wsIdleRecoveryPage = `<!doctype html><html><head></head><body>
<button id="send-btn"></button><button id="mic"></button>
<script type="module">
import { run } from '/__harness.js';
import { S } from '/state.js';
let visible = true, online = true, fetches = 0;
Object.defineProperty(document, 'visibilityState', {get:()=>visible?'visible':'hidden'});
Object.defineProperty(navigator, 'onLine', {get:()=>online});
window.fetch = async () => { fetches++; return {status:200, headers: new Headers()}; };
const timers = [], sockets = []; let sequence = 0;
window.setTimeout = (fn, delay) => {const t={id:++sequence,fn,delay};timers.push(t);return t.id;};
window.clearTimeout = id => {const i=timers.findIndex(t=>t.id===id);if(i>=0)timers.splice(i,1);};
class Socket {
  constructor(){this.readyState=0;this.sent=[];sockets.push(this);}
  send(m){this.sent.push(JSON.parse(m));}
  open(){this.readyState=1;this.onopen?.({});}
  close(){this.readyState=3;}
  fail(){this.readyState=3;this.onclose?.({});}
  recv(m){this.onmessage?.({data:JSON.stringify(m)});}
}
window.WebSocket=Socket;
const ws=await import('/ws.js');
const show = on => {visible=on;document.dispatchEvent(new Event('visibilitychange'));};
run(async assert => {
  S.identityExists=true; S.view='home';
  S.refreshCurrentView = read => ['status','continuity','projects','work'].forEach(read);
  ws.connect();const first=sockets[0];first.open();first.sent=[];
  assert(timers.length===0, 'healthy idle connection has a recovery timer');
  ws.wake();ws.wake();window.dispatchEvent(new Event('online'));
  assert(first.sent.filter(f=>f.type==='probe').length===1 && timers.length===1, 'overlapping wakes duplicate probes');
  const oldTimer=timers[0], oldProbe=first.sent[0];
  show(false);
  assert(timers.length===0 && first.readyState===1 && S.connected, 'hiding retired a healthy socket or kept a deadline');
  assert(document.documentElement.classList.contains('page-hidden'), 'hidden motion was not paused');
  first.recv({type:'probe',request_id:oldProbe.request_id});
  assert(first.sent.length===1, 'obsolete hidden probe triggered readback');
  window.dispatchEvent(new Event('online'));
  assert(first.sent.length===1 && timers.length===0, 'hidden online event started recovery');
  show(true);
  const fresh=first.sent.at(-1);
  oldTimer.fn();
  assert(first.readyState===1 && timers.length===1, 'old deadline killed the resumed socket');
  first.recv({type:'probe',request_id:fresh.request_id});
  assert(timers.length===0, 'answered foreground probe kept its timer');
  const queries=first.sent.filter(f=>f.type==='query').map(f=>f.query);
  assert(queries.length===6 && new Set(queries).size===6 && !queries.includes('history'), 'readback omitted or duplicated queries: '+queries);
  ws.wake();
  first.recv({type:'probe',request_id:first.sent.at(-1).request_id,turn_active:true});
  show(false);
  const beforeFinal=first.sent.length;
  first.recv({type:'response',role:'identity',message:'finished while hidden'});
  assert(first.sent.length===beforeFinal,'hidden turn completion started deferred history readback');
  first.fail();await Promise.resolve();
  assert(timers.length===0 && fetches===0, 'hidden loss retried or checked authentication');
  show(true);assert(sockets.length===2,'foreground did not reconnect');
  sockets[1].fail();await Promise.resolve();
  assert(timers.length===1 && fetches===1, 'visible failure did not schedule one retry and auth check');
  const retry=timers[0];
  online=false;window.dispatchEvent(new Event('offline'));
  assert(timers.length===0,'offline event left retry armed');
  retry.fn();assert(sockets.length===2,'cancelled offline retry dialled');
  ws.wake();assert(sockets.length===3,'explicit retry was blocked by a possibly stale offline hint');
  sockets[2].fail();await Promise.resolve();
  assert(timers.length===0 && fetches===1,'offline explicit failure started a retry loop or auth fetch');
  online=true;window.dispatchEvent(new Event('online'));
  assert(sockets.length===4,'online event did not resume recovery');
  sockets[3].open();
  window.dispatchEvent(new Event('pagehide'));
  assert(timers.length===0 && sockets[3].readyState===1,'pagehide closed healthy transport');
  window.dispatchEvent(new PageTransitionEvent('pageshow',{persisted:true}));
  assert(timers.length===1 && sockets[3].sent.at(-1).type==='probe','page-cache restoration did not check liveness');
});
</script></body></html>`

func TestInactiveDashboardDoesNoRecoveryWork(t *testing.T) {
	wsJS, err := staticFS.ReadFile("static/ws.js")
	if err != nil {
		t.Fatal(err)
	}
	stateJS := []byte(`export const S = {connected:false,reconnectTimer:null,identityExists:false,view:'home',thinking:false};`)
	runPageInEnginesAtHost(t, "remote.dashboard.invalid", wsIdleRecoveryPage, wsPageModules(wsJS, stateJS))
}

func TestAuthenticationReplyCannotPromptAfterThePageHides(t *testing.T) {
	page := `<!doctype html><html><head></head><body>
<button id="send-btn"></button><button id="mic"></button>
<script type="module">
import {run} from '/__harness.js';
let visible=true,resolveFetch,answer=null,prompts=0,fetches=0;
Object.defineProperty(document,'visibilityState',{get:()=>visible?'visible':'hidden'});
window.fetch=()=>{fetches++;return answer?Promise.resolve(answer):new Promise(resolve=>{resolveFetch=resolve})};
window.prompt=()=>{prompts++;return null};
const ws=await import('/ws.js');
run(async assert=>{
 const pending=ws.recoverAuthentication();
 assert(fetches===1,'visible auth check did not start');
 visible=false;document.dispatchEvent(new Event('visibilitychange'));
 resolveFetch({status:401, headers: new Headers()});await pending;
 assert(prompts===0 && !document.getElementById('dashboard-signin'),'a late auth response prompted a hidden page');
 await ws.recoverAuthentication();assert(fetches===1,'hidden auth check sent traffic');
 visible=true;
 answer={status:401, headers: new Headers()};await ws.recoverAuthentication();
 assert(prompts===0 && document.getElementById('dashboard-signin'),'suspension permanently suppressed legitimate inline authentication');
 assert(fetches===3,'the refusal was not asked again before the person was: '+fetches+' asks');
});</script></body></html>`
	wsJS, err := staticFS.ReadFile("static/ws.js")
	if err != nil {
		t.Fatal(err)
	}
	runPageInEngines(t, page, wsPageModules(wsJS, []byte(`export const S={connected:false,reconnectTimer:null,tokenPrompted:false};`)))
}

func TestEveryConnectionAsksForTheMode(t *testing.T) {
	wsJS, err := staticFS.ReadFile("static/ws.js")
	if err != nil {
		t.Fatal(err)
	}
	stateJS := []byte(`export const S = { connected: false, reconnectTimer: null, identityExists: true, view: 'chat', tokenPrompted: false, wsEverOpened: false };`)
	page := `<!doctype html><button id="send-btn" disabled></button><button id="mic" disabled></button>
<script type="module">
import { run } from '/__harness.js';
const sockets=[];
class Socket { constructor(url){this.url=url;this.readyState=0;this.sent=[];sockets.push(this);} send(m){this.sent.push(JSON.parse(m));} open(){this.readyState=1;this.onopen?.({});} close(){this.readyState=3;} }
window.WebSocket=Socket;
const ws=await import('/ws.js');
run(assert=>{
  ws.connect(); sockets[0].open();
  assert(sockets[0].sent.some(x=>x.type==='query'&&x.query==='continuity'), 'a connection did not ask for the mode: '+JSON.stringify(sockets[0].sent.map(x=>x.query||x.type)));
});
</script>`
	runPageInEngines(t, page, wsPageModules(wsJS, stateJS))
}

func TestContinuityWaitsForBirthAndRefreshesAfterward(t *testing.T) {
	wsJS, err := staticFS.ReadFile("static/ws.js")
	if err != nil {
		t.Fatal(err)
	}
	page := `<!doctype html><button id="send-btn"></button><button id="mic"></button>
<script type="module">
import {run} from '/__harness.js';import {S} from '/state.js';
const sockets=[];class Socket{constructor(){this.readyState=0;this.sent=[];sockets.push(this)}send(m){this.sent.push(JSON.parse(m))}open(){this.readyState=1;this.onopen?.({})}close(){this.readyState=3}}
window.WebSocket=Socket;const ws=await import('/ws.js');
run(assert=>{
 ws.connect();const socket=sockets[0];socket.open();
 const continuity=()=>socket.sent.filter(f=>f.query==='continuity').length;
 assert(continuity()===0,'unborn page asked for continuity');
 const status=(name,born=true)=>socket.onmessage({data:JSON.stringify({type:'status',stats:{born,name}})});
 status('',false);assert(continuity()===0,'unborn status asked for continuity');
 status('Fixture');assert(continuity()===1,'birth did not request continuity');
 status('Fixture');assert(continuity()===1,'ordinary stats repeatedly requested continuity');
 assert(S.identityExists,'birth state was not retained');
});</script>`
	runPageInEngines(t, page, wsPageModules(wsJS, []byte(`export const S={connected:false,identityExists:false,view:'chat'};`)))
}

// Loopback origins reach this machine even when the OS has no default route
// and the browser reports navigator.onLine === false. Visible
// loopback tabs keep their armed timer, reconnect at bounded frequency (one
// outstanding timer, 10s plateau), check GET /auth/token, and submit POST
// /auth/token, while hidden tabs still suspend unconditionally.
func TestLoopbackDashboardRecoversWhileBrowserReportsOffline(t *testing.T) {
	wsJS, err := staticFS.ReadFile("static/ws.js")
	if err != nil {
		t.Fatal(err)
	}
	stateJS := []byte(`export const S = { connected: false, reconnectTimer: null, identityExists: true, view: 'home', tokenPrompted: false, wsEverOpened: false, thinking: false };`)
	page := `<!doctype html><html><head></head><body>
<div id="dashboard-auth"></div>
<button id="send-btn"></button><button id="mic"></button>
<script type="module">
import { run } from '/__harness.js';
import { S } from '/state.js';

const origSetTimeout = window.setTimeout.bind(window);
const flush = () => new Promise(r => origSetTimeout(r, 0));

let visible = true, online = true, authStatus = 200;
let authGetCount = 0, authPostCount = 0, lastPostBody = '';
Object.defineProperty(document, 'visibilityState', { get: () => visible ? 'visible' : 'hidden' });
Object.defineProperty(navigator, 'onLine', { get: () => online });
Math.random = () => 0.5;

window.fetch = async (url, init = {}) => {
  const method = (init.method || 'GET').toUpperCase();
  if (url === '/auth/token' && method === 'GET') {
    authGetCount++;
    return { status: authStatus, ok: authStatus === 200, headers: new Headers() };
  }
  if (url === '/auth/token' && method === 'POST') {
    authPostCount++;
    lastPostBody = String(init.body ?? '');
    const h = new Headers({ 'Aii-Page-Key': 'page-key-loopback' });
    return { status: 200, ok: true, headers: h, text: async () => '' };
  }
  return { status: 200, ok: true, headers: new Headers(), text: async () => '' };
};

const timers = [], sockets = [];
let seq = 0;
window.setTimeout = (fn, delay, ...args) => {
  const entry = { id: ++seq, fn: () => fn(...args), delay };
  timers.push(entry);
  return entry.id;
};
window.clearTimeout = id => {
  const i = timers.findIndex(t => t.id === id);
  if (i >= 0) timers.splice(i, 1);
};

class Socket {
  constructor(url) { this.url = url; this.readyState = 0; this.sent = []; sockets.push(this); }
  send(m) { this.sent.push(JSON.parse(m)); }
  open() { this.readyState = 1; this.onopen?.({}); }
  close() { this.readyState = 3; }
  fail(code) { this.readyState = 3; this.onclose?.({ code }); }
}
Socket.CONNECTING = 0; Socket.OPEN = 1; Socket.CLOSING = 2; Socket.CLOSED = 3;
window.WebSocket = Socket;

const ws = await import('/ws.js');

run(async assert => {
  assert(location.hostname === '127.0.0.1', 'expected loopback hostname, got ' + location.hostname);

  ws.connect();
  assert(sockets.length === 1, 'initial connect did not create socket');
  sockets[0].open();
  sockets[0].fail();
  await flush();
  assert(timers.length === 1 && timers[0].delay === 1000 && authGetCount === 1,
    'initial loss did not arm 1000ms timer and check GET /auth/token: timers=' + timers.length + ' authGetCount=' + authGetCount);

  // Browser reports offline on loopback: armed timer stays and dials reconnect.
  online = false;
  window.dispatchEvent(new Event('offline'));
  assert(timers.length === 1, 'offline event cancelled armed retry timer on loopback');
  const armed = timers.shift();
  armed.fn();
  assert(sockets.length === 2, 'armed loopback retry did not dial reconnect while offline');

  // Reconnect fails while offline and GET /auth/token answers 401 twice -> mounts #dashboard-signin.
  authStatus = 401;
  sockets[1].fail();
  await flush();
  assert(authGetCount === 3, 'recoverAuthentication did not read GET /auth/token twice while offline: ' + authGetCount);
  const signinBox = document.getElementById('dashboard-signin');
  assert(signinBox !== null, 'manual sign-in box did not mount after two 401 reads while offline');
  assert(timers.length === 1, '401 loss while offline did not keep one retry timer');

  // Submitting #dashboard-signin form while offline sends POST /auth/token and reconnects.
  const form = signinBox.querySelector('form');
  const input = form.querySelector('input');
  assert(form !== null && input !== null, 'missing form or input inside #dashboard-signin');
  input.value = 'ABCD2345EFGH';
  authStatus = 200;
  form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
  await flush();
  assert(authPostCount === 1 && lastPostBody === 'ABCD2345EFGH',
    'form submit while offline did not POST /auth/token: count=' + authPostCount + ' body=' + lastPostBody);
  assert(document.getElementById('dashboard-signin') === null, 'successful sign-in did not clear #dashboard-signin');
  assert(sockets.length === 3, 'successful sign-in while offline did not trigger wake() reconnect: sockets=' + sockets.length);
  sockets[2].open();
  assert(timers.length === 0, 'open socket kept a retry timer');

  // Sustained fake-clock run while offline: one outstanding timer and 10s plateau, then recovery without a click.
  const wantDelays = [1000, 2000, 4000, 8000, ...Array(16).fill(10000)];
  for (let i = 0; i < wantDelays.length; i++) {
    sockets.at(-1).fail();
    await flush();
    assert(timers.length === 1, 'plateau step ' + i + ' left ' + timers.length + ' timers');
    assert(timers[0].delay === wantDelays[i], 'plateau step ' + i + ' delay=' + timers[0].delay + ' want ' + wantDelays[i]);
    const next = timers.shift();
    next.fn();
    assert(sockets.length === 4 + i, 'plateau step ' + i + ' did not dial reconnect');
  }
  sockets.at(-1).open();
  sockets.at(-1).fail();
  await flush();
  assert(timers.length === 1 && timers[0].delay === 1000,
    'open after offline plateau did not reset delay to 1000ms: timers=' + JSON.stringify(timers.map(t => t.delay)));

  // Hiding the loopback tab still suspends unconditionally.
  visible = false;
  document.dispatchEvent(new Event('visibilitychange'));
  assert(timers.length === 0, 'hiding loopback tab left retry timer armed');
  const beforeHiddenGets = authGetCount;
  visible = true;
  document.dispatchEvent(new Event('visibilitychange'));
  sockets.at(-1).open();
  visible = false;
  document.dispatchEvent(new Event('visibilitychange'));
  const getsWhileHidden = authGetCount;
  sockets.at(-1).fail();
  await flush();
  assert(timers.length === 0 && authGetCount === getsWhileHidden && beforeHiddenGets <= getsWhileHidden,
    'hidden loopback loss scheduled retry or fetched auth');
});
</script></body></html>`
	runPageInEngines(t, page, wsPageModules(wsJS, stateJS))
}

// THE PAGE READS ITS OWN COMPUTER AS THE SERVER DOES. onThisComputer is
// given location.hostname, which the browser's address parser has written:
// each case is typed as an address could be, the engine must write it as the
// case says, and onThisComputer and IsLoopback must agree on what it wrote,
// IPv4-mapped IPv6 and a near miss of each form included.
func TestOnThisComputerMatchesServerIsLoopback(t *testing.T) {
	type hostCase struct {
		Typed string `json:"typed"`
		Host  string `json:"host"`
		Want  bool   `json:"want"`
	}
	cases := []hostCase{
		{"LOCALHOST", "localhost", true},
		{"localhost.", "localhost.", false},
		{"127.0.0.1", "127.0.0.1", true},
		{"127.0.0.0", "127.0.0.0", true},
		{"127.255.255.254", "127.255.255.254", true},
		{"127.1", "127.0.0.1", true},
		{"0x7f000001", "127.0.0.1", true},
		{"126.255.255.255", "126.255.255.255", false},
		{"128.0.0.1", "128.0.0.1", false},
		{"192.168.1.1", "192.168.1.1", false},
		{"127.example.invalid", "127.example.invalid", false},
		{"[0:0:0:0:0:0:0:1]", "[::1]", true},
		{"[::2]", "[::2]", false},
		{"[::ffff:127.0.0.1]", "[::ffff:7f00:1]", true},
		{"[0:0:0:0:0:ffff:127.255.255.254]", "[::ffff:7fff:fffe]", true},
		{"[::ffff:192.168.1.1]", "[::ffff:c0a8:101]", false},
		{"[::ffff:126.255.255.255]", "[::ffff:7eff:ffff]", false},
		{"[::ffff:128.0.0.1]", "[::ffff:8000:1]", false},
		{"[::ffff:0.127.0.1]", "[::ffff:7f:1]", false},
		{"remote.dashboard.invalid", "remote.dashboard.invalid", false},
	}
	for _, tc := range cases {
		if got := IsLoopback(tc.Host); got != tc.Want {
			t.Fatalf("IsLoopback(%q) = %v, want %v", tc.Host, got, tc.Want)
		}
	}
	rawCases, err := json.Marshal(cases)
	if err != nil {
		t.Fatal(err)
	}
	wsJS, err := staticFS.ReadFile("static/ws.js")
	if err != nil {
		t.Fatal(err)
	}
	stateJS := []byte(`export const S = { connected: false, reconnectTimer: null, identityExists: false, view: 'home' };`)
	page := `<!doctype html><html><head></head><body>
<button id="send-btn"></button><button id="mic"></button>
<script type="module">
import { run } from '/__harness.js';
import { onThisComputer } from '/ws.js';
const cases = ` + string(rawCases) + `;
run(assert => {
  for (const tc of cases) {
    const host = new URL('http://' + tc.typed + '/').hostname;
    assert(host === tc.host, JSON.stringify(tc.typed) + ' is written ' + JSON.stringify(host) + ', want ' + JSON.stringify(tc.host));
    const got = onThisComputer(host);
    assert(got === tc.want, 'onThisComputer(' + JSON.stringify(host) + ') = ' + got + ', want ' + tc.want);
  }
});
</script></body></html>`
	runPageInEngines(t, page, wsPageModules(wsJS, stateJS))
}
